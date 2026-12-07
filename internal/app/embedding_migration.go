package app

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"strings"

	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

type embeddingMigrationSource struct {
	ports.EmbeddingSource
	embeddings []*entities.Embedding
}

func (s embeddingMigrationSource) GetAllEmbeddings(context.Context) ([]*entities.Embedding, error) {
	return append([]*entities.Embedding(nil), s.embeddings...), nil
}

type embeddingMigrationMemory struct {
	id      uuid.UUID
	content string
}

func readEmbeddingMigrationMemories(ctx context.Context, db *sql.DB, postgres bool) ([]embeddingMigrationMemory, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, content FROM verbatim ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list memories for reembedding: %w", err)
	}
	defer rows.Close()
	memories := make([]embeddingMigrationMemory, 0)
	for rows.Next() {
		var memory embeddingMigrationMemory
		if postgres {
			if err := rows.Scan(&memory.id, &memory.content); err != nil {
				return nil, fmt.Errorf("read PostgreSQL memory for reembedding: %w", err)
			}
		} else {
			var rawID []byte
			if err := rows.Scan(&rawID, &memory.content); err != nil {
				return nil, fmt.Errorf("read SQLite memory for reembedding: %w", err)
			}
			memory.id, err = uuid.FromBytes(rawID)
			if err != nil {
				return nil, fmt.Errorf("decode memory ID for reembedding: %w", err)
			}
		}
		memories = append(memories, memory)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate memories for reembedding: %w", err)
	}
	return memories, nil
}

func readActiveMigrationMemoryIDs(ctx context.Context, db *sql.DB, postgres bool) ([]uuid.UUID, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM verbatim WHERE COALESCE(lifecycle_state, 'active') = 'active' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list active memories for replacement index: %w", err)
	}
	defer rows.Close()
	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if postgres {
			if err := rows.Scan(&id); err != nil {
				return nil, fmt.Errorf("read active PostgreSQL memory ID: %w", err)
			}
		} else {
			var rawID []byte
			if err := rows.Scan(&rawID); err != nil {
				return nil, fmt.Errorf("read active SQLite memory ID: %w", err)
			}
			id, err = uuid.FromBytes(rawID)
			if err != nil {
				return nil, fmt.Errorf("decode active memory ID: %w", err)
			}
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active memory IDs: %w", err)
	}
	return ids, nil
}

func hnswOptionsFromConfig(cfg config.HNSWConfig) vector.HNSWOptions {
	options := vector.DefaultHNSWOptions()
	if cfg.M > 0 {
		options.M = cfg.M
	}
	if cfg.Ml > 0 {
		options.Ml = cfg.Ml
	}
	if cfg.EfSearch > 0 {
		options.EfSearch = cfg.EfSearch
	}
	options.Seed = cfg.Seed
	return options
}

func (a *Application) buildEmbeddingMigrationIndex(ctx context.Context, embeddings []*entities.Embedding) (*vector.HNSWStore, error) {
	if a.hnswIndex == nil {
		return nil, nil
	}
	activeIDs, err := readActiveMigrationMemoryIDs(ctx, a.repository.DB(), a.config.Storage.Type == config.StoragePostgres)
	if err != nil {
		return nil, err
	}
	activeReplacements, err := activeMigrationEmbeddings(activeIDs, embeddings)
	if err != nil {
		return nil, err
	}
	candidate, err := vector.NewHNSWStore(
		embeddingMigrationSource{EmbeddingSource: a.repository, embeddings: activeReplacements},
		a.config.Embeddings.Dimension,
		"",
		hnswOptionsFromConfig(a.config.HNSW),
	)
	if err != nil {
		return nil, fmt.Errorf("create replacement HNSW index: %w", err)
	}
	candidate.SetModelHash(a.config.Embeddings.ModelHash)
	if err := candidate.BuildFromStore(ctx); err != nil {
		return nil, fmt.Errorf("build replacement HNSW index: %w", err)
	}
	if !candidate.IsReady() || candidate.Stats() != len(activeReplacements) {
		return nil, fmt.Errorf("replacement HNSW index is incomplete: ready=%t vectors=%d expected=%d", candidate.IsReady(), candidate.Stats(), len(activeReplacements))
	}
	return candidate, nil
}

func encodeEmbeddingMigration(ctx context.Context, embedder ports.Embedder, memories []embeddingMigrationMemory, modelHash string, dimension int) ([]*entities.Embedding, error) {
	if embedder == nil {
		return nil, fmt.Errorf("embedding migration has no target embedder")
	}
	if modelHash == "" || dimension <= 0 {
		return nil, fmt.Errorf("embedding migration target must declare a model hash and positive dimension")
	}
	embeddings := make([]*entities.Embedding, 0, len(memories))
	for _, memory := range memories {
		embeddingVector, err := embedder.Encode(ctx, memory.content)
		if err != nil {
			return nil, fmt.Errorf("embed memory %s: %w", memory.id, err)
		}
		if len(embeddingVector) != dimension {
			return nil, fmt.Errorf("embedding dimension mismatch for %s: got %d, expected %d", memory.id, len(embeddingVector), dimension)
		}
		embed := entities.NewEmbedding(memory.id, modelHash, embeddingVector).WithNormalization()
		if embed.ModelHash != modelHash || embed.Dim != dimension || len(embed.Vector) != dimension {
			return nil, fmt.Errorf("invalid embedding metadata for %s: hash=%s dimension=%d vector=%d", memory.id, embed.ModelHash, embed.Dim, len(embed.Vector))
		}
		embeddings = append(embeddings, embed)
	}
	return embeddings, nil
}

func activeMigrationEmbeddings(activeIDs []uuid.UUID, replacements []*entities.Embedding) ([]*entities.Embedding, error) {
	byID := make(map[uuid.UUID]*entities.Embedding, len(replacements))
	for _, embedding := range replacements {
		if embedding == nil {
			return nil, fmt.Errorf("replacement embedding set contains a nil row")
		}
		byID[embedding.ID] = embedding
	}
	result := make([]*entities.Embedding, 0, len(activeIDs))
	for _, id := range activeIDs {
		embed, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("replacement embedding missing for active memory %s", id)
		}
		result = append(result, embed)
	}
	return result, nil
}

func promoteEmbeddingMigration(ctx context.Context, tx *sql.Tx, postgres bool, memories []embeddingMigrationMemory, embeddings []*entities.Embedding) error {
	if tx == nil {
		return fmt.Errorf("embedding migration promotion requires a transaction")
	}
	if len(memories) != len(embeddings) {
		return fmt.Errorf("embedding migration promotion count mismatch: memories=%d embeddings=%d", len(memories), len(embeddings))
	}
	for i, memory := range memories {
		embed := embeddings[i]
		if embed == nil || embed.ID != memory.id {
			return fmt.Errorf("embedding migration promotion order mismatch at row %d", i)
		}
		var result sql.Result
		var err error
		if postgres {
			components := make([]string, len(embed.Vector))
			for j, value := range embed.Vector {
				components[j] = fmt.Sprintf("%g", value)
			}
			result, err = tx.ExecContext(ctx,
				`INSERT INTO embeddings (id, model_hash, dim, vector, normalized, created_at) VALUES ($1,$2,$3,$4::vector,$5,$6)
				 ON CONFLICT (id) DO UPDATE SET model_hash=EXCLUDED.model_hash, dim=EXCLUDED.dim, vector=EXCLUDED.vector, normalized=EXCLUDED.normalized, created_at=EXCLUDED.created_at`,
				memory.id, embed.ModelHash, embed.Dim, "["+strings.Join(components, ",")+"]", boolToInt(embed.Normalized), float64(embed.CreatedAt.Unix()))
		} else {
			vectorBytes := make([]byte, len(embed.Vector)*4)
			for j, value := range embed.Vector {
				binary.LittleEndian.PutUint32(vectorBytes[j*4:], math.Float32bits(value))
			}
			result, err = tx.ExecContext(ctx,
				`INSERT INTO embeddings (id, model_hash, dim, vector, normalized, created_at) VALUES (?,?,?,?,?,?)
				 ON CONFLICT(id) DO UPDATE SET model_hash=excluded.model_hash, dim=excluded.dim, vector=excluded.vector, normalized=excluded.normalized, created_at=excluded.created_at`,
				memory.id[:], embed.ModelHash, embed.Dim, vectorBytes, boolToInt(embed.Normalized), float64(embed.CreatedAt.Unix()))
		}
		if err != nil {
			return fmt.Errorf("promote embedding for memory %s: %w", memory.id, err)
		}
		if affected, err := result.RowsAffected(); err != nil || affected != 1 {
			return fmt.Errorf("promote embedding for memory %s affected %d rows: %v", memory.id, affected, err)
		}

		var fingerprintResult sql.Result
		if postgres {
			fingerprintResult, err = tx.ExecContext(ctx, `UPDATE fingerprints SET model_hash=$1 WHERE verbatim_id=$2`, embed.ModelHash, memory.id)
		} else {
			fingerprintResult, err = tx.ExecContext(ctx, `UPDATE fingerprints SET model_hash=? WHERE verbatim_id=?`, embed.ModelHash, memory.id[:])
		}
		if err != nil {
			return fmt.Errorf("promote fingerprint model for memory %s: %w", memory.id, err)
		}
		if affected, err := fingerprintResult.RowsAffected(); err != nil || affected != 1 {
			return fmt.Errorf("promote fingerprint model for memory %s affected %d rows: %v", memory.id, affected, err)
		}
	}
	return nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
