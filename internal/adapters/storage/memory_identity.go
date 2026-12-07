package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

func (*SQLiteRepository) ClaimMemoryTx(ctx context.Context, tx *sql.Tx, v *entities.Verbatim, f *entities.Fingerprint, mode ports.ClaimMode) (*ports.StoredMemory, error) {
	return claimMemoryTx(ctx, tx, v, f, mode, false)
}
func (*PostgreSQLRepository) ClaimMemoryTx(ctx context.Context, tx *sql.Tx, v *entities.Verbatim, f *entities.Fingerprint, mode ports.ClaimMode) (*ports.StoredMemory, error) {
	return claimMemoryTx(ctx, tx, v, f, mode, true)
}

// The upsert takes SQLite's writer lock or locks
// the particular PostgreSQL identity until commit. A separate SELECT then
// sees the preceding writer's commit under READ COMMITTED. Resolve against
// live evidence, since legacy duplicates can outlive an owner or change state.
func claimMemoryTx(ctx context.Context, tx *sql.Tx, v *entities.Verbatim, f *entities.Fingerprint, mode ports.ClaimMode, pg bool) (*ports.StoredMemory, error) {
	keyExpr := `json_array($1,$2,$3,$4,$5,CAST($6 AS REAL),CAST($7 AS REAL))`
	match := `v.content=$1 AND v.wing=$2 AND v.room IS $3 AND v.kind=$4 AND f.ftype=$5 AND v.valid_from IS $6 AND v.valid_until IS $7`
	if pg {
		keyExpr = `sha256(convert_to(jsonb_build_array($1::text,$2::text,$3::text,$4::text,$5::text,$6::double precision,$7::double precision)::text,'UTF8'))`
		match = `v.content=$1 AND v.wing=$2 AND v.room IS NOT DISTINCT FROM $3 AND v.kind=$4 AND f.ftype=$5 AND v.valid_from IS NOT DISTINCT FROM $6 AND v.valid_until IS NOT DISTINCT FROM $7`
	}
	args := []any{v.Content, v.Wing, v.Room, v.Kind, f.Type, unixTimeOrNil(v.ValidFrom), unixTimeOrNil(v.ValidUntil)}
	var key any
	var claimed uuid.UUID
	if err := tx.QueryRowContext(ctx, `INSERT INTO memory_identity_claims(identity_key,verbatim_id) VALUES (`+keyExpr+`,$8) ON CONFLICT(identity_key) DO UPDATE SET verbatim_id=memory_identity_claims.verbatim_id RETURNING identity_key,verbatim_id`, append(args, memoryIDParam(v.ID, pg))...).Scan(&key, &claimed); err != nil {
		return nil, err
	}
	var owner, fpID uuid.UUID
	var out ports.StoredMemory
	query := `SELECT v.id,f.id,f.ftype,v.kind,COALESCE(f.fact_count,0),v.token_count,COALESCE(f.model_hash,'') FROM verbatim v JOIN fingerprints f ON f.verbatim_id=v.id WHERE ` + match + ` AND v.lifecycle_state='active'`
	lookup := func(filter string, params []any) error {
		return tx.QueryRowContext(ctx, query+filter+` ORDER BY v.created_at,v.id,f.id LIMIT 1`, params...).Scan(&owner, &fpID, &out.Type, &out.Kind, &out.FactCount, &out.TokenCount, &out.ModelHash)
	}
	err := sql.ErrNoRows
	if claimed != v.ID {
		err = lookup(` AND v.id=$8`, append(args, memoryIDParam(claimed, pg)))
	}
	if err == sql.ErrNoRows {
		err = lookup("", args)
	}
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	found := err == nil
	if found && mode == ports.ReplaceMemory {
		return nil, fmt.Errorf("active memory %s already owns the replacement identity", owner)
	}
	if !found {
		owner = v.ID
	}
	id := memoryIDParam(owner, pg)
	if owner != claimed {
		if _, err := tx.ExecContext(ctx, `UPDATE memory_identity_claims SET verbatim_id=$1 WHERE identity_key=$2`, id, key); err != nil {
			return nil, err
		}
	}
	if !found {
		return nil, nil
	}
	data, err := json.Marshal(v.Metadata["provenance"])
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO memory_provenance(verbatim_id,provenance) VALUES ($1,$2)`, id, string(data)); err != nil {
		return nil, fmt.Errorf("append capture: %w", err)
	}
	out.VerbatimID = owner.String()
	out.FingerprintID = fpID.String()
	return &out, nil
}

// Replacing a verbatim reuses its ID and must not invent another capture.
func recordFirstProvenance(ctx context.Context, tx *sql.Tx, v *entities.Verbatim, pg bool) error {
	p, ok := v.Metadata["provenance"]
	if !ok {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_provenance(verbatim_id,provenance) SELECT $1,$2 WHERE NOT EXISTS (SELECT 1 FROM memory_provenance WHERE verbatim_id=$1)`, memoryIDParam(v.ID, pg), string(data))
	return err
}

func memoryIDParam(id uuid.UUID, pg bool) any {
	if pg {
		return id
	}
	return id[:]
}
