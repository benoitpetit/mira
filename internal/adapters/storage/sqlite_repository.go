// SQLite repository implementation
package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	_ "github.com/benoitpetit/go-sqlcipher/v4"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/benoitpetit/mira/internal/util"
	"github.com/google/uuid"
)

// SQLiteRepository implements all repository interfaces using SQLite
type SQLiteRepository struct {
	db          *sql.DB
	opts        SQLiteOptions
	fts5Enabled bool
}

// SQLiteOptions holds configuration for SQLite repository
type SQLiteOptions struct {
	SessionNoteArchiveDays int
	DebugLogArchiveDays    int
	EncryptionKey          string
}

const (
	sqlWingFilter = " AND v.wing = ?"
	sqlRoomFilter = " AND v.room = ?"
)

// DefaultSQLiteOptions returns default options
func DefaultSQLiteOptions() SQLiteOptions {
	return SQLiteOptions{
		SessionNoteArchiveDays: 30,
		DebugLogArchiveDays:    7,
	}
}

// NewSQLiteRepository creates a new SQLite repository
func NewSQLiteRepository(dbPath string, opts SQLiteOptions) (*SQLiteRepository, error) {
	if opts.SessionNoteArchiveDays <= 0 {
		opts.SessionNoteArchiveDays = 30
	}
	if opts.DebugLogArchiveDays <= 0 {
		opts.DebugLogArchiveDays = 7
	}

	dsn := dbPath + "?_journal_mode=WAL&_synchronous=NORMAL&_cache_size=-64000&_mmap_size=268435456&_busy_timeout=5000"
	if opts.EncryptionKey != "" {
		// The driver applies _pragma_key before the connection options. This is
		// essential: opening a new file in WAL mode before setting the key would
		// create it in plaintext. QueryEscape preserves arbitrary passphrases.
		dsn = dbPath + "?_pragma_key=" + url.QueryEscape(opts.EncryptionKey) + "&_journal_mode=WAL&_synchronous=NORMAL&_cache_size=-64000&_mmap_size=268435456&_busy_timeout=5000"
	}

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(30 * time.Minute)

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	repo := &SQLiteRepository{db: db, opts: opts}
	if err := runMigrations(db); err != nil {
		return nil, fmt.Errorf("migration failed: %w", err)
	}

	// Attempt to enable FTS5; if unavailable, continue without it
	repo.fts5Enabled = repo.ensureFTS5(context.Background())

	return repo, nil
}

// Close closes the database connection
func (r *SQLiteRepository) Close() error {
	return r.db.Close()
}

// Begin starts a transaction
func (r *SQLiteRepository) Begin() (*sql.Tx, error) {
	return r.db.Begin()
}

// DB returns the underlying database connection
func (r *SQLiteRepository) DB() *sql.DB {
	return r.db
}

// StoreVerbatim implements VerbatimRepository
func (r *SQLiteRepository) StoreVerbatim(ctx context.Context, verbatim *entities.Verbatim) error {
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
func (r *SQLiteRepository) StoreVerbatimTx(ctx context.Context, tx *sql.Tx, v *entities.Verbatim) error {
	v.Metadata = lifecycleMetadata(v)
	metadataJSON, err := json.Marshal(v.Metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata: %w", err)
	}

	metricsJSON, _ := json.Marshal(v.Metrics)

	_, err = tx.ExecContext(ctx,
		`INSERT INTO verbatim (id, content, token_count, created_at, valid_from, valid_until, kind, wing, room, metadata, metrics, lifecycle_state, superseded_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID[:], v.Content, v.TokenCount, float64(v.CreatedAt.Unix()), unixTimeOrNil(v.ValidFrom), unixTimeOrNil(v.ValidUntil), v.Kind, v.Wing, v.Room, string(metadataJSON), string(metricsJSON), lifecycleState(v), lifecycleUUID(v.SupersededBy),
	)
	if err == nil {
		err = recordFirstProvenance(ctx, tx, v, false)
	}
	return err
}

// DeleteVerbatimByID implements VerbatimRepository
func (r *SQLiteRepository) DeleteVerbatimByID(ctx context.Context, id uuid.UUID) error {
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

// DeleteVerbatimByIDTx implements VerbatimRepository.
// It deletes a verbatim and all its associated rows (fingerprints, embeddings,
// causal nodes/edges) within the caller-supplied transaction, so that the delete
// can be made atomic with a subsequent re-insert of the same ID.
func (r *SQLiteRepository) DeleteVerbatimByIDTx(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	return r.deleteVerbatimByIDTx(ctx, tx, id, false)
}

func (r *SQLiteRepository) deleteVerbatimByIDTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, requireFound bool) error {
	idBytes := id[:]
	if err := syncBeliefSource(ctx, tx, id, nil, false); err != nil {
		return fmt.Errorf("failed to remove belief support: %w", err)
	}

	// Delete causal relations for fingerprints associated with this verbatim
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM causal_edges WHERE from_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = ?
		) OR to_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = ?
		)`, idBytes, idBytes); err != nil {
		return fmt.Errorf("failed to delete causal edges: %w", err)
	}

	// Delete causal nodes
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM causal_nodes WHERE id IN (
			SELECT id FROM fingerprints WHERE verbatim_id = ?
		)`, idBytes); err != nil {
		return fmt.Errorf("failed to delete causal nodes: %w", err)
	}

	// Delete embeddings
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE id = ?`, idBytes); err != nil {
		return fmt.Errorf("failed to delete embeddings: %w", err)
	}

	// Delete fingerprints
	if _, err := tx.ExecContext(ctx, `DELETE FROM fingerprints WHERE verbatim_id = ?`, idBytes); err != nil {
		return fmt.Errorf("failed to delete fingerprints: %w", err)
	}

	// SQLite foreign keys are not enabled on existing repository connections.
	// Remove dependent tags explicitly so deleted memories cannot retain boosts.
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_tags WHERE verbatim_id = ?`, idBytes); err != nil {
		return fmt.Errorf("failed to delete memory tags: %w", err)
	}

	if requireFound {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_provenance WHERE verbatim_id=$1`, idBytes); err != nil {
			return err
		}
	}
	// Delete verbatim
	result, err := tx.ExecContext(ctx, `DELETE FROM verbatim WHERE id = ?`, idBytes)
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
func (r *SQLiteRepository) GetVerbatimByID(ctx context.Context, id uuid.UUID) (*entities.Verbatim, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT id, content, token_count, created_at, valid_from, valid_until, kind, wing, room, metadata, metrics, summary, summary_tokens, lifecycle_state, superseded_by FROM verbatim WHERE id = ?`,
		id[:],
	)

	var v entities.Verbatim
	var idBytes []byte
	var metadataJSON []byte
	var metricsJSON []byte
	var room sql.NullString
	var summary sql.NullString
	var lifecycleState sql.NullString
	var supersededBy sql.NullString
	var createdAt float64
	var validFrom, validUntil sql.NullFloat64

	err := row.Scan(&idBytes, &v.Content, &v.TokenCount, &createdAt, &validFrom, &validUntil, &v.Kind, &v.Wing, &room, &metadataJSON, &metricsJSON, &summary, &v.SummaryTokenCount, &lifecycleState, &supersededBy)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceVerbatim}
		}
		return nil, err
	}

	v.ID, err = uuid.FromBytes(idBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid verbatim UUID: %w", err)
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

func lifecycleMetadata(v *entities.Verbatim) map[string]any {
	metadata := v.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	state := v.LifecycleState
	if state == "" {
		state = entities.LifecycleActive
	}
	metadata["lifecycle_state"] = state
	if v.SupersededBy != nil {
		metadata["superseded_by"] = v.SupersededBy.String()
	}
	return metadata
}

func lifecycleState(v *entities.Verbatim) string {
	if v == nil || v.LifecycleState == "" {
		return entities.LifecycleActive
	}
	return v.LifecycleState
}

func lifecycleUUID(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return id.String()
}

// UpdateVerbatimSummary implements VerbatimRepository
func (r *SQLiteRepository) UpdateVerbatimSummary(ctx context.Context, id uuid.UUID, summary string, summaryTokens int) error {
	result, err := r.db.ExecContext(ctx,
		`UPDATE verbatim SET summary = ?, summary_tokens = ? WHERE id = ?`,
		summary, summaryTokens, id[:],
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
func (r *SQLiteRepository) StoreFingerprint(ctx context.Context, fp *entities.Fingerprint) error {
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
func (r *SQLiteRepository) StoreFingerprintTx(ctx context.Context, tx *sql.Tx, fp *entities.Fingerprint) error {
	entitiesJSON, _ := json.Marshal(fp.Entities)
	subjectsJSON, _ := json.Marshal(fp.Subjects)
	dataJSON, _ := json.Marshal(fp.Data)

	var decision *string
	if fp.Decision != nil && *fp.Decision != "" {
		decision = fp.Decision
	}

	_, err := tx.ExecContext(ctx,
		`INSERT INTO fingerprints (id, verbatim_id, ftype, extracted_at, entities, subjects, decision, data, fact_count, token_estimate, model_hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		fp.ID[:], fp.VerbatimID[:], string(fp.Type), valueobjects.ExtractedAtSeconds(fp.ExtractedAt),
		string(entitiesJSON), string(subjectsJSON), decision, string(dataJSON),
		fp.FactCount, fp.TokenEstimate, fp.ModelHash,
	)
	return err
}

// GetFingerprintByID implements FingerprintRepository
func (r *SQLiteRepository) GetFingerprintByID(ctx context.Context, id uuid.UUID) (*entities.Fingerprint, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 WHERE f.id = ?`,
		id[:],
	)

	var fp entities.Fingerprint
	var idBytes, verbatimIDBytes []byte
	var ftype string
	var extractedAt float64
	var entitiesJSON, subjectsJSON, dataJSON []byte
	var decision sql.NullString

	err := row.Scan(&idBytes, &verbatimIDBytes, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceFingerprint}
		}
		return nil, err
	}

	fp.ID, err = uuid.FromBytes(idBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid fingerprint UUID: %w", err)
	}

	fp.VerbatimID, err = uuid.FromBytes(verbatimIDBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid verbatim UUID: %w", err)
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
func (r *SQLiteRepository) GetFingerprintByVerbatimID(ctx context.Context, verbatimID uuid.UUID) (*entities.Fingerprint, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 WHERE f.verbatim_id = ?
		 ORDER BY f.extracted_at DESC, f.id DESC
		 LIMIT 1`,
		verbatimID[:],
	)

	var fp entities.Fingerprint
	var idBytes, verbatimIDBytes []byte
	var ftype string
	var extractedAt float64
	var entitiesJSON, subjectsJSON, dataJSON []byte
	var decision sql.NullString

	err := row.Scan(&idBytes, &verbatimIDBytes, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, &NotFoundError{Resource: resourceFingerprint}
		}
		return nil, err
	}

	fp.ID, err = uuid.FromBytes(idBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid fingerprint UUID: %w", err)
	}

	fp.VerbatimID, err = uuid.FromBytes(verbatimIDBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid verbatim UUID: %w", err)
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
func (r *SQLiteRepository) GetRecentFingerprintsByWing(ctx context.Context, wing string, excludeID uuid.UUID, limit int) ([]*entities.Fingerprint, error) {
	tx, err := r.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds
	return r.GetRecentFingerprintsByWingTx(ctx, tx, wing, excludeID, limit)
}

// GetRecentFingerprintsByWingTx implements FingerprintRepository
func (r *SQLiteRepository) GetRecentFingerprintsByWingTx(ctx context.Context, tx *sql.Tx, wing string, excludeID uuid.UUID, limit int) ([]*entities.Fingerprint, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT f.id, f.verbatim_id, f.ftype, f.extracted_at, f.entities, f.subjects, f.decision, f.data, f.fact_count, f.token_estimate, f.model_hash
		 FROM fingerprints f
		 JOIN verbatim v ON f.verbatim_id = v.id
		 WHERE v.wing = ? AND f.id != ?
	   AND COALESCE(v.lifecycle_state, 'active') = 'active'
	   AND (v.valid_until IS NULL OR v.valid_until >= strftime('%s','now'))
		 ORDER BY f.extracted_at DESC
		 LIMIT ?`,
		wing, excludeID[:], limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var fingerprints []*entities.Fingerprint
	for rows.Next() {
		fp := &entities.Fingerprint{}
		var idBytes, verbatimIDBytes []byte
		var ftype string
		var extractedAt float64
		var entitiesJSON, subjectsJSON, dataJSON []byte
		var decision sql.NullString

		err := rows.Scan(&idBytes, &verbatimIDBytes, &ftype, &extractedAt, &entitiesJSON, &subjectsJSON, &decision, &dataJSON, &fp.FactCount, &fp.TokenEstimate, &fp.ModelHash)
		if err != nil {
			continue
		}

		fp.ID, _ = uuid.FromBytes(idBytes)
		fp.VerbatimID, _ = uuid.FromBytes(verbatimIDBytes)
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
func (r *SQLiteRepository) StoreEmbedding(ctx context.Context, emb *entities.Embedding) error {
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
func (r *SQLiteRepository) StoreEmbeddingTx(ctx context.Context, tx *sql.Tx, emb *entities.Embedding) error {
	vectorBytes := make([]byte, len(emb.Vector)*4)
	for i, v := range emb.Vector {
		bits := math.Float32bits(v)
		binary.LittleEndian.PutUint32(vectorBytes[i*4:], bits)
	}

	_, err := tx.ExecContext(ctx,
		`INSERT INTO embeddings (id, model_hash, dim, vector, normalized, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		emb.ID[:], emb.ModelHash, emb.Dim, vectorBytes, emb.Normalized, float64(emb.CreatedAt.Unix()),
	)
	return err
}

// GetEmbeddingByID implements EmbeddingRepository
func (r *SQLiteRepository) GetEmbeddingByID(ctx context.Context, id uuid.UUID) (*entities.Embedding, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT id, model_hash, dim, vector, normalized, created_at FROM embeddings WHERE id = ?`,
		id[:],
	)

	var emb entities.Embedding
	var idBytes, vectorBytes []byte
	var createdAt float64

	err := row.Scan(&idBytes, &emb.ModelHash, &emb.Dim, &vectorBytes, &emb.Normalized, &createdAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("embedding not found")
		}
		return nil, err
	}

	if len(idBytes) != 16 {
		return nil, fmt.Errorf("invalid embedding ID length: got %d, want 16", len(idBytes))
	}
	emb.ID, err = uuid.FromBytes(idBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid embedding ID: %w", err)
	}
	emb.CreatedAt = time.Unix(int64(createdAt), 0)

	emb.Vector, err = decodeSQLiteEmbeddingVector(vectorBytes, emb.Dim)
	if err != nil {
		return nil, fmt.Errorf("invalid embedding %s: %w", emb.ID, err)
	}

	return &emb, nil
}

func decodeSQLiteEmbeddingVector(vectorBytes []byte, dimension int) ([]float32, error) {
	if dimension <= 0 {
		return nil, fmt.Errorf("invalid dimension %d", dimension)
	}
	if len(vectorBytes) != dimension*4 {
		return nil, fmt.Errorf("vector byte length mismatch: got %d, want %d for dimension %d", len(vectorBytes), dimension*4, dimension)
	}
	vector := make([]float32, dimension)
	for i := range vector {
		vector[i] = math.Float32frombits(binary.LittleEndian.Uint32(vectorBytes[i*4 : i*4+4]))
	}
	return vector, nil
}

// AddNode implements CausalGraphRepository
func (r *SQLiteRepository) AddNode(ctx context.Context, node *entities.CausalNode) error {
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
func (r *SQLiteRepository) AddNodeTx(ctx context.Context, tx *sql.Tx, node *entities.CausalNode) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO causal_nodes (id, node_type, summary, timestamp, wing, room)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		node.ID[:], node.Type, node.Summary, float64(node.Timestamp.Unix()), node.Wing, node.Room,
	)
	return err
}

// AddEdge implements CausalGraphRepository
func (r *SQLiteRepository) AddEdge(ctx context.Context, edge *entities.CausalEdge) error {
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
func (r *SQLiteRepository) AddEdgeTx(ctx context.Context, tx *sql.Tx, edge *entities.CausalEdge) error {
	_, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO causal_edges (from_id, to_id, relation, weight, detected_at, confidence, status, evidence, detector)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		edge.FromID[:], edge.ToID[:], string(edge.Relation), edge.Weight, float64(edge.DetectedAt.Unix()), edge.Confidence, edge.Status, edge.Evidence, edge.Detector,
	)
	return err
}

// HasEdge implements CausalGraphRepository
func (r *SQLiteRepository) HasEdge(ctx context.Context, fromID, toID uuid.UUID) bool {
	var count int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM causal_edges WHERE COALESCE(status, 'confirmed') = 'confirmed' AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))`,
		fromID[:], toID[:], toID[:], fromID[:],
	).Scan(&count)
	return err == nil && count > 0
}

func (r *SQLiteRepository) RelationBetween(ctx context.Context, fromID, toID uuid.UUID) (valueobjects.RelationType, bool) {
	var relation string
	err := r.db.QueryRowContext(ctx, `SELECT relation FROM causal_edges WHERE COALESCE(status, 'confirmed') = 'confirmed' AND ((from_id=? AND to_id=?) OR (from_id=? AND to_id=?)) ORDER BY confidence DESC LIMIT 1`, fromID[:], toID[:], toID[:], fromID[:]).Scan(&relation)
	if err != nil {
		return "", false
	}
	return valueobjects.RelationType(relation), true
}

// GetRelationsBetween returns confirmed directed edges where both endpoints
// are in candidateIDs. The ID set is stably deduplicated and chunked on both
// sides so cross-chunk relations are not lost and SQLite bind limits are kept.
func (r *SQLiteRepository) GetRelationsBetween(ctx context.Context, candidateIDs []uuid.UUID) ([]*entities.CausalEdge, error) {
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
			//nolint:gosec // G202: placeholder lists are generated; IDs remain bound parameters.
			query := `SELECT from_id, to_id, relation, weight, detected_at, confidence, status, evidence, detector
				FROM causal_edges
				WHERE COALESCE(status, 'confirmed') = 'confirmed'
				AND from_id IN (` + sqlitePlaceholders(len(fromIDs)) + `)
				AND to_id IN (` + sqlitePlaceholders(len(toIDs)) + `)
				ORDER BY from_id, to_id, confidence DESC, relation ASC`
			args := make([]interface{}, 0, len(fromIDs)+len(toIDs))
			for _, id := range fromIDs {
				args = append(args, id[:])
			}
			for _, id := range toIDs {
				args = append(args, id[:])
			}
			rows, err := r.db.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, fmt.Errorf("query causal relations: %w", err)
			}
			for rows.Next() {
				var fromBytes, toBytes []byte
				var relation, status, evidence, detector string
				var weight, detectedAt, confidence float64
				if err := rows.Scan(&fromBytes, &toBytes, &relation, &weight, &detectedAt, &confidence, &status, &evidence, &detector); err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("scan causal relation: %w", err)
				}
				fromID, err := uuid.FromBytes(fromBytes)
				if err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("decode causal relation from ID: %w", err)
				}
				toID, err := uuid.FromBytes(toBytes)
				if err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("decode causal relation to ID: %w", err)
				}
				edges = append(edges, &entities.CausalEdge{
					FromID: fromID, ToID: toID, Relation: valueobjects.RelationType(relation),
					Weight: weight, DetectedAt: time.Unix(int64(detectedAt), 0), Confidence: confidence,
					Status: status, Evidence: evidence, Detector: detector,
				})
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

func sqlitePlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

// GetChain implements CausalGraphRepository
// Traverses confirmed causal ancestors in bounded breadth-first queries.
func (r *SQLiteRepository) GetChain(ctx context.Context, id uuid.UUID, maxDepth, maxNodes int) ([]*entities.CausalNode, bool, error) {
	nodes, truncated, err := traverseCausalNodes(ctx, id, maxDepth, maxNodes, true, func(ctx context.Context, frontier, visited []uuid.UUID, limit int) ([]*entities.CausalNode, error) {
		return r.getCausalNeighbors(ctx, frontier, visited, limit, true)
	})
	if err != nil {
		return nil, false, fmt.Errorf("get causal chain: %w", err)
	}
	return nodes, truncated, nil
}

// GetConsequences implements CausalGraphRepository
// Traverses confirmed causal descendants in bounded breadth-first queries.
func (r *SQLiteRepository) GetConsequences(ctx context.Context, id uuid.UUID, maxDepth, maxNodes int) ([]*entities.CausalNode, bool, error) {
	nodes, truncated, err := traverseCausalNodes(ctx, id, maxDepth, maxNodes, false, func(ctx context.Context, frontier, visited []uuid.UUID, limit int) ([]*entities.CausalNode, error) {
		return r.getCausalNeighbors(ctx, frontier, visited, limit, false)
	})
	if err != nil {
		return nil, false, fmt.Errorf("get causal consequences: %w", err)
	}
	return nodes, truncated, nil
}

func (r *SQLiteRepository) getCausalNeighbors(ctx context.Context, frontier, visited []uuid.UUID, limit int, ancestors bool) ([]*entities.CausalNode, error) {
	if len(frontier) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(frontier)+len(visited)+1)
	frontierValues := make([]string, len(frontier))
	for i, id := range frontier {
		frontierValues[i] = "(?)"
		args = append(args, id[:])
	}
	visitedValues := make([]string, len(visited))
	for i, id := range visited {
		visitedValues[i] = "(?)"
		args = append(args, id[:])
	}
	args = append(args, limit)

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
		LIMIT ?`, strings.Join(frontierValues, ","), strings.Join(visitedValues, ","), neighborJoin, frontierColumn)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query causal neighbors: %w", err)
	}
	defer rows.Close()
	return r.scanCausalNodes(rows)
}

// scanCausalNodes reads causal_node rows from a sql.Rows result set.
// Extracted to avoid duplication between GetChain and GetConsequences CTE queries.
func (r *SQLiteRepository) scanCausalNodes(rows *sql.Rows) ([]*entities.CausalNode, error) {
	var nodes []*entities.CausalNode
	for rows.Next() {
		node := &entities.CausalNode{}
		var idBytes []byte
		var timestamp float64
		var room sql.NullString

		if err := rows.Scan(&idBytes, &node.Type, &node.Summary, &timestamp, &node.Wing, &room); err != nil {
			return nil, err
		}
		var err error
		node.ID, err = uuid.FromBytes(idBytes)
		if err != nil {
			return nil, fmt.Errorf("decode causal node ID: %w", err)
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
func (r *SQLiteRepository) GetParents(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	query := `
		SELECT n.id, n.node_type, n.summary, n.timestamp, n.wing, n.room
		FROM causal_nodes n
		JOIN causal_edges e ON n.id = e.from_id
		WHERE e.to_id = ?`
	args := []interface{}{nodeID[:]}

	if len(relations) > 0 {
		placeholders := make([]string, len(relations))
		for i, rel := range relations {
			placeholders[i] = "?"
			args = append(args, string(rel))
		}
		//nolint:gosec // G202: placeholders are generated from argument positions; relation values remain bound parameters.
		query += " AND e.relation IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " AND COALESCE(e.status, 'confirmed') = 'confirmed'"

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []*entities.CausalNode
	for rows.Next() {
		node := &entities.CausalNode{}
		var idBytes []byte
		var timestamp float64
		var room sql.NullString

		err := rows.Scan(&idBytes, &node.Type, &node.Summary, &timestamp, &node.Wing, &room)
		if err != nil {
			continue
		}
		node.ID, _ = uuid.FromBytes(idBytes)
		node.Timestamp = time.Unix(int64(timestamp), 0)
		if room.Valid {
			node.Room = &room.String
		}
		nodes = append(nodes, node)
	}

	return nodes, nil
}

// GetChildren implements CausalGraphRepository
func (r *SQLiteRepository) GetChildren(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	query := `
		SELECT n.id, n.node_type, n.summary, n.timestamp, n.wing, n.room
		FROM causal_nodes n
		JOIN causal_edges e ON n.id = e.to_id
		WHERE e.from_id = ? AND COALESCE(e.status, 'confirmed') = 'confirmed'`
	args := []interface{}{nodeID[:]}
	if len(relations) > 0 {
		placeholders := make([]string, len(relations))
		for i, rel := range relations {
			placeholders[i] = "?"
			args = append(args, string(rel))
		}
		//nolint:gosec // G202: placeholders are generated from the number of arguments; values remain bound parameters.
		query += " AND e.relation IN (" + strings.Join(placeholders, ",") + ")"
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []*entities.CausalNode
	for rows.Next() {
		node := &entities.CausalNode{}
		var idBytes []byte
		var timestamp float64
		var room sql.NullString

		err := rows.Scan(&idBytes, &node.Type, &node.Summary, &timestamp, &node.Wing, &room)
		if err != nil {
			continue
		}
		node.ID, _ = uuid.FromBytes(idBytes)
		node.Timestamp = time.Unix(int64(timestamp), 0)
		if room.Valid {
			node.Room = &room.String
		}
		nodes = append(nodes, node)
	}

	return nodes, nil
}

// RegisterModel implements ModelRepository
func (r *SQLiteRepository) RegisterModel(ctx context.Context, model *entities.EmbeddingModel) error {
	metadataJSON, _ := json.Marshal(model.Metadata)
	_, err := r.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO embedding_models (model_hash, model_name, dimension, created_at, metadata)
		 VALUES (?, ?, ?, ?, ?)`,
		model.ModelHash, model.ModelName, model.Dimension, float64(model.CreatedAt.Unix()), string(metadataJSON),
	)
	return err
}

// GetAllModels implements ModelRepository
func (r *SQLiteRepository) GetAllModels(ctx context.Context) ([]string, error) {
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
func (r *SQLiteRepository) GetStats(ctx context.Context) (*valueobjects.Stats, error) {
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
func (r *SQLiteRepository) GetTimeline(ctx context.Context, wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) ([]*valueobjects.TimelineItem, error) {
	query := `
		SELECT v.id, f.id, f.ftype, f.extracted_at, f.data, v.wing, COALESCE(v.lifecycle_state, 'active')
		FROM fingerprints f
		JOIN verbatim v ON f.verbatim_id = v.id
		WHERE 1=1`
	args := []interface{}{}

	// When wing is non-empty, filter by it. An empty string means "all wings".
	if wing != "" {
		query += sqlWingFilter
		args = append(args, wing)
	}

	if room != nil {
		query += sqlRoomFilter
		args = append(args, *room)
	}
	if memType != nil {
		query += " AND f.ftype = ?"
		args = append(args, string(*memType))
	}
	if since != nil {
		query += " AND f.extracted_at >= ?"
		timestamp, err := valueobjects.ParseTimelineBound(*since, false)
		if err != nil {
			return nil, fmt.Errorf("invalid since value %q: %w", *since, err)
		}
		args = append(args, valueobjects.TimelineBoundStoredValue(timestamp, false))
	}
	if until != nil {
		query += " AND f.extracted_at <= ?"
		timestamp, err := valueobjects.ParseTimelineBound(*until, true)
		if err != nil {
			return nil, fmt.Errorf("invalid until value %q: %w", *until, err)
		}
		args = append(args, valueobjects.TimelineBoundStoredValue(timestamp, true))
	}
	if cursor != nil && *cursor != "" {
		timestamp, cursorID, legacy, err := valueobjects.ParseTimelineCursor(*cursor)
		if err != nil {
			return nil, fmt.Errorf("invalid timeline cursor: %w", err)
		}
		if legacy {
			query += " AND f.extracted_at < ?"
			args = append(args, valueobjects.ExtractedAtSeconds(timestamp))
		} else {
			id, _ := uuid.Parse(cursorID) // ParseTimelineCursor validates the UUID.
			query += " AND (f.extracted_at < ? OR (f.extracted_at = ? AND f.id < ?))"
			args = append(args, valueobjects.ExtractedAtSeconds(timestamp), valueobjects.ExtractedAtSeconds(timestamp), id[:])
		}
	}

	if limit <= 0 {
		limit = 100
	}
	// No upper cap here: callers (REST handler, MCP controller) enforce their own limits.
	// The export command legitimately needs to retrieve all records.
	//nolint:gosec // G202: limit is an integer, not user-controlled SQL; keep export unbounded by an arbitrary cap.
	query += fmt.Sprintf(" ORDER BY f.extracted_at DESC, f.id DESC LIMIT %d", limit)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*valueobjects.TimelineItem
	for rows.Next() {
		var id, cursorID []byte
		var memTypeStr string
		var extractedAt float64
		var dataJSON []byte
		var wingStr string
		var lifecycleState string

		if err := rows.Scan(&id, &cursorID, &memTypeStr, &extractedAt, &dataJSON, &wingStr, &lifecycleState); err != nil {
			continue
		}

		uid, err := uuid.FromBytes(id)
		if err != nil {
			continue
		}
		fingerprintID, err := uuid.FromBytes(cursorID)
		if err != nil {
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
			CursorID:        fingerprintID.String(),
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

// ArchiveOldMemories implements StatsRepository
func (r *SQLiteRepository) ArchiveOldMemories(ctx context.Context) (*valueobjects.ArchiveResult, error) {
	result := &valueobjects.ArchiveResult{}
	now := float64(time.Now().Unix())

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin archive transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	// Archive session notes
	sessionThreshold := now - float64(r.opts.SessionNoteArchiveDays*24*60*60)
	sessionIDs, sessionTokens, err := r.collectArchiveTargets(ctx, tx, "session_note", sessionThreshold)
	if err != nil {
		return nil, err
	}
	result.SessionNotes = len(sessionIDs)
	result.TokensArchived += sessionTokens

	// Archive debug logs
	debugThreshold := now - float64(r.opts.DebugLogArchiveDays*24*60*60)
	debugIDs, debugTokens, err := r.collectArchiveTargets(ctx, tx, "debug_log", debugThreshold)
	if err != nil {
		return nil, err
	}
	result.DebugLogs = len(debugIDs)
	result.TokensArchived += debugTokens

	// Keep all T0/T1/T2 rows and transition only the authoritative lifecycle.
	allIDs := append(append([]uuid.UUID(nil), sessionIDs...), debugIDs...)
	for _, id := range allIDs {
		if err := updateLifecycle(ctx, tx, id, entities.LifecycleArchived, nil, false); err != nil {
			return nil, fmt.Errorf("failed to archive memory %s: %w", id, err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM overlap_cache WHERE ttl < ?`, now); err != nil {
		return nil, fmt.Errorf("failed to purge overlap cache: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit archive transaction: %w", err)
	}
	result.TokensFreed = result.TokensArchived

	return result, nil
}

// PreviewArchiveOldMemories implements ArchivePreviewRepository without writing lifecycle state.
func (r *SQLiteRepository) PreviewArchiveOldMemories(ctx context.Context) (*valueobjects.ArchiveResult, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin read-only archive preview: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only transaction
	now := float64(time.Now().Unix())
	sessionIDs, sessionTokens, err := r.collectArchiveTargets(ctx, tx, "session_note", now-float64(r.opts.SessionNoteArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	debugIDs, debugTokens, err := r.collectArchiveTargets(ctx, tx, "debug_log", now-float64(r.opts.DebugLogArchiveDays*24*60*60))
	if err != nil {
		return nil, err
	}
	tokens := sessionTokens + debugTokens
	return &valueobjects.ArchiveResult{SessionNotes: len(sessionIDs), DebugLogs: len(debugIDs), TokensArchived: tokens, TokensFreed: tokens}, nil
}

// ClearAll removes all memories and related data from the store.
func (r *SQLiteRepository) ClearAll(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin clear transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	if _, err := tx.ExecContext(ctx, `DELETE FROM causal_edges`); err != nil {
		return fmt.Errorf("failed to clear causal edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM causal_nodes`); err != nil {
		return fmt.Errorf("failed to clear causal nodes: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM belief_sources`); err != nil {
		return fmt.Errorf("failed to clear belief supports: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM belief_feedback`); err != nil {
		return fmt.Errorf("failed to clear belief feedback: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM beliefs`); err != nil {
		return fmt.Errorf("failed to clear beliefs: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings`); err != nil {
		return fmt.Errorf("failed to clear embeddings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fingerprints`); err != nil {
		return fmt.Errorf("failed to clear fingerprints: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_tags`); err != nil {
		return fmt.Errorf("failed to clear memory tags: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_provenance`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM verbatim`); err != nil {
		return fmt.Errorf("failed to clear verbatim: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM overlap_cache`); err != nil {
		return fmt.Errorf("failed to clear overlap cache: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit clear transaction: %w", err)
	}
	return nil
}

// ClearByIDs removes all memories and related data for a list of verbatim IDs.
func (r *SQLiteRepository) ClearByIDs(ctx context.Context, ids []uuid.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	ids = uniqueUUIDsStable(ids)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin clear transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	// The causal-edge statement repeats the ID list, so 400 IDs keep its total
	// bind count below SQLite's conservative 999-variable limit.
	for start := 0; start < len(ids); start += clearByIDsBatchSize {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("clear canceled: %w", err)
		}
		end := min(start+clearByIDsBatchSize, len(ids))
		batch := ids[start:end]
		for _, id := range batch {
			if err := syncBeliefSource(ctx, tx, id, nil, false); err != nil {
				return 0, fmt.Errorf("failed to remove belief support for %s: %w", id, err)
			}
		}
		placeholders := make([]string, len(batch))
		args := make([]interface{}, 0, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args = append(args, id[:])
		}
		idList := strings.Join(placeholders, ", ")
		causalArgs := make([]interface{}, 0, len(args)*2)
		causalArgs = append(causalArgs, args...)
		causalArgs = append(causalArgs, args...)

		// idList contains only generated '?' placeholders; IDs remain bound parameters.
		//nolint:gosec // query structure is generated from placeholders, values are bound
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM causal_edges WHERE from_id IN (
				SELECT id FROM fingerprints WHERE verbatim_id IN (`+idList+`)
			) OR to_id IN (
				SELECT id FROM fingerprints WHERE verbatim_id IN (`+idList+`)
			)`, causalArgs...); err != nil {
			return 0, fmt.Errorf("failed to clear causal edges: %w", err)
		}
		//nolint:gosec // query structure is generated from placeholders, values are bound
		if _, err := tx.ExecContext(ctx, `DELETE FROM causal_nodes WHERE id IN (
			SELECT id FROM fingerprints WHERE verbatim_id IN (`+idList+`)
		)`, args...); err != nil {
			return 0, fmt.Errorf("failed to clear causal nodes: %w", err)
		}
		//nolint:gosec // query structure is generated from placeholders, values are bound
		if _, err := tx.ExecContext(ctx, `DELETE FROM embeddings WHERE id IN (`+idList+`)`, args...); err != nil {
			return 0, fmt.Errorf("failed to clear embeddings: %w", err)
		}
		//nolint:gosec // idList contains only generated '?' placeholders; IDs are bound.
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_tags WHERE verbatim_id IN (`+idList+`)`, args...); err != nil {
			return 0, fmt.Errorf("failed to clear memory tags: %w", err)
		}
		//nolint:gosec // query structure is generated from placeholders, values are bound
		if _, err := tx.ExecContext(ctx, `DELETE FROM fingerprints WHERE verbatim_id IN (`+idList+`)`, args...); err != nil {
			return 0, fmt.Errorf("failed to clear fingerprints: %w", err)
		}
		//nolint:gosec // G202: idList contains generated placeholders; UUID values are bound separately.
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_provenance WHERE verbatim_id IN (`+idList+`)`, args...); err != nil {
			return 0, err
		}
		//nolint:gosec // query structure is generated from placeholders, values are bound
		if _, err := tx.ExecContext(ctx, `DELETE FROM verbatim WHERE id IN (`+idList+`)`, args...); err != nil {
			return 0, fmt.Errorf("failed to clear verbatim: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit clear transaction: %w", err)
	}

	return len(ids), nil
}

func uniqueUUIDsStable(ids []uuid.UUID) []uuid.UUID {
	// This stable O(n) materialization removes duplicate work while preserving
	// caller order; SQL statements remain bounded by clearByIDsBatchSize.
	seen := make(map[uuid.UUID]struct{}, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}

// Keep the repeated SQLite causal-edge bind list below the conservative
// 999-variable limit (2 * 400 parameters).
const clearByIDsBatchSize = 400

// ClearByRoom removes all memories and related data for a specific wing/room.
func (r *SQLiteRepository) ClearByRoom(ctx context.Context, wing string, room *string) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin clear transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	var roomCondition string
	args := []interface{}{wing}
	if room != nil {
		roomCondition = "AND room = ?"
		args = append(args, *room)
	} else {
		roomCondition = "AND room IS NULL"
	}

	var count int
	err = tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM verbatim WHERE wing = ? "+roomCondition,
		args...,
	).Scan(&count)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("failed to commit clear transaction: %w", err)
		}
		return 0, nil
	}
	//nolint:gosec // G202: roomCondition is selected from fixed SQL fragments; all user values are bound.
	sourceRows, err := tx.QueryContext(ctx, "SELECT id FROM verbatim WHERE wing = ? "+roomCondition, args...)
	if err != nil {
		return 0, fmt.Errorf("failed to select belief support sources for clear: %w", err)
	}
	var sourceIDs []uuid.UUID
	for sourceRows.Next() {
		var raw []byte
		if err := sourceRows.Scan(&raw); err != nil {
			_ = sourceRows.Close()
			return 0, err
		}
		id, err := uuid.FromBytes(raw)
		if err != nil {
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
		if err := syncBeliefSource(ctx, tx, id, nil, false); err != nil {
			return 0, fmt.Errorf("failed to remove belief support for %s: %w", id, err)
		}
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM causal_edges WHERE from_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id IN (
				SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
			)
		) OR to_id IN (
			SELECT id FROM fingerprints WHERE verbatim_id IN (
				SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
			)
		)`,
		append(append([]interface{}{}, args...), args...)...,
	); err != nil {
		return 0, fmt.Errorf("failed to clear causal edges by room: %w", err)
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM causal_nodes WHERE id IN (
			SELECT id FROM fingerprints WHERE verbatim_id IN (
				SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
			)
		)`,
		args...,
	); err != nil {
		return 0, fmt.Errorf("failed to clear causal nodes by room: %w", err)
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM embeddings WHERE id IN (
			SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
		)`,
		args...,
	); err != nil {
		return 0, fmt.Errorf("failed to clear embeddings by room: %w", err)
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM fingerprints WHERE verbatim_id IN (
			SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
		)`,
		args...,
	); err != nil {
		return 0, fmt.Errorf("failed to clear fingerprints by room: %w", err)
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM memory_tags WHERE verbatim_id IN (
			SELECT id FROM verbatim WHERE wing = ? `+roomCondition+`
		)`,
		args...,
	); err != nil {
		return 0, fmt.Errorf("failed to clear memory tags by room: %w", err)
	}

	//nolint:gosec // roomCondition is a fixed SQL fragment; all values are bound
	if _, err := tx.ExecContext(ctx, "DELETE FROM memory_provenance WHERE verbatim_id IN (SELECT id FROM verbatim WHERE wing = ? "+roomCondition+")", args...); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx,
		//nolint:gosec // G202: roomCondition is selected from fixed SQL fragments; all user values are bound.
		`DELETE FROM verbatim WHERE wing = ? `+roomCondition,
		args...,
	)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit clear transaction: %w", err)
	}

	return count, nil
}

func (r *SQLiteRepository) ensureFTS5(ctx context.Context) bool {
	// Test if FTS5 module is available
	_, err := r.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS _mira_fts5_test USING fts5(content)`)
	if err != nil {
		return false
	}
	_, _ = r.db.ExecContext(ctx, `DROP TABLE IF EXISTS _mira_fts5_test`)

	// Create FTS5 virtual table and triggers
	_, err = r.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS verbatim_fts USING fts5(content, content='verbatim', content_rowid='rowid')`)
	if err != nil {
		return false
	}

	_, _ = r.db.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS verbatim_fts_insert AFTER INSERT ON verbatim BEGIN
		INSERT INTO verbatim_fts(rowid, content) VALUES (new.rowid, new.content);
	END`)

	_, _ = r.db.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS verbatim_fts_delete AFTER DELETE ON verbatim BEGIN
		INSERT INTO verbatim_fts(verbatim_fts, rowid, content) VALUES ('delete', old.rowid, old.content);
	END`)

	// Backfill existing data
	var count int
	_ = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM verbatim_fts`).Scan(&count)
	if count == 0 {
		_, _ = r.db.ExecContext(ctx, `INSERT INTO verbatim_fts(rowid, content) SELECT rowid, content FROM verbatim`)
	}

	return true
}

func (r *SQLiteRepository) collectArchiveTargets(ctx context.Context, tx *sql.Tx, ftype string, threshold float64) (ids []uuid.UUID, totalTokens int, err error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT v.id, v.token_count FROM verbatim v
		 JOIN fingerprints f ON v.id = f.verbatim_id
		 WHERE v.created_at < ? AND f.ftype = ? AND COALESCE(v.lifecycle_state, 'active') = 'active'`,
		threshold, ftype,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to select %s memories for archive: %w", ftype, err)
	}
	defer rows.Close()

	for rows.Next() {
		var idBytes []byte
		var tokenCount int
		if err := rows.Scan(&idBytes, &tokenCount); err != nil {
			return nil, 0, fmt.Errorf("failed to scan %s archive target: %w", ftype, err)
		}
		id, err := uuid.FromBytes(idBytes)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to decode %s archive target ID: %w", ftype, err)
		}
		ids = append(ids, id)
		totalTokens += tokenCount
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to iterate %s archive targets: %w", ftype, err)
	}
	return ids, totalTokens, nil
}

// SearchLexical implements EmbeddingSource
// Performs a full-text search using FTS5 and returns complete candidates
func (r *SQLiteRepository) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if !r.fts5Enabled {
		return nil, fmt.Errorf("FTS5 not available")
	}
	ftsQuery := util.NormalizeFTS5Query(query)
	if ftsQuery == "" {
		return nil, nil
	}

	sqlQuery := `
		SELECT v.id, v.content, v.wing, v.room, v.token_count, v.created_at, v.valid_from, v.valid_until, v.kind, v.metadata,
			   v.summary, v.summary_tokens,
			   f.id, f.ftype, f.fact_count, f.token_estimate, f.model_hash, f.data,
			   e.vector, e.dim
		FROM verbatim_fts fts
		JOIN verbatim v ON v.rowid = fts.rowid
		JOIN fingerprints f ON v.id = f.verbatim_id
		JOIN embeddings e ON v.id = e.id
		WHERE fts.content MATCH ? AND COALESCE(v.lifecycle_state, 'active') = 'active'`
	args := []interface{}{ftsQuery}

	if wing != nil {
		sqlQuery += sqlWingFilter
		args = append(args, *wing)
	}
	if room != nil {
		sqlQuery += sqlRoomFilter
		args = append(args, *room)
	}

	sqlQuery += " ORDER BY fts.rank LIMIT ?"
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []*entities.Candidate
	for rows.Next() {
		var vID, fID []byte
		var vContent, vWing, vKind, fType, fModelHash string
		var vMetadata []byte
		var vRoom sql.NullString
		var vSummary sql.NullString
		var vTokenCount, vSummaryTokens, fFactCount, fTokenEstimate, eDim int
		var vCreatedAt float64
		var vValidFrom, vValidUntil sql.NullFloat64
		var fData []byte
		var eVector []byte

		err := rows.Scan(
			&vID, &vContent, &vWing, &vRoom, &vTokenCount, &vCreatedAt, &vValidFrom, &vValidUntil, &vKind, &vMetadata,
			&vSummary, &vSummaryTokens,
			&fID, &fType, &fFactCount, &fTokenEstimate, &fModelHash, &fData,
			&eVector, &eDim,
		)
		if err != nil {
			continue
		}

		id, err := uuid.FromBytes(vID)
		if err != nil {
			continue
		}

		vec := make([]float32, eDim)
		vecLen := len(eVector) / 4
		if vecLen > eDim {
			vecLen = eDim
		}
		for i := 0; i < vecLen; i++ {
			u := binary.LittleEndian.Uint32(eVector[i*4 : i*4+4])
			vec[i] = math.Float32frombits(u)
		}

		verbatim := &entities.Verbatim{
			ID:                id,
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
		hydrateLifecycle(verbatim)
		if vRoom.Valid {
			verbatim.Room = &vRoom.String
		}
		if vSummary.Valid && vSummary.String != "" {
			verbatim.Summary = &vSummary.String
		}

		fpID, _ := uuid.FromBytes(fID)
		fp := &entities.Fingerprint{
			ID:            fpID,
			VerbatimID:    id,
			Type:          valueobjects.MemoryType(fType),
			FactCount:     fFactCount,
			TokenEstimate: fTokenEstimate,
			ModelHash:     fModelHash,
		}
		_ = json.Unmarshal(fData, &fp.Data)

		candidates = append(candidates, entities.NewCandidate(fp, verbatim, vec))
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating fts5 rows: %w", err)
	}

	return candidates, nil
}

// SearchExact returns candidates whose verbatim content exactly matches the query.
func (r *SQLiteRepository) SearchExact(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if !r.fts5Enabled {
		return nil, fmt.Errorf("FTS5 not available")
	}

	sqlQuery := `
		SELECT v.id, v.content, v.wing, v.room, v.token_count, v.created_at, v.kind,
			   f.id, f.ftype, f.fact_count, f.token_estimate, f.model_hash, f.data,
			   e.vector, e.dim
		FROM verbatim v
		JOIN fingerprints f ON v.id = f.verbatim_id
		JOIN embeddings e ON v.id = e.id
		WHERE v.content = ? AND COALESCE(v.lifecycle_state, 'active') = 'active'`
	args := []interface{}{query}

	if wing != nil {
		sqlQuery += sqlWingFilter
		args = append(args, *wing)
	}
	if room != nil {
		sqlQuery += sqlRoomFilter
		args = append(args, *room)
	}

	sqlQuery += " LIMIT ?"
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []*entities.Candidate
	for rows.Next() {
		var vID, fID []byte
		var vContent, vWing, vKind, fType, fModelHash string
		var vRoom sql.NullString
		var vTokenCount, fFactCount, fTokenEstimate, eDim int
		var vCreatedAt float64
		var fData []byte
		var eVector []byte

		err := rows.Scan(
			&vID, &vContent, &vWing, &vRoom, &vTokenCount, &vCreatedAt, &vKind,
			&fID, &fType, &fFactCount, &fTokenEstimate, &fModelHash, &fData,
			&eVector, &eDim,
		)
		if err != nil {
			continue
		}

		id, err := uuid.FromBytes(vID)
		if err != nil {
			continue
		}

		vec := make([]float32, eDim)
		vecLen := len(eVector) / 4
		if vecLen > eDim {
			vecLen = eDim
		}
		for i := 0; i < vecLen; i++ {
			u := binary.LittleEndian.Uint32(eVector[i*4 : i*4+4])
			vec[i] = math.Float32frombits(u)
		}

		verbatim := &entities.Verbatim{
			ID:         id,
			Content:    vContent,
			Wing:       vWing,
			TokenCount: vTokenCount,
			CreatedAt:  time.Unix(int64(vCreatedAt), 0),
			Kind:       valueobjects.MemoryKind(vKind),
		}
		if vRoom.Valid {
			verbatim.Room = &vRoom.String
		}

		fpID, _ := uuid.FromBytes(fID)
		fp := &entities.Fingerprint{
			ID:            fpID,
			VerbatimID:    id,
			Type:          valueobjects.MemoryType(fType),
			FactCount:     fFactCount,
			TokenEstimate: fTokenEstimate,
			ModelHash:     fModelHash,
		}
		_ = json.Unmarshal(fData, &fp.Data)

		candidates = append(candidates, entities.NewCandidate(fp, verbatim, vec))
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating exact rows: %w", err)
	}

	return candidates, nil
}

// StoreTags implements TagRepository
func (r *SQLiteRepository) StoreTags(ctx context.Context, verbatimID uuid.UUID, tags []string, tagType string) error {
	if len(tags) == 0 {
		return nil
	}
	tx, err := r.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op if commit succeeds

	for _, tag := range tags {
		if tag == "" {
			continue
		}
		_, _ = tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO memory_tags (verbatim_id, tag, tag_type) VALUES (?, ?, ?)`,
			verbatimID[:], tag, tagType,
		)
	}
	return tx.Commit()
}

// GetVerbatimsByTags implements TagRepository
func (r *SQLiteRepository) GetVerbatimsByTags(ctx context.Context, tags []string, limit int) ([]uuid.UUID, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(tags))
	args := make([]interface{}, len(tags))
	for i, tag := range tags {
		placeholders[i] = "?"
		args[i] = strings.ToLower(strings.TrimSpace(tag))
	}
	//nolint:gosec // the IN list contains only generated placeholders
	query := fmt.Sprintf(
		`SELECT DISTINCT verbatim_id FROM memory_tags WHERE LOWER(tag) IN (%s) LIMIT ?`,
		strings.Join(placeholders, ","),
	)
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []uuid.UUID
	for rows.Next() {
		var idBytes []byte
		if err := rows.Scan(&idBytes); err != nil {
			continue
		}
		id, err := uuid.FromBytes(idBytes)
		if err != nil {
			continue
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// GetTagsForVerbatim implements TagRepository
func (r *SQLiteRepository) GetTagsForVerbatim(ctx context.Context, verbatimID uuid.UUID) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT tag FROM memory_tags WHERE verbatim_id = ?`,
		verbatimID[:],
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
// Retrieves candidates (fingerprint, verbatim, embedding) by their IDs
func (r *SQLiteRepository) GetCandidatesWithEmbeddings(ctx context.Context, ids []uuid.UUID, wing, room *string) ([]*entities.Candidate, error) {
	return r.getCandidatesWithEmbeddings(ctx, ids, wing, room, false)
}

// GetCausalCandidates hydrates active and contested causal evidence outside
// the active-only vector-search path.
func (r *SQLiteRepository) GetCausalCandidates(ctx context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	return r.getCandidatesWithEmbeddings(ctx, ids, nil, nil, true)
}

func (r *SQLiteRepository) getCandidatesWithEmbeddings(ctx context.Context, ids []uuid.UUID, wing, room *string, includeContested bool) ([]*entities.Candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var candidates []*entities.Candidate
	for _, batch := range candidateIDBatches(ids) {
		placeholders := make([]string, len(batch))
		args := make([]interface{}, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args[i] = id[:]
		}

		//nolint:gosec // the IN list contains only generated placeholders
		lifecycleFilter := `COALESCE(v.lifecycle_state, 'active') = 'active'`
		if includeContested {
			lifecycleFilter = `COALESCE(v.lifecycle_state, 'active') IN ('active', 'contested')`
		}
		//nolint:gosec // G201: lifecycleFilter is a fixed SQL fragment and placeholders are generated; IDs remain bound.
		query := fmt.Sprintf(`
		SELECT v.id, v.content, v.wing, v.room, v.token_count, v.created_at, v.valid_from, v.valid_until, v.kind,
			   v.summary, v.summary_tokens, v.metadata, v.lifecycle_state, v.superseded_by,
			   f.id, f.ftype, f.fact_count, f.token_estimate, f.model_hash, f.data,
			   e.vector, e.dim
		FROM verbatim v
		JOIN fingerprints f ON v.id = f.verbatim_id
		JOIN embeddings e ON v.id = e.id
		WHERE %s AND v.id IN (%s)
		`, lifecycleFilter, strings.Join(placeholders, ","))

		rows, err := r.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("batch query failed: %w", err)
		}

		for rows.Next() {
			var vID, fID []byte
			var vContent, vWing, vKind, fType, fModelHash string
			var vRoom sql.NullString
			var vSummary sql.NullString
			var vMetadata []byte
			var lifecycleState sql.NullString
			var supersededBy sql.NullString
			var vTokenCount, vSummaryTokens, fFactCount, fTokenEstimate, eDim int
			var vCreatedAt float64
			var vValidFrom, vValidUntil sql.NullFloat64
			var fData []byte
			var eVector []byte

			err := rows.Scan(
				&vID, &vContent, &vWing, &vRoom, &vTokenCount, &vCreatedAt, &vValidFrom, &vValidUntil, &vKind,
				&vSummary, &vSummaryTokens, &vMetadata, &lifecycleState, &supersededBy,
				&fID, &fType, &fFactCount, &fTokenEstimate, &fModelHash, &fData,
				&eVector, &eDim,
			)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan candidate embedding: %w", err)
			}

			// Apply wing/room filters
			if wing != nil && vWing != *wing {
				continue
			}
			if room != nil && (!vRoom.Valid || vRoom.String != *room) {
				continue
			}

			// Parse UUID
			id, err := uuid.FromBytes(vID)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("invalid candidate embedding ID: %w", err)
			}

			vec, err := decodeSQLiteEmbeddingVector(eVector, eDim)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("invalid candidate embedding %s: %w", id, err)
			}

			// Build entities
			verbatim := &entities.Verbatim{
				ID:                id,
				Content:           vContent,
				Wing:              vWing,
				TokenCount:        vTokenCount,
				SummaryTokenCount: vSummaryTokens,
				CreatedAt:         time.Unix(int64(vCreatedAt), 0),
				ValidFrom:         nullableUnixTime(vValidFrom),
				ValidUntil:        nullableUnixTime(vValidUntil),
				Kind:              valueobjects.MemoryKind(vKind),
			}
			if vRoom.Valid {
				verbatim.Room = &vRoom.String
			}
			if vSummary.Valid && vSummary.String != "" {
				verbatim.Summary = &vSummary.String
			}
			if len(vMetadata) > 0 {
				_ = json.Unmarshal(vMetadata, &verbatim.Metadata)
			}
			hydrateLifecycleColumns(verbatim, lifecycleState.String, supersededBy)

			fpID, _ := uuid.FromBytes(fID)
			fp := &entities.Fingerprint{
				ID:            fpID,
				VerbatimID:    id,
				Type:          valueobjects.MemoryType(fType),
				FactCount:     fFactCount,
				TokenEstimate: fTokenEstimate,
				ModelHash:     fModelHash,
			}
			_ = json.Unmarshal(fData, &fp.Data)

			candidates = append(candidates, entities.NewCandidate(fp, verbatim, vec))
		}

		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("error iterating rows: %w", err)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("error closing rows: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	return candidates, nil
}

// GetAllEmbeddings implements EmbeddingSource
// Retrieves all embeddings from the store
func (r *SQLiteRepository) GetAllEmbeddings(ctx context.Context) ([]*entities.Embedding, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT v.id, e.model_hash, e.vector, e.dim
		FROM verbatim v
		JOIN embeddings e ON v.id = e.id
		WHERE COALESCE(v.lifecycle_state, 'active') = 'active'
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to query embeddings: %w", err)
	}
	defer rows.Close()

	var embeddings []*entities.Embedding
	for rows.Next() {
		var idBytes, vectorBytes []byte
		var modelHash string
		var dim int
		if err := rows.Scan(&idBytes, &modelHash, &vectorBytes, &dim); err != nil {
			return nil, fmt.Errorf("failed to scan embedding row: %w", err)
		}

		id, err := uuid.FromBytes(idBytes)
		if err != nil {
			return nil, fmt.Errorf("invalid embedding ID: %w", err)
		}

		vec, err := decodeSQLiteEmbeddingVector(vectorBytes, dim)
		if err != nil {
			return nil, fmt.Errorf("invalid embedding %s: %w", id, err)
		}

		embeddings = append(embeddings, &entities.Embedding{
			ID:        id,
			ModelHash: modelHash,
			Vector:    vec,
			Dim:       dim,
		})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return embeddings, nil
}

// SaveAuditLog implements AuditRepository
func (r *SQLiteRepository) SaveAuditLog(ctx context.Context, log *entities.AuditLog) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO audit_log (action, actor, resource, status, metadata) VALUES (?, ?, ?, ?, ?)`,
		log.Action, log.Actor, log.Resource, log.Status, log.Metadata,
	)
	return err
}

// ListAuditLogs implements AuditRepository
func (r *SQLiteRepository) ListAuditLogs(ctx context.Context, limit, offset int) ([]*entities.AuditLog, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, timestamp, action, actor, resource, status, metadata FROM audit_log ORDER BY timestamp DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []*entities.AuditLog
	for rows.Next() {
		l := &entities.AuditLog{}
		var timestamp time.Time
		if err := rows.Scan(&l.ID, &timestamp, &l.Action, &l.Actor, &l.Resource, &l.Status, &l.Metadata); err != nil {
			continue
		}
		l.Timestamp = timestamp
		logs = append(logs, l)
	}
	return logs, nil
}

// GetPolicyByTokenHash implements PolicyRepository
func (r *SQLiteRepository) GetPolicyByTokenHash(ctx context.Context, hash string) (*entities.AccessPolicy, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT token_hash, name, wings, created_at, last_used FROM access_policies WHERE token_hash = ?`,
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

	// Update last_used asynchronously
	go func() {
		_, _ = r.db.Exec(`UPDATE access_policies SET last_used = CURRENT_TIMESTAMP WHERE token_hash = ?`, hash)
	}()

	return &p, nil
}

// SavePolicy implements PolicyRepository
func (r *SQLiteRepository) SavePolicy(ctx context.Context, p *entities.AccessPolicy) error {
	wingsStr := strings.Join(p.Wings, ",")
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO access_policies (token_hash, name, wings, created_at, last_used)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(token_hash) DO UPDATE SET name=excluded.name, wings=excluded.wings`,
		p.TokenHash, p.Name, wingsStr, p.CreatedAt, p.LastUsed,
	)
	return err
}

// DeletePolicy implements PolicyRepository
func (r *SQLiteRepository) DeletePolicy(ctx context.Context, hash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM access_policies WHERE token_hash = ?`, hash)
	return err
}

// ListPolicies implements PolicyRepository
func (r *SQLiteRepository) ListPolicies(ctx context.Context) ([]*entities.AccessPolicy, error) {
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

var _ ports.CausalRelationBatchReader = (*SQLiteRepository)(nil)
