package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

func TestMemoryIdentitySQLite(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testIdentityBackfill(t, db, false)
	path := filepath.Join(t.TempDir(), "concurrent.db")
	open := func() *SQLiteRepository {
		r, err := NewSQLiteRepository(path, DefaultSQLiteOptions())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		return r
	}
	testConcurrentClaims(t, open(), open())
}

func TestMemoryIdentityPostgres(t *testing.T) {
	repo := postgresIdentityTestRepo(t)
	testIdentityBackfill(t, repo.DB(), true)
	testConcurrentClaims(t, repo, repo)
}

// Exercise the migration on a v20 database, including evidence an exact store
// would no longer create. PostgreSQL uses a transaction-local test schema.
func testIdentityBackfill(t *testing.T, db *sql.DB, pg bool) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Errorf("rollback identity migration test: %v", err)
		}
	}()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	fs, dir := migrationsFS, "migrations"
	if pg {
		fs, dir = migrationsPostgresFS, "migrations_postgres"
		exec(`CREATE SCHEMA mira_backfill_test`)
		exec(`SET LOCAL search_path TO mira_backfill_test,public`)
	}
	files, err := fs.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() >= "021" || !strings.HasSuffix(f.Name(), ".up.sql") {
			continue
		}
		ddl, err := fs.ReadFile(dir + "/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		exec(string(ddl))
	}
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	rooms := []any{nil, nil, "", nil, nil}
	bounds := []any{nil, nil, nil, 0, nil}
	for i, id := range ids {
		state := "active"
		if i == 4 {
			state = "archived"
		}
		exec(`INSERT INTO verbatim(id,content,wing,kind,token_count,created_at,room,valid_until,metadata,lifecycle_state) VALUES ($1,'legacy','wing','knowledge',1,$2,$3,$4,$5,$6)`, memoryIDParam(id, pg), i+1, rooms[i], bounds[i], `{"provenance":{"source":"legacy","extension":"retained"}}`, state)
		exec(`INSERT INTO fingerprints(id,verbatim_id,ftype,extracted_at,data) VALUES ($1,$2,'fact',1,'{}')`, memoryIDParam(uuid.New(), pg), memoryIDParam(id, pg))
	}
	ddl, err := fs.ReadFile(dir + "/021_store_identity.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(ddl))
	var n int
	for query, want := range map[string]int{`SELECT COUNT(*) FROM verbatim`: 5, `SELECT COUNT(*) FROM fingerprints`: 5, `SELECT COUNT(*) FROM memory_identity_claims`: 3, `SELECT COUNT(*) FROM memory_provenance`: 5} {
		if err := tx.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d want %d err=%v", query, n, want, err)
		}
	}
	for i, id := range ids {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM memory_identity_claims WHERE verbatim_id=$1`, memoryIDParam(id, pg)).Scan(&n); err != nil || (n == 1) != (i != 1 && i != 4) {
			t.Fatalf("legacy owner %d count=%d err=%v", i, n, err)
		}
		var raw, meta []byte
		if err := tx.QueryRow(`SELECT p.provenance,v.metadata FROM memory_provenance p JOIN verbatim v ON v.id=p.verbatim_id WHERE v.id=$1`, memoryIDParam(id, pg)).Scan(&raw, &meta); err != nil {
			t.Fatal(err)
		}
		var event map[string]string
		var legacy map[string]map[string]string
		if json.Unmarshal(raw, &event) != nil || json.Unmarshal(meta, &legacy) != nil || event["extension"] != "retained" || legacy["provenance"]["extension"] != "retained" {
			t.Fatalf("lost legacy evidence: %s %s", raw, meta)
		}
	}
	// A retry after upgrade must use the backfilled key, not acquire a second
	// spelling of the same identity. When the original becomes inactive the
	// surviving legacy duplicate takes over; both keep their own history.
	capture := func(want uuid.UUID, room *string, until *time.Time) {
		t.Helper()
		v := entities.NewVerbatim("legacy", "wing", room)
		v.ValidUntil = until
		v.NormalizeProvenance()
		fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "model")
		hit, err := claimMemoryTx(context.Background(), tx, v, fp, ports.CaptureMemory, pg)
		if err != nil || hit == nil || hit.VerbatimID != want.String() {
			t.Fatalf("canonical owner: %v, want %s, err=%v", hit, want, err)
		}
	}
	empty := ""
	epoch := time.Unix(0, 0)
	capture(ids[0], nil, nil)
	capture(ids[2], &empty, nil)
	capture(ids[3], nil, &epoch)
	exec(`UPDATE verbatim SET lifecycle_state='archived' WHERE id=$1`, memoryIDParam(ids[0], pg))
	capture(ids[1], nil, nil)
	if err := tx.QueryRow(`SELECT COUNT(*) FROM memory_identity_claims`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("post-upgrade claim count=%d err=%v", n, err)
	}

}

func testConcurrentClaims(t *testing.T, first, second ports.Repository) {
	t.Helper()
	ctx := context.Background()
	model := entities.NewEmbeddingModel("claim-test", 3)
	if err := first.RegisterModel(ctx, model); err != nil {
		t.Fatal(err)
	}
	wing := uuid.NewString()
	store := func(r ports.Repository) (uuid.UUID, error) {
		v := entities.NewVerbatim("claim race", wing, nil)
		v.NormalizeProvenance()
		fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, model.ModelHash)
		tx, err := r.Begin()
		if err != nil {
			return uuid.Nil, err
		}
		defer func() { _ = tx.Rollback() }() // Ignore ErrTxDone after the successful commit below.
		hit, err := r.ClaimMemoryTx(ctx, tx, v, fp, ports.CaptureMemory)
		if err != nil {
			return uuid.Nil, err
		}
		if hit != nil {
			return uuid.MustParse(hit.VerbatimID), tx.Commit()
		}
		if err := r.StoreVerbatimTx(ctx, tx, v); err != nil {
			return uuid.Nil, err
		}
		if err := r.StoreFingerprintTx(ctx, tx, fp); err != nil {
			return uuid.Nil, err
		}
		return v.ID, tx.Commit()
	}
	type result struct {
		id  uuid.UUID
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, r := range []ports.Repository{first, second} {
		go func() { <-start; id, err := store(r); results <- result{id, err} }()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.id != b.id {
		t.Fatalf("claim race: %+v / %+v", a, b)
	}
}
