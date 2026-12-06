// PostgreSQL repository implementation
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgreSQLRepository implements all repository interfaces using PostgreSQL
type PostgreSQLRepository struct {
	db   *sql.DB
	opts PostgreSQLOptions
}

// PostgreSQLOptions holds configuration for PostgreSQL repository
type PostgreSQLOptions struct {
	URL                    string
	MaxConns               int
	MinConns               int
	MaxIdleTime            time.Duration
	MaxConnTime            time.Duration
	SessionNoteArchiveDays int
	DebugLogArchiveDays    int
}

// NewPostgreSQLRepository creates a new PostgreSQL repository
func NewPostgreSQLRepository(opts PostgreSQLOptions) (*PostgreSQLRepository, error) {
	if opts.SessionNoteArchiveDays <= 0 {
		opts.SessionNoteArchiveDays = 30
	}
	if opts.DebugLogArchiveDays <= 0 {
		opts.DebugLogArchiveDays = 7
	}
	db, err := sql.Open("pgx", opts.URL)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	db.SetMaxOpenConns(opts.MaxConns)
	db.SetMaxIdleConns(opts.MinConns)
	db.SetConnMaxIdleTime(opts.MaxIdleTime)
	db.SetConnMaxLifetime(opts.MaxConnTime)

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	if err := runPostgresMigrations(db); err != nil {
		return nil, fmt.Errorf("migration failed: %w", err)
	}

	return &PostgreSQLRepository{db: db, opts: opts}, nil
}

// Close closes the database connection
func (r *PostgreSQLRepository) Close() error {
	return r.db.Close()
}

// Begin starts a transaction
func (r *PostgreSQLRepository) Begin() (*sql.Tx, error) {
	return r.db.Begin()
}

// DB returns the underlying database connection
func (r *PostgreSQLRepository) DB() *sql.DB {
	return r.db
}

func postgresPlaceholders(start, count int) string {
	placeholders := make([]string, count)
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", start+i)
	}
	return strings.Join(placeholders, ", ")
}

func postgresUUIDArguments(ids []uuid.UUID) []interface{} {
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		args[i] = id.String()
	}
	return args
}

func postgresStringArguments(values []string) []interface{} {
	args := make([]interface{}, len(values))
	for i, value := range values {
		args[i] = value
	}
	return args
}

// StoreVerbatim implements VerbatimRepository
func (r *PostgreSQLRepository) StoreVerbatim(ctx context.Context, verbatim *entities.Verbatim) error {
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.StoreVerbatimTx(ctx, tx, verbatim); err != nil {
		return err
	}

	return tx.Commit()
}

// StoreVerbatimTx implements VerbatimRepository
func (r *PostgreSQLRepository) StoreVerbatimTx(ctx context.Context, tx *sql.Tx, v *entities.Verbatim) error {
	v.Metadata = lifecycleMetadata(v)
	metadataJSON, err := json.Marshal(v.Metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	metricsJSON, _ := json.Marshal(v.Metrics)

	_, err = tx.ExecContext(ctx,
		`INSERT INTO verbatim (id, content, token_count, created_at, valid_from, valid_until, kind, wing, room, metadata, metrics, lifecycle_state, superseded_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		v.ID, v.Content, v.TokenCount, float64(v.CreatedAt.Unix()), unixTimeOrNil(v.ValidFrom), unixTimeOrNil(v.ValidUntil), v.Kind, v.Wing, v.Room, metadataJSON, metricsJSON, lifecycleState(v), lifecycleUUID(v.SupersededBy),
	)
	if err == nil {
		err = recordFirstProvenance(ctx, tx, v, true)
	}
	return err
}

// DeleteVerbatimByID implements VerbatimRepository
func (r *PostgreSQLRepository) DeleteVerbatimByID(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin delete transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.deleteVerbatimByIDTx(ctx, tx, id, true); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteVerbatimByIDTx implements VerbatimRepository
func (r *PostgreSQLRepository) DeleteVerbatimByIDTx(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	return r.deleteVerbatimByIDTx(ctx, tx, id, false)
}

func (r *PostgreSQLRepository) deleteVerbatimByIDTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, requireFound bool) error {
	if err := syncBeliefSource(ctx, tx, id, nil, true); err != nil {
		return fmt.Errorf("failed to remove belief support: %w", err)
	}
	// Delete causal relations for fingerprints associated with this verbatim
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM causal_edges WHERE from_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = $1
		) OR to_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = $2
		)`, id, id); err != nil {
		return fmt.Errorf("failed to delete causal edges: %w", err)
	}

	// Delete causal nodes
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM causal_nodes WHERE id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = $1
		)`, id); err != nil {
		return fmt.Errorf("failed to delete causal nodes: %w", err)
	}

	// Delete embeddings
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE id = $1`, id); err != nil {
		return fmt.Errorf("failed to delete embeddings: %w", err)
	}

	// Delete fingerprints
	if _, err := tx.ExecContext(ctx, `DELETE FROM fingerprints WHERE verbatim_id = $1`, id); err != nil {
		return fmt.Errorf("failed to delete fingerprints: %w", err)
	}

	if requireFound {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_provenance WHERE verbatim_id=$1`, id); err != nil {
			return err
		}
	}
	// Delete verbatim
	result, err := tx.ExecContext(ctx, `DELETE FROM verbatim WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("failed to delete verbatim: %w", err)
	}
	if requireFound {
		count, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to check deleted verbatim: %w", err)
		}
		if count == 0 {
			return &NotFoundError{Resource: resourceVerbatim}
		}
	}
	return nil
}

// GetVerbatimByID implements VerbatimRepository
func (r *PostgreSQLRepository) GetVerbatimByID(ctx context.Context, id uuid.UUID) (*entities.Verbatim, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT id, content, token_count, created_at, valid_from, valid_until, kind, wing, room, metadata, metrics, summary, summary_tokens, lifecycle_state, superseded_by FROM verbatim WHERE id = $1`,
		id,
	)

	var v entities.Verbatim
	var metadataJSON, metricsJSON []byte
	var room sql.NullString
	var summary sql.NullString
	var lifecycleState sql.NullString
	var supersededBy sql.NullString
	var createdAt float64
	var validFrom, validUntil sql.NullFloat64

	err := row.Scan(&v.ID, &v.Content, &v.TokenCount, &createdAt, &validFrom, &validUntil, &v.Kind, &v.Wing, &room, &metadataJSON, &metricsJSON, &summary, &v.SummaryTokenCount, &lifecycleState, &supersededBy)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceVerbatim}
		}
		return nil, err
	}

	v.CreatedAt = time.Unix(int64(createdAt), 0)
	v.ValidFrom = nullableUnixTime(validFrom)
	v.ValidUntil = nullableUnixTime(validUntil)
	if room.Valid {
		v.Room = &room.String
	}
	if summary.Valid && summary.String != "" {
		v.Summary = &summary.String
	}
	if len(metadataJSON) > 0 {
		_ = json.Unmarshal(metadataJSON, &v.Metadata)
	}
	if len(metricsJSON) > 0 {
		_ = json.Unmarshal(metricsJSON, &v.Metrics)
	}
	hydrateLifecycleColumns(&v, lifecycleState.String, supersededBy)

	return &v, nil
}

// UpdateVerbatimSummary implements VerbatimRepository
func (r *PostgreSQLRepository) UpdateVerbatimSummary(ctx context.Context, id uuid.UUID, summary string, summaryTokens int) error {
	result, err := r.db.ExecContext(ctx,
		`UPDATE verbatim SET summary = $1, summary_tokens = $2 WHERE id = $3`,
		summary, summaryTokens, id,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get updated verbatim summary rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return &NotFoundError{Resource: resourceVerbatim}
	}
	return nil
}

// StoreFingerprint implements FingerprintRepository
func (r *PostgreSQLRepository) StoreFingerprint(ctx context.Context, fp *entities.Fingerprint) error {
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.StoreFingerprintTx(ctx, tx, fp); err != nil {
		return err
	}

	return tx.Commit()
}

// StoreFingerprintTx implements FingerprintRepository
func (r *PostgreSQLRepository) StoreFingerprintTx(ctx context.Context, tx *sql.Tx, fp *entities.Fingerprint) error {
	entitiesJSON, _ := json.Marshal(fp.Entities)
	subjectsJSON, _ := json.Marshal(fp.Subjects)
	dataJSON, _ := json.Marshal(fp.Data)

	var decision *string
	if fp.Decision != nil && *fp.Decision != "" {
		decision = fp.Decision
	}

	_, err := tx.ExecContext(ctx,
		`INSERT INTO fingerprints (id, verbatim_id, ftype, extracted_at, entities, subjects, decision, data, fact_count, token_estimate, model_hash)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		fp.ID, fp.VerbatimID, string(fp.Type), valueobjects.ExtractedAtSeconds(fp.ExtractedAt),
		entitiesJSON, subjectsJSON, decision, dataJSON,
		fp.FactCount, fp.TokenEstimate, fp.ModelHash,
	)
	return err
}

// GetFingerprintByID implements FingerprintRepository
func (r *PostgreSQLRepository) GetFingerprintByID(ctx context.Context, id uuid.UUID) (*entities.Fingerprint, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 WHERE f.id = $1`,
		id,
	)

	var fp entities.Fingerprint
	var ftype string
	var extractedAt float64
	var entitiesJSON, subjectsJSON, dataJSON []byte
	var decision sql.NullString

	err := row.Scan(&fp.ID, &fp.VerbatimID, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceFingerprint}
		}
		return nil, err
	}

	fp.Type = valueobjects.MemoryType(ftype)
	fp.ExtractedAt = valueobjects.TimeFromExtractedAtSeconds(extractedAt)

	if decision.Valid {
		fp.Decision = &decision.String
	}

	_ = json.Unmarshal(entitiesJSON, &fp.Entities)
	_ = json.Unmarshal(subjectsJSON, &fp.Subjects)
	_ = json.Unmarshal(dataJSON, &fp.Data)

	return &fp, nil
}

// GetFingerprintByVerbatimID implements FingerprintRepository
func (r *PostgreSQLRepository) GetFingerprintByVerbatimID(ctx context.Context, verbatimID uuid.UUID) (*entities.Fingerprint, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 WHERE f.verbatim_id = $1
		 ORDER BY f.extracted_at DESC, f.id DESC
		 LIMIT 1`,
		verbatimID,
	)

	var fp entities.Fingerprint
	var ftype string
	var extractedAt float64
	var entitiesJSON, subjectsJSON, dataJSON []byte
	var decision sql.NullString

	err := row.Scan(&fp.ID, &fp.VerbatimID, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceFingerprint}
		}
		return nil, err
	}

	fp.Type = valueobjects.MemoryType(ftype)
	fp.ExtractedAt = valueobjects.TimeFromExtractedAtSeconds(extractedAt)

	if decision.Valid {
		fp.Decision = &decision.String
	}

	_ = json.Unmarshal(entitiesJSON, &fp.Entities)
	_ = json.Unmarshal(subjectsJSON, &fp.Subjects)
	_ = json.Unmarshal(dataJSON, &fp.Data)

	return &fp, nil
}

// GetRecentFingerprintsByWing implements FingerprintRepository
func (r *PostgreSQLRepository) GetRecentFingerprintsByWing(ctx context.Context, wing string, excludeID uuid.UUID, limit int) ([]*entities.Fingerprint, error) {
	tx, err := r.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds
	return r.GetRecentFingerprintsByWingTx(ctx, tx, wing, excludeID, limit)
}

// GetRecentFingerprintsByWingTx implements FingerprintRepository
func (r *PostgreSQLRepository) GetRecentFingerprintsByWingTx(ctx context.Context, tx *sql.Tx, wing string, excludeID uuid.UUID, limit int) ([]*entities.Fingerprint, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 JOIN verbatim v ON f.verbatim_id = v.id
		 WHERE v.wing = $1 AND f.id != $2
	   AND COALESCE(v.lifecycle_state, 'active') = 'active'
	   AND (v.valid_until IS NULL OR v.valid_until >= EXTRACT(EPOCH FROM NOW()))
		 ORDER BY f.extracted_at DESC
		 LIMIT $3`,
		wing, excludeID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var fingerprints []*entities.Fingerprint
	for rows.Next() {
		fp := &entities.Fingerprint{}
		var ftype string
		var extractedAt float64
		var entitiesJSON, subjectsJSON, dataJSON []byte
		var decision sql.NullString

		err := rows.Scan(&fp.ID, &fp.VerbatimID, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
		if err != nil {
			continue
		}

		fp.Type = valueobjects.MemoryType(ftype)
		fp.ExtractedAt = valueobjects.TimeFromExtractedAtSeconds(extractedAt)
		if decision.Valid {
			fp.Decision = &decision.String
		}
		_ = json.Unmarshal(entitiesJSON, &fp.Entities)
		_ = json.Unmarshal(subjectsJSON, &fp.Subjects)
		_ = json.Unmarshal(dataJSON, &fp.Data)

		fingerprints = append(fingerprints, fp)
	}

	return fingerprints, nil
}

// StoreEmbedding implements EmbeddingRepository
func (r *PostgreSQLRepository) StoreEmbedding(ctx context.Context, emb *entities.Embedding) error {
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.StoreEmbeddingTx(ctx, tx, emb); err != nil {
		return err
	}

	return tx.Commit()
}

// StoreEmbeddingTx implements EmbeddingRepository
func (r *PostgreSQLRepository) StoreEmbeddingTx(ctx context.Context, tx *sql.Tx, emb *entities.Embedding) error {
	// pgvector uses a specialized format for vectors: [1,2,3]
	// We'll handle this in PGVectorStore which will use the VECTOR type.
	// This Repository method is for generic embedding storage (T2).
	// We'll store it as a BYTEA in Postgres if not using pgvector,
	// but since we want to support pgvector, we'll use its format.
	// Wait, if I use the VECTOR type, I need to pass a string or a float array.

	vectorStr := "["
	for i, v := range emb.Vector {
		if i > 0 {
			vectorStr += ","
		}
		vectorStr += fmt.Sprintf("%f", v)
	}
	vectorStr += "]"
	normalized := 0
	if emb.Normalized {
		normalized = 1
	}

	_, err := tx.ExecContext(ctx,
		`INSERT INTO embeddings (id, model_hash, dim, vector, normalized, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		emb.ID, emb.ModelHash, emb.Dim, vectorStr, normalized, float64(emb.CreatedAt.Unix()),
	)
	return err
}

// GetEmbeddingByID implements EmbeddingRepository
func (r *PostgreSQLRepository) GetEmbeddingByID(ctx context.Context, id uuid.UUID) (*entities.Embedding, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT id, model_hash, dim, vector::text, normalized, created_at FROM embeddings WHERE id = $1`,
		id,
	)

	var emb entities.Embedding
	var createdAt float64
	var vectorText string
	var normalized int

	err := row.Scan(&emb.ID, &emb.ModelHash, &emb.Dim, &vectorText, &normalized, &createdAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("embedding not found")
		}
		return nil, err
	}
	emb.Vector, err = decodePostgresVector(vectorText)
	if err != nil {
		return nil, err
	}

	emb.CreatedAt = time.Unix(int64(createdAt), 0)
	emb.Normalized = normalized != 0

	return &emb, nil
}

// AddNode implements CausalGraphRepository
func (r *PostgreSQLRepository) AddNode(ctx context.Context, node *entities.CausalNode) error {
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.AddNodeTx(ctx, tx, node); err != nil {
		return err
	}

	return tx.Commit()
}

// AddNodeTx implements CausalGraphRepository
func (r *PostgreSQLRepository) AddNodeTx(ctx context.Context, tx *sql.Tx, node *entities.CausalNode) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO causal_nodes (id, node_type, summary, timestamp, wing, room)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (id) DO NOTHING`,
		node.ID, node.Type, node.Summary, float64(node.Timestamp.Unix()), node.Wing, node.Room,
	)
	return err
}

// AddEdge implements CausalGraphRepository
func (r *PostgreSQLRepository) AddEdge(ctx context.Context, edge *entities.CausalEdge) error {
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if err := r.AddEdgeTx(ctx, tx, edge); err != nil {
		return err
	}

	return tx.Commit()
}

// AddEdgeTx implements CausalGraphRepository
func (r *PostgreSQLRepository) AddEdgeTx(ctx context.Context, tx *sql.Tx, edge *entities.CausalEdge) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO causal_edges (from_id, to_id, relation, weight, detected_at, confidence, status, evidence, detector)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (from_id, to_id, relation) DO NOTHING`,
		edge.FromID, edge.ToID, string(edge.Relation), edge.Weight, float64(edge.DetectedAt.Unix()), edge.Confidence, edge.Status, edge.Evidence, edge.Detector,
	)
	return err
}

// HasEdge implements CausalGraphRepository
func (r *PostgreSQLRepository) HasEdge(ctx context.Context, fromID, toID uuid.UUID) bool {
	var count int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM causal_edges WHERE COALESCE(status, 'confirmed') = 'confirmed' AND ((from_id = $1 AND to_id = $2) OR (from_id = $3 AND to_id = $4))`,
		fromID, toID, toID, fromID,
	).Scan(&count)
	return err == nil && count > 0
}

func (r *PostgreSQLRepository) RelationBetween(ctx context.Context, fromID, toID uuid.UUID) (valueobjects.RelationType, bool) {
	var relation string
	err := r.db.QueryRowContext(ctx, `SELECT relation FROM causal_edges WHERE COALESCE(status, 'confirmed') = 'confirmed' AND ((from_id=$1 AND to_id=$2) OR (from_id=$3 AND to_id=$4)) ORDER BY confidence DESC LIMIT 1`, fromID, toID, toID, fromID).Scan(&relation)
	if err != nil {
		return "", false
	}
	return valueobjects.RelationType(relation), true
}

// GetRelationsBetween returns confirmed directed edges whose two endpoints
// are in candidateIDs. Stable de-duplication and two-sided chunking preserve
// cross-chunk edges while bounding the generated query size.
func (r *PostgreSQLRepository) GetRelationsBetween(ctx context.Context, candidateIDs []uuid.UUID) ([]*entities.CausalEdge, error) {
	ids := stableUniqueUUIDs(candidateIDs)
	if len(ids) == 0 {
		return nil, nil
	}
	var edges []*entities.CausalEdge
	for fromStart := 0; fromStart < len(ids); fromStart += causalRelationIDBatchSize {
		fromEnd := min(fromStart+causalRelationIDBatchSize, len(ids))
		fromIDs := ids[fromStart:fromEnd]
		for toStart := 0; toStart < len(ids); toStart += causalRelationIDBatchSize {
			toEnd := min(toStart+causalRelationIDBatchSize, len(ids))
			toIDs := ids[toStart:toEnd]
			//nolint:gosec // G202: generated placeholder lists contain no user-controlled SQL.
			query := `SELECT from_id, to_id, relation, weight, detected_at, confidence, status, evidence, detector
				FROM causal_edges
				WHERE COALESCE(status, 'confirmed') = 'confirmed'
				AND from_id IN (` + postgresPlaceholders(1, len(fromIDs)) + `)
				AND to_id IN (` + postgresPlaceholders(len(fromIDs)+1, len(toIDs)) + `)
				ORDER BY from_id, to_id, confidence DESC, relation ASC`
			args := make([]interface{}, 0, len(fromIDs)+len(toIDs))
			for _, id := range fromIDs {
				args = append(args, id)
			}
			for _, id := range toIDs {
				args = append(args, id)
			}
			rows, err := r.db.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, fmt.Errorf("query causal relations: %w", err)
			}
			for rows.Next() {
				var edge entities.CausalEdge
				var detectedAt float64
				if err := rows.Scan(&edge.FromID, &edge.ToID, &edge.Relation, &edge.Weight, &detectedAt, &edge.Confidence, &edge.Status, &edge.Evidence, &edge.Detector); err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("scan causal relation: %w", err)
				}
				edge.DetectedAt = time.Unix(int64(detectedAt), 0)
				edges = append(edges, &edge)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("iterate causal relations: %w", err)
			}
			if err := rows.Close(); err != nil {
				return nil, fmt.Errorf("close causal relation rows: %w", err)
			}
		}
	}
	return edges, nil
}

// GetChain implements CausalGraphRepository
func (r *PostgreSQLRepository) GetChain(ctx context.Context, id uuid.UUID, maxDepth, maxNodes int) ([]*entities.CausalNode, bool, error) {
	nodes, truncated, err := traverseCausalNodes(ctx, id, maxDepth, maxNodes, true, func(ctx context.Context, frontier, visited []uuid.UUID, limit int) ([]*entities.CausalNode, error) {
		return r.getCausalNeighbors(ctx, frontier, visited, limit, true)
	})
	if err != nil {
		return nil, false, fmt.Errorf("get causal chain: %w", err)
	}
	return nodes, truncated, nil
}

// GetConsequences implements CausalGraphRepository
func (r *PostgreSQLRepository) GetConsequences(ctx context.Context, id uuid.UUID, maxDepth, maxNodes int) ([]*entities.CausalNode, bool, error) {
	nodes, truncated, err := traverseCausalNodes(ctx, id, maxDepth, maxNodes, false, func(ctx context.Context, frontier, visited []uuid.UUID, limit int) ([]*entities.CausalNode, error) {
		return r.getCausalNeighbors(ctx, frontier, visited, limit, false)
	})
	if err != nil {
		return nil, false, fmt.Errorf("get causal consequences: %w", err)
	}
	return nodes, truncated, nil
}

func (r *PostgreSQLRepository) getCausalNeighbors(ctx context.Context, frontier, visited []uuid.UUID, limit int, ancestors bool) ([]*entities.CausalNode, error) {
	if len(frontier) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(frontier)+len(visited)+1)
	frontierValues := make([]string, len(frontier))
	for i, id := range frontier {
		args = append(args, id)
		frontierValues[i] = fmt.Sprintf("($%d::uuid)", len(args))
	}
	visitedValues := make([]string, len(visited))
	for i, id := range visited {
		args = append(args, id)
		visitedValues[i] = fmt.Sprintf("($%d::uuid)", len(args))
	}
	args = append(args, limit)
	limitPlaceholder := fmt.Sprintf("$%d", len(args))

	neighborJoin, frontierColumn := causalEdgeFromID, causalEdgeToID
	if !ancestors {
		neighborJoin, frontierColumn = causalEdgeToID, causalEdgeFromID
	}
	//nolint:gosec // G201: interpolated fragments are generated placeholders and fixed column expressions.
	query := fmt.Sprintf(`
		WITH frontier(id) AS (VALUES %s), visited(id) AS (VALUES %s)
		SELECT DISTINCT n.id, n.node_type, n.summary, n.timestamp, n.wing, n.room
		FROM causal_edges e
		JOIN causal_nodes n ON n.id = %s
		WHERE %s IN (SELECT id FROM frontier)
		  AND n.id NOT IN (SELECT id FROM visited)
		  AND COALESCE(e.status, 'confirmed') = 'confirmed'
		ORDER BY n.id
		LIMIT %s`, strings.Join(frontierValues, ","), strings.Join(visitedValues, ","), neighborJoin, frontierColumn, limitPlaceholder)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query causal neighbors: %w", err)
	}
	defer rows.Close()
	return r.scanCausalNodes(rows)
}

func (r *PostgreSQLRepository) scanCausalNodes(rows *sql.Rows) ([]*entities.CausalNode, error) {
	var nodes []*entities.CausalNode
	for rows.Next() {
		node := &entities.CausalNode{}
		var timestamp float64
		var room sql.NullString

		if err := rows.Scan(&node.ID, &node.Type, &node.Summary, &timestamp, &node.Wing, &room); err != nil {
			return nil, err
		}
		node.Timestamp = time.Unix(int64(timestamp), 0)
		if room.Valid {
			node.Room = &room.String
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}

// GetParents implements CausalGraphRepository
func (r *PostgreSQLRepository) GetParents(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	query := `
		SELECT n.id, n.node_type, n.summary, n.timestamp, n.wing, n.room
		FROM causal_nodes n
		JOIN causal_edges e ON n.id = e.from_id
		WHERE e.to_id = $1`
	args := []interface{}{nodeID}

	if len(relations) > 0 {
		placeholders := make([]string, len(relations))
		for i, rel := range relations {
			placeholders[i] = fmt.Sprintf("$%d", i+2)
			args = append(args, string(rel))
		}
		//nolint:gosec // G202: placeholders are generated from argument positions; relation values remain bound parameters.
		//nolint:gosec // G202: placeholders are generated from argument positions; relation values remain bound parameters.
		query += " AND e.relation IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " AND COALESCE(e.status, 'confirmed') = 'confirmed'"

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanCausalNodes(rows)
}

// GetChildren implements CausalGraphRepository
func (r *PostgreSQLRepository) GetChildren(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	query := `
		SELECT n.id, n.node_type, n.summary, n.timestamp, n.wing, n.room
		FROM causal_nodes n
		JOIN causal_edges e ON n.id = e.to_id
		WHERE e.from_id = $1 AND COALESCE(e.status, 'confirmed') = 'confirmed'`
	args := []interface{}{nodeID}
	if len(relations) > 0 {
		placeholders := make([]string, len(relations))
		for i, rel := range relations {
			placeholders[i] = fmt.Sprintf("$%d", i+2)
			args = append(args, string(rel))
		}
		//nolint:gosec // G202: placeholders are generated from argument positions; relation values remain bound parameters.
		query += " AND e.relation IN (" + strings.Join(placeholders, ",") + ")"
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return r.scanCausalNodes(rows)
}

// RegisterModel implements ModelRepository
func (r *PostgreSQLRepository) RegisterModel(ctx context.Context, model *entities.EmbeddingModel) error {
	metadataJSON, _ := json.Marshal(model.Metadata)
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO embedding_models (model_hash, model_name, dimension, created_at, metadata)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (model_hash) DO NOTHING`,
		model.ModelHash, model.ModelName, model.Dimension, float64(model.CreatedAt.Unix()), metadataJSON,
	)
	return err
}

// GetAllModels implements ModelRepository
func (r *PostgreSQLRepository) GetAllModels(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT model_hash FROM embedding_models`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var models []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err == nil {
			models = append(models, m)
		}
	}
	return models, nil
}

// GetStats implements StatsRepository
func (r *PostgreSQLRepository) GetStats(ctx context.Context) (*valueobjects.Stats, error) {
	stats := valueobjects.NewStats()

	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(token_count), 0) FROM verbatim`).Scan(&stats.VerbatimCount, &stats.TotalTokens); err != nil {
		return nil, fmt.Errorf("get stats verbatim totals: %w", err)
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fingerprints`).Scan(&stats.FingerprintCount); err != nil {
		return nil, fmt.Errorf("get stats fingerprint count: %w", err)
	}
	if err := r.db.QueryRowContext(ctx, activeEmbeddingCountQuery).Scan(&stats.EmbeddingCount); err != nil {
		return nil, fmt.Errorf("get stats embedding count: %w", err)
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM causal_nodes`).Scan(&stats.CausalNodeCount); err != nil {
		return nil, fmt.Errorf("get stats causal node count: %w", err)
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM causal_edges`).Scan(&stats.CausalEdgeCount); err != nil {
		return nil, fmt.Errorf("get stats causal edge count: %w", err)
	}

	typeRows, err := r.db.QueryContext(ctx, `SELECT ftype, COUNT(*) FROM fingerprints GROUP BY ftype`)
	if err != nil {
		return nil, fmt.Errorf("get stats type counts: %w", err)
	}
	defer typeRows.Close()
	for typeRows.Next() {
		var t string
		var count int
		if err := typeRows.Scan(&t, &count); err != nil {
			return nil, fmt.Errorf("scan stats type count: %w", err)
		}
		stats.TypeCounts[t] = count
	}
	if err := typeRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stats type counts: %w", err)
	}

	wingRows, err := r.db.QueryContext(ctx, `SELECT DISTINCT wing FROM verbatim ORDER BY wing LIMIT 20`)
	if err != nil {
		return nil, fmt.Errorf("get stats active wings: %w", err)
	}
	defer wingRows.Close()
	for wingRows.Next() {
		var wing string
		if err := wingRows.Scan(&wing); err != nil {
			return nil, fmt.Errorf("scan stats active wing: %w", err)
		}
		stats.ActiveWings = append(stats.ActiveWings, wing)
	}
	if err := wingRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stats active wings: %w", err)
	}

	return stats, nil
}

// GetTimeline implements StatsRepository
func (r *PostgreSQLRepository) GetTimeline(ctx context.Context, wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) ([]*valueobjects.TimelineItem, error) {
	query, args, err := buildPostgreSQLTimelineQuery(wing, room, memType, since, until, limit, cursor)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*valueobjects.TimelineItem
	for rows.Next() {
		var uid, cursorID uuid.UUID
		var memTypeStr string
		var extractedAt float64
		var dataJSON []byte
		var wingStr string
		var lifecycleState string

		if err := rows.Scan(&uid, &cursorID, &memTypeStr, &extractedAt, &dataJSON, &wingStr, &lifecycleState); err != nil {
			continue
		}

		var data valueobjects.FingerprintData
		_ = json.Unmarshal(dataJSON, &data)

		summary := ""
		if len(data.Subject) > 0 {
			summary = data.Subject[0]
		}
		if summary == "" && data.Decision != "" {
			summary = data.Decision
		}
		if summary == "" {
			summary = "Memory " + uid.String()[:8]
		}

		items = append(items, &valueobjects.TimelineItem{
			ID:              uid.String(),
			CursorID:        cursorID.String(),
			Timestamp:       valueobjects.TimeFromExtractedAtSeconds(extractedAt).Format("2006-01-02 15:04"),
			CursorTimestamp: valueobjects.TimeFromExtractedAtSeconds(extractedAt).UTC().Format(time.RFC3339Nano),
			Type:            valueobjects.MemoryType(memTypeStr),
			LifecycleState:  lifecycleState,
			Summary:         summary,
			Wing:            wingStr,
		})
	}

	return items, nil
}

func buildPostgreSQLTimelineQuery(wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) (string, []interface{}, error) {
	query := `
		SELECT v.id, f.id, f.ftype, f.extracted_at, f.data, v.wing, COALESCE(v.lifecycle_state, 'active')
		FROM fingerprints f
		JOIN verbatim v ON f.verbatim_id = v.id
		WHERE 1=1`
	args := []interface{}{}
	argIdx := 1

	if wing != "" {
		query += fmt.Sprintf(" AND v.wing = $%d", argIdx)
		args = append(args, wing)
		argIdx++
	}

	if room != nil {
		query += fmt.Sprintf(" AND v.room = $%d", argIdx)
		args = append(args, *room)
		argIdx++
	}
	if memType != nil {
		query += fmt.Sprintf(" AND f.ftype = $%d", argIdx)
		args = append(args, string(*memType))
		argIdx++
	}
	if since != nil {
		timestamp, err := valueobjects.ParseTimelineBound(*since, false)
		if err != nil {
			return "", nil, fmt.Errorf("invalid since value %q: %w", *since, err)
		}
		query += fmt.Sprintf(" AND f.extracted_at >= $%d", argIdx)
		args = append(args, valueobjects.TimelineBoundStoredValue(timestamp, false))
		argIdx++
	}
	if until != nil {
		timestamp, err := valueobjects.ParseTimelineBound(*until, true)
		if err != nil {
			return "", nil, fmt.Errorf("invalid until value %q: %w", *until, err)
		}
		query += fmt.Sprintf(" AND f.extracted_at <= $%d", argIdx)
		args = append(args, valueobjects.TimelineBoundStoredValue(timestamp, true))
		argIdx++
	}
	if cursor != nil && *cursor != "" {
		timestamp, cursorID, legacy, err := valueobjects.ParseTimelineCursor(*cursor)
		if err != nil {
			return "", nil, fmt.Errorf("invalid timeline cursor: %w", err)
		}
		if legacy {
			query += fmt.Sprintf(" AND f.extracted_at < $%d", argIdx)
			args = append(args, valueobjects.ExtractedAtSeconds(timestamp))
		} else {
			id, _ := uuid.Parse(cursorID) // ParseTimelineCursor validates the UUID.
			query += fmt.Sprintf(" AND (f.extracted_at < $%d OR (f.extracted_at = $%d AND f.id < $%d))", argIdx, argIdx+1, argIdx+2)
			args = append(args, valueobjects.ExtractedAtSeconds(timestamp), valueobjects.ExtractedAtSeconds(timestamp), id)
		}
	}

	if limit <= 0 {
		limit = 100
	}
	query += fmt.Sprintf(" ORDER BY f.extracted_at DESC, f.id DESC LIMIT %d", limit)
	return query, args, nil
}

// ArchiveOldMemories implements StatsRepository
func (r *PostgreSQLRepository) ArchiveOldMemories(ctx context.Context) (*valueobjects.ArchiveResult, error) {
	result := &valueobjects.ArchiveResult{}
	now := float64(time.Now().Unix())

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin archive transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	sessionIDs, sessionTokens, err := collectPostgresArchiveTargets(ctx, tx, "session_note", now-float64(r.opts.SessionNoteArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	debugIDs, debugTokens, err := collectPostgresArchiveTargets(ctx, tx, "debug_log", now-float64(r.opts.DebugLogArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	result.SessionNotes = len(sessionIDs)
	result.DebugLogs = len(debugIDs)
	result.TokensArchived = sessionTokens + debugTokens
	result.TokensFreed = result.TokensArchived

	allIDs := append(append([]uuid.UUID(nil), sessionIDs...), debugIDs...)
	for _, id := range allIDs {
		if err := updateLifecycle(ctx, tx, id, entities.LifecycleArchived, nil, true); err != nil {
			return nil, fmt.Errorf("failed to archive memory %s: %w", id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM overlap_cache WHERE ttl < $1`, now); err != nil {
		return nil, fmt.Errorf("failed to purge overlap cache: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit archive transaction: %w", err)
	}
	return result, nil
}

// PreviewArchiveOldMemories implements ArchivePreviewRepository without changing lifecycle state.
func (r *PostgreSQLRepository) PreviewArchiveOldMemories(ctx context.Context) (*valueobjects.ArchiveResult, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin read-only PostgreSQL archive preview: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only transaction
	now := float64(time.Now().Unix())
	sessionIDs, sessionTokens, err := collectPostgresArchiveTargets(ctx, tx, "session_note", now-float64(r.opts.SessionNoteArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	debugIDs, debugTokens, err := collectPostgresArchiveTargets(ctx, tx, "debug_log", now-float64(r.opts.DebugLogArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	tokens := sessionTokens + debugTokens
	return &valueobjects.ArchiveResult{SessionNotes: len(sessionIDs), DebugLogs: len(debugIDs), TokensArchived: tokens, TokensFreed: tokens}, nil
}

func collectPostgresArchiveTargets(ctx context.Context, tx *sql.Tx, ftype string, threshold float64) ([]uuid.UUID, int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT v.id, v.token_count FROM verbatim v JOIN fingerprints f ON v.id = f.verbatim_id WHERE v.created_at < $1 AND f.ftype = $2 AND COALESCE(v.lifecycle_state, 'active') = 'active'`, threshold, ftype)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to select %s memories for archive: %w", ftype, err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	tokens := 0
	for rows.Next() {
		var id uuid.UUID
		var tokenCount int
		if err := rows.Scan(&id, &tokenCount); err != nil {
			return nil, 0, fmt.Errorf("failed to scan %s archive target: %w", ftype, err)
		}
		ids = append(ids, id)
		tokens += tokenCount
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate %s archive targets: %w", ftype, err)
	}
	return ids, tokens, nil
}

// ClearAll implements StatsRepository
func (r *PostgreSQLRepository) ClearAll(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds
	if _, err := tx.ExecContext(ctx, `DELETE FROM belief_sources`); err != nil {
		return fmt.Errorf("failed to clear belief supports: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM belief_feedback`); err != nil {
		return fmt.Errorf("failed to clear belief feedback: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM beliefs`); err != nil {
		return fmt.Errorf("failed to clear beliefs: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `TRUNCATE verbatim CASCADE`); err != nil {
		return fmt.Errorf("failed to clear verbatim and related data: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `TRUNCATE overlap_cache`); err != nil {
		return fmt.Errorf("failed to clear overlap cache: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `TRUNCATE webhook_dlq`); err != nil {
		return fmt.Errorf("failed to clear webhook dead-letter queue: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit clear transaction: %w", err)
	}
	return nil
}

// ClearByRoom implements StatsRepository
func (r *PostgreSQLRepository) ClearByRoom(ctx context.Context, wing string, room *string) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	var roomCondition string
	args := []interface{}{wing}
	if room != nil {
		roomCondition = "AND room = $2"
		args = append(args, *room)
	} else {
		roomCondition = "AND room IS NULL"
	}

	var count int
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM verbatim WHERE wing = $1 "+roomCondition, args...).Scan(&count)
	if err != nil {
		return 0, err
	}
	//nolint:gosec // G202: roomCondition is selected from fixed SQL fragments; all user values are bound.
	sourceRows, err := tx.QueryContext(ctx, "SELECT id FROM verbatim WHERE wing = $1 "+roomCondition, args...)
	if err != nil {
		return 0, fmt.Errorf("failed to select belief support sources for clear: %w", err)
	}
	var sourceIDs []uuid.UUID
	for sourceRows.Next() {
		var id uuid.UUID
		if err := sourceRows.Scan(&id); err != nil {
			_ = sourceRows.Close()
			return 0, err
		}
		sourceIDs = append(sourceIDs, id)
	}
	if err := sourceRows.Err(); err != nil {
		_ = sourceRows.Close()
		return 0, err
	}
	_ = sourceRows.Close()
	for _, id := range sourceIDs {
		if err := syncBeliefSource(ctx, tx, id, nil, true); err != nil {
			return 0, fmt.Errorf("failed to remove belief support for %s: %w", id, err)
		}
	}

	// roomCondition is selected from fixed SQL fragments; values remain parameterized.
	//nolint:gosec // G202: roomCondition is selected from fixed SQL fragments; all user values are bound.
	if _, err := tx.ExecContext(ctx, "DELETE FROM memory_provenance WHERE verbatim_id IN (SELECT id FROM verbatim WHERE wing = $1 "+roomCondition+")", args...); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM verbatim WHERE wing = $1 "+roomCondition, args...) //nolint:gosec // roomCondition is a fixed SQL fragment
	if err != nil {
		return 0, err
	}

	return count, tx.Commit()
}

// ClearByIDs implements StatsRepository
func (r *PostgreSQLRepository) ClearByIDs(ctx context.Context, ids []uuid.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	ids = uniqueUUIDsStable(ids)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin clear transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	var count int64
	for start := 0; start < len(ids); start += clearByIDsBatchSize {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("clear canceled: %w", err)
		}
		end := min(start+clearByIDsBatchSize, len(ids))
		for _, id := range ids[start:end] {
			if err := syncBeliefSource(ctx, tx, id, nil, true); err != nil {
				return 0, fmt.Errorf("failed to remove belief support for %s: %w", id, err)
			}
		}
		args := postgresUUIDArguments(ids[start:end])
		//nolint:gosec // G202: placeholder list is generated; IDs remain bound parameters.
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_provenance WHERE verbatim_id IN (`+postgresPlaceholders(1, len(args))+`)`, args...); err != nil {
			return 0, err
		}
		query := `DELETE FROM verbatim WHERE id IN (` + postgresPlaceholders(1, len(args)) + `)` //nolint:gosec // placeholders are generated, IDs are bound
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("failed to clear verbatim IDs: %w", err)
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("failed to count cleared verbatims: %w", err)
		}
		count += deleted
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit clear transaction: %w", err)
	}
	return int(count), nil
}

// StoreTags implements TagRepository
func (r *PostgreSQLRepository) StoreTags(ctx context.Context, verbatimID uuid.UUID, tags []string, tagType string) error {
	if len(tags) == 0 {
		return nil
	}
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		_, _ = r.db.ExecContext(ctx,
			`INSERT INTO memory_tags (verbatim_id, tag, tag_type) VALUES ($1, $2, $3)
			 ON CONFLICT (verbatim_id, tag, tag_type) DO NOTHING`,
			verbatimID, tag, tagType,
		)
	}
	return nil
}

// GetVerbatimsByTags implements TagRepository
func (r *PostgreSQLRepository) GetVerbatimsByTags(ctx context.Context, tags []string, limit int) ([]uuid.UUID, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	args := postgresStringArguments(tags)
	for i := range args {
		args[i] = strings.ToLower(strings.TrimSpace(args[i].(string)))
	}
	args = append(args, limit)
	query := `SELECT DISTINCT verbatim_id FROM memory_tags WHERE LOWER(tag) IN (` + postgresPlaceholders(1, len(tags)) + `) LIMIT $` + fmt.Sprint(len(args)) //nolint:gosec // placeholders are generated, tags are bound
	rows, err := r.db.QueryContext(ctx,
		query,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// GetTagsForVerbatim implements TagRepository
func (r *PostgreSQLRepository) GetTagsForVerbatim(ctx context.Context, verbatimID uuid.UUID) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT tag FROM memory_tags WHERE verbatim_id = $1`,
		verbatimID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err == nil {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

// GetCandidatesWithEmbeddings implements EmbeddingSource
func (r *PostgreSQLRepository) GetCandidatesWithEmbeddings(ctx context.Context, ids []uuid.UUID, wing, room *string) ([]*entities.Candidate, error) {
	return r.getCandidatesWithEmbeddings(ctx, ids, wing, room, false)
}

// GetCausalCandidates hydrates active and contested causal evidence outside
// the active-only vector-search path.
func (r *PostgreSQLRepository) GetCausalCandidates(ctx context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	return r.getCandidatesWithEmbeddings(ctx, ids, nil, nil, true)
}

func (r *PostgreSQLRepository) getCandidatesWithEmbeddings(ctx context.Context, ids []uuid.UUID, wing, room *string, includeContested bool) ([]*entities.Candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var candidates []*entities.Candidate
	for _, batch := range candidateIDBatches(ids) {
		args := postgresUUIDArguments(batch)
		lifecycleFilter := `COALESCE(v.lifecycle_state, 'active') = 'active'`
		if includeContested {
			lifecycleFilter = `COALESCE(v.lifecycle_state, 'active') IN ('active', 'contested')`
		}
		//nolint:gosec // G202: lifecycleFilter is a fixed SQL fragment; placeholders are generated and IDs are bound.
		query := `
		SELECT v.id, v.content, v.wing, v.room, v.token_count, v.created_at, v.valid_from, v.valid_until, v.kind, v.metadata,
		       v.lifecycle_state, v.superseded_by,
			   v.summary, v.summary_tokens,
			   f.id, f.ftype, f.fact_count, f.token_estimate, f.model_hash, f.data,
		   e.vector::text
		FROM verbatim v
		JOIN fingerprints f ON v.id = f.verbatim_id
		JOIN embeddings e ON v.id = e.id
		WHERE ` + lifecycleFilter + ` AND v.id IN (` + postgresPlaceholders(1, len(args)) + `)
		`
		rows, err := r.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}

		for rows.Next() {
			var vID, fID uuid.UUID
			var vContent, vWing, vKind, fType, fModelHash string
			var vMetadata []byte
			var lifecycleState string
			var supersededBy sql.NullString
			var vRoom sql.NullString
			var vSummary sql.NullString
			var vTokenCount, vSummaryTokens, fFactCount, fTokenEstimate int
			var vCreatedAt float64
			var vValidFrom, vValidUntil sql.NullFloat64
			var fData []byte
			var vectorText string

			err := rows.Scan(
				&vID, &vContent, &vWing, &vRoom, &vTokenCount, &vCreatedAt, &vValidFrom, &vValidUntil, &vKind, &vMetadata,
				&lifecycleState, &supersededBy, &vSummary, &vSummaryTokens,
				&fID, &fType, &fFactCount, &fTokenEstimate, &fModelHash, &fData,
				&vectorText,
			)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan PostgreSQL candidate embedding: %w", err)
			}
			vector, err := decodePostgresVector(vectorText)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}

			if wing != nil && vWing != *wing {
				continue
			}
			if room != nil && (!vRoom.Valid || vRoom.String != *room) {
				continue
			}

			verbatim := &entities.Verbatim{
				ID:                vID,
				Content:           vContent,
				Wing:              vWing,
				TokenCount:        vTokenCount,
				SummaryTokenCount: vSummaryTokens,
				CreatedAt:         time.Unix(int64(vCreatedAt), 0),
				ValidFrom:         nullableUnixTime(vValidFrom),
				ValidUntil:        nullableUnixTime(vValidUntil),
				Kind:              valueobjects.MemoryKind(vKind),
			}
			if len(vMetadata) > 0 {
				_ = json.Unmarshal(vMetadata, &verbatim.Metadata)
			}
			hydrateLifecycleColumns(verbatim, lifecycleState, supersededBy)
			if vRoom.Valid {
				verbatim.Room = &vRoom.String
			}
			if vSummary.Valid && vSummary.String != "" {
				verbatim.Summary = &vSummary.String
			}

			fp := &entities.Fingerprint{
				ID:            fID,
				VerbatimID:    vID,
				Type:          valueobjects.MemoryType(fType),
				FactCount:     fFactCount,
				TokenEstimate: fTokenEstimate,
				ModelHash:     fModelHash,
			}
			_ = json.Unmarshal(fData, &fp.Data)

			candidates = append(candidates, entities.NewCandidate(fp, verbatim, vector))
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

	}
	return candidates, nil
}

// GetAllEmbeddings implements EmbeddingSource
func (r *PostgreSQLRepository) GetAllEmbeddings(ctx context.Context) ([]*entities.Embedding, error) {
	rows, err := r.db.QueryContext(ctx, `
			SELECT v.id, e.model_hash, e.vector::text, e.dim
		FROM verbatim v
		JOIN embeddings e ON v.id = e.id
		WHERE COALESCE(v.lifecycle_state, 'active') = 'active'
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var embeddings []*entities.Embedding
	for rows.Next() {
		var id uuid.UUID
		var modelHash string
		var vectorText string
		var dim int
		if err := rows.Scan(&id, &modelHash, &vectorText, &dim); err != nil {
			return nil, fmt.Errorf("scan PostgreSQL embedding: %w", err)
		}
		vector, err := decodePostgresVector(vectorText)
		if err != nil {
			return nil, err
		}
		embeddings = append(embeddings, &entities.Embedding{
			ID:        id,
			ModelHash: modelHash,
			Vector:    vector,
			Dim:       dim,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate PostgreSQL embeddings: %w", err)
	}
	return embeddings, nil
}

func decodePostgresVector(vectorText string) ([]float32, error) {
	vectorText = strings.Trim(vectorText, "[]")
	if vectorText == "" {
		return nil, nil
	}
	components := strings.Split(vectorText, ",")
	vector := make([]float32, len(components))
	for i, component := range components {
		value, err := strconv.ParseFloat(strings.TrimSpace(component), 32)
		if err != nil {
			return nil, fmt.Errorf("decode PostgreSQL embedding vector component %d: %w", i, err)
		}
		vector[i] = float32(value)
	}
	return vector, nil
}

// SearchLexical implements EmbeddingSource
func (r *PostgreSQLRepository) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if strings.TrimSpace(query) == "" || limit <= 0 {
		return nil, nil
	}
	args := []interface{}{query}
	where := `WHERE to_tsvector('simple', v.content) @@ plainto_tsquery('simple', $1)
		AND (v.valid_from IS NULL OR v.valid_from <= EXTRACT(EPOCH FROM NOW()))
		AND (v.valid_until IS NULL OR v.valid_until >= EXTRACT(EPOCH FROM NOW()))`
	if wing != nil {
		args = append(args, *wing)
		where += fmt.Sprintf(" AND v.wing = $%d", len(args))
	}
	if room != nil {
		args = append(args, *room)
		where += fmt.Sprintf(" AND v.room = $%d", len(args))
	}
	args = append(args, limit)
	//nolint:gosec // G201: where is assembled from fixed SQL fragments and placeholders; values are bound separately.
	querySQL := fmt.Sprintf(`SELECT v.id FROM verbatim v %s
		ORDER BY ts_rank(to_tsvector('simple', v.content), plainto_tsquery('simple', $1)) DESC, v.created_at DESC
		LIMIT $%d`, where, len(args))
	rows, err := r.db.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	candidates, err := r.GetCandidatesWithEmbeddings(ctx, ids, wing, room)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*entities.Candidate, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.Verbatim.ID] = candidate
	}
	ordered := make([]*entities.Candidate, 0, len(ids))
	for _, id := range ids {
		if candidate := byID[id]; candidate != nil {
			ordered = append(ordered, candidate)
		}
	}
	return ordered, nil
}

// SaveAuditLog implements AuditRepository
func (r *PostgreSQLRepository) SaveAuditLog(ctx context.Context, log *entities.AuditLog) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO audit_log (action, actor, resource, status, metadata) VALUES ($1, $2, $3, $4, $5)`,
		log.Action, log.Actor, log.Resource, log.Status, log.Metadata,
	)
	return err
}

// ListAuditLogs implements AuditRepository
func (r *PostgreSQLRepository) ListAuditLogs(ctx context.Context, limit, offset int) ([]*entities.AuditLog, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, timestamp, action, actor, resource, status, metadata FROM audit_log ORDER BY timestamp DESC LIMIT $1 OFFSET $2`,
		limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []*entities.AuditLog
	for rows.Next() {
		l := &entities.AuditLog{}
		if err := rows.Scan(&l.ID, &l.Timestamp, &l.Action, &l.Actor, &l.Resource, &l.Status, &l.Metadata); err != nil {
			continue
		}
		logs = append(logs, l)
	}
	return logs, nil
}

// GetPolicyByTokenHash implements PolicyRepository
func (r *PostgreSQLRepository) GetPolicyByTokenHash(ctx context.Context, hash string) (*entities.AccessPolicy, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT token_hash, name, wings, created_at, last_used FROM access_policies WHERE token_hash = $1`,
		hash,
	)

	var p entities.AccessPolicy
	var wingsStr string
	var lastUsed sql.NullTime
	err := row.Scan(&p.TokenHash, &p.Name, &wingsStr, &p.CreatedAt, &lastUsed)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("policy not found")
		}
		return nil, err
	}

	if wingsStr != "" {
		p.Wings = strings.Split(wingsStr, ",")
	}
	if lastUsed.Valid {
		p.LastUsed = &lastUsed.Time
	}

	return &p, nil
}

// SavePolicy implements PolicyRepository
func (r *PostgreSQLRepository) SavePolicy(ctx context.Context, p *entities.AccessPolicy) error {
	wingsStr := strings.Join(p.Wings, ",")
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO access_policies (token_hash, name, wings, created_at, last_used)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT(token_hash) DO UPDATE SET name=excluded.name, wings=excluded.wings`,
		p.TokenHash, p.Name, wingsStr, p.CreatedAt, p.LastUsed,
	)
	return err
}

// DeletePolicy implements PolicyRepository
func (r *PostgreSQLRepository) DeletePolicy(ctx context.Context, hash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM access_policies WHERE token_hash = $1`, hash)
	return err
}

// ListPolicies implements PolicyRepository
func (r *PostgreSQLRepository) ListPolicies(ctx context.Context) ([]*entities.AccessPolicy, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT token_hash, name, wings, created_at, last_used FROM access_policies`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var policies []*entities.AccessPolicy
	for rows.Next() {
		p := &entities.AccessPolicy{}
		var wingsStr string
		var lastUsed sql.NullTime
		if err := rows.Scan(&p.TokenHash, &p.Name, &wingsStr, &p.CreatedAt, &lastUsed); err != nil {
			continue
		}
		if wingsStr != "" {
			p.Wings = strings.Split(wingsStr, ",")
		}
		if lastUsed.Valid {
			p.LastUsed = &lastUsed.Time
		}
		policies = append(policies, p)
	}
	return policies, nil
}

var _ ports.Repository = (*PostgreSQLRepository)(nil)
