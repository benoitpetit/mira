package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/google/uuid"
)

func setLifecycleMetadata(metadata map[string]any, state string, supersededBy *uuid.UUID) map[string]any {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["lifecycle_state"] = state
	if supersededBy == nil {
		delete(metadata, "superseded_by")
	} else {
		metadata["superseded_by"] = supersededBy.String()
	}
	return metadata
}

func hydrateLifecycle(v *entities.Verbatim) {
	if v == nil {
		return
	}
	v.NormalizeProvenance()
	if v.LifecycleState == "" {
		if value, ok := v.Metadata["lifecycle_state"].(string); ok && value != "" {
			v.LifecycleState = value
		} else {
			v.LifecycleState = entities.LifecycleActive
		}
	}
	if v.SupersededBy == nil {
		value, _ := v.Metadata["superseded_by"].(string)
		if parsed, err := uuid.Parse(value); err == nil {
			v.SupersededBy = &parsed
		}
	}
}

func hydrateLifecycleColumns(v *entities.Verbatim, state string, supersededBy sql.NullString) {
	if v == nil {
		return
	}
	if state != "" {
		v.LifecycleState = state
	}
	if supersededBy.Valid {
		if parsed, err := uuid.Parse(supersededBy.String); err == nil {
			v.SupersededBy = &parsed
		}
	}
	hydrateLifecycle(v)
}

type lifecycleSQL interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func updateLifecycle(ctx context.Context, execer lifecycleSQL, id uuid.UUID, state string, supersededBy *uuid.UUID, postgres bool) error {
	row := execer.QueryRowContext(ctx, func() string {
		if postgres {
			return `SELECT metadata FROM verbatim WHERE id=$1`
		}
		return `SELECT metadata FROM verbatim WHERE id=?`
	}(), func() any {
		if postgres {
			return id
		}
		return id[:]
	}())
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		return err
	}
	metadata := map[string]any{}
	_ = json.Unmarshal(raw, &metadata)
	metadata = setLifecycleMetadata(metadata, state, supersededBy)
	payload, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	query := `UPDATE verbatim SET metadata=$1 WHERE id=$2`
	args := []any{payload, id}
	if !postgres {
		query, args = `UPDATE verbatim SET metadata=? WHERE id=?`, []any{string(payload), id[:]}
	}
	supersededByValue := any(nil)
	if supersededBy != nil {
		supersededByValue = supersededBy.String()
	}
	if postgres {
		query = `UPDATE verbatim SET metadata=$1, lifecycle_state=$2, superseded_by=$3 WHERE id=$4`
		args = []any{payload, state, supersededByValue, id}
	} else {
		query = `UPDATE verbatim SET metadata=?, lifecycle_state=?, superseded_by=? WHERE id=?`
		args = []any{string(payload), state, supersededByValue, id[:]}
	}
	if _, err := execer.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return setBeliefSourceActivity(ctx, execer, id, state == entities.LifecycleActive, postgres)
}

func (r *SQLiteRepository) SetVerbatimLifecycle(ctx context.Context, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if err := r.SetVerbatimLifecycleTx(ctx, tx, id, state, supersededBy); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLiteRepository) SetVerbatimLifecycleTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	if err := updateLifecycle(ctx, tx, id, state, supersededBy, false); err != nil {
		return err
	}
	return nil
}

func (r *PostgreSQLRepository) SetVerbatimLifecycle(ctx context.Context, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if err := r.SetVerbatimLifecycleTx(ctx, tx, id, state, supersededBy); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *PostgreSQLRepository) SetVerbatimLifecycleTx(ctx context.Context, tx *sql.Tx, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	if err := updateLifecycle(ctx, tx, id, state, supersededBy, true); err != nil {
		return err
	}
	return nil
}

// SupersedeConsolidationSourceTx atomically claims an unchanged active source.
// A conditional write locks the row before lifecycle metadata and belief support
// are updated, and a mismatch aborts the caller's entire synthesis transaction.
func supersedeConsolidationSourceTx(ctx context.Context, tx *sql.Tx, source *entities.Verbatim, fingerprintID, synthesisID uuid.UUID, at time.Time, postgres bool) error {
	query := `UPDATE verbatim SET lifecycle_state='superseded', superseded_by=? WHERE id=? AND COALESCE(lifecycle_state,'active')='active' AND superseded_by IS NULL AND content=? AND wing=? AND kind=? AND room IS ? AND valid_from IS ? AND valid_until IS ? AND (valid_from IS NULL OR valid_from<=?) AND (valid_until IS NULL OR valid_until>=?) AND EXISTS (SELECT 1 FROM fingerprints f WHERE f.verbatim_id=verbatim.id AND f.id=? AND f.ftype='session_note')`
	instant := float64(at.UnixNano()) / 1e9
	args := []any{synthesisID.String(), source.ID[:], source.Content, source.Wing, source.Kind, source.Room, unixTimeOrNil(source.ValidFrom), unixTimeOrNil(source.ValidUntil), instant, instant, fingerprintID[:]}
	if postgres {
		query = `UPDATE verbatim SET lifecycle_state='superseded', superseded_by=$1 WHERE id=$2 AND COALESCE(lifecycle_state,'active')='active' AND superseded_by IS NULL AND content=$3 AND wing=$4 AND kind=$5 AND room IS NOT DISTINCT FROM $6 AND valid_from IS NOT DISTINCT FROM $7 AND valid_until IS NOT DISTINCT FROM $8 AND (valid_from IS NULL OR valid_from<=$9) AND (valid_until IS NULL OR valid_until>=$9) AND EXISTS (SELECT 1 FROM fingerprints f WHERE f.verbatim_id=verbatim.id AND f.id=$10 AND f.ftype='session_note')`
		args = []any{synthesisID.String(), source.ID, source.Content, source.Wing, source.Kind, source.Room, unixTimeOrNil(source.ValidFrom), unixTimeOrNil(source.ValidUntil), instant, fingerprintID}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("consolidation source %s changed or is no longer eligible", source.ID)
	}
	return updateLifecycle(ctx, tx, source.ID, entities.LifecycleSuperseded, &synthesisID, postgres)
}

func (r *SQLiteRepository) SupersedeConsolidationSourceTx(ctx context.Context, tx *sql.Tx, source *entities.Verbatim, fingerprintID, synthesisID uuid.UUID, at time.Time) error {
	return supersedeConsolidationSourceTx(ctx, tx, source, fingerprintID, synthesisID, at, false)
}
func (r *PostgreSQLRepository) SupersedeConsolidationSourceTx(ctx context.Context, tx *sql.Tx, source *entities.Verbatim, fingerprintID, synthesisID uuid.UUID, at time.Time) error {
	return supersedeConsolidationSourceTx(ctx, tx, source, fingerprintID, synthesisID, at, true)
}

// RestoreConsolidationSourceTx restores only sources still owned by this
// synthesis. An already-restored source is accepted only for an idempotent retry
// after the synthesis was contested (e.g. index rebuild failed after commit).
func restoreConsolidationSourceTx(ctx context.Context, tx *sql.Tx, id, synthesisID uuid.UUID, postgres bool) error {
	query := `UPDATE verbatim SET lifecycle_state='active', superseded_by=NULL WHERE id=? AND ((lifecycle_state='superseded' AND superseded_by=?) OR (COALESCE(lifecycle_state,'active')='active' AND superseded_by IS NULL AND EXISTS (SELECT 1 FROM verbatim s WHERE s.id=? AND s.lifecycle_state='contested')))`
	args := []any{id[:], synthesisID.String(), synthesisID[:]}
	if postgres {
		query = `UPDATE verbatim SET lifecycle_state='active', superseded_by=NULL WHERE id=$1 AND ((lifecycle_state='superseded' AND superseded_by=$2) OR (COALESCE(lifecycle_state,'active')='active' AND superseded_by IS NULL AND EXISTS (SELECT 1 FROM verbatim s WHERE s.id=$2 AND s.lifecycle_state='contested')))`
		args = []any{id, synthesisID}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("consolidation source %s no longer belongs to synthesis %s", id, synthesisID)
	}
	return updateLifecycle(ctx, tx, id, entities.LifecycleActive, nil, postgres)
}
func (r *SQLiteRepository) RestoreConsolidationSourceTx(ctx context.Context, tx *sql.Tx, id, synthesisID uuid.UUID) error {
	return restoreConsolidationSourceTx(ctx, tx, id, synthesisID, false)
}
func (r *PostgreSQLRepository) RestoreConsolidationSourceTx(ctx context.Context, tx *sql.Tx, id, synthesisID uuid.UUID) error {
	return restoreConsolidationSourceTx(ctx, tx, id, synthesisID, true)
}
