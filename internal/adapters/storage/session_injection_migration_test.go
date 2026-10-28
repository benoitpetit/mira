package storage

import (
	"strings"
	"testing"
)

func TestSessionInjectionMigrationsAreAdditiveAndReversible(t *testing.T) {
	tests := []struct {
		name string
		fs   interface{ ReadFile(string) ([]byte, error) }
		dir  string
		id   string
	}{
		{name: "sqlite", fs: migrationsFS, dir: "migrations", id: "memory_id BLOB NOT NULL"},
		{name: "postgres", fs: migrationsPostgresFS, dir: "migrations_postgres", id: "memory_id UUID NOT NULL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			up, err := tt.fs.ReadFile(tt.dir + "/020_session_injected_memories.up.sql")
			if err != nil {
				t.Fatalf("read up migration: %v", err)
			}
			down, err := tt.fs.ReadFile(tt.dir + "/020_session_injected_memories.down.sql")
			if err != nil {
				t.Fatalf("read down migration: %v", err)
			}
			for _, fragment := range []string{"CREATE TABLE IF NOT EXISTS session_injected_memories", tt.id, "expires_at", "PRIMARY KEY (session_id, memory_id)", "idx_session_injected_memories_expiry"} {
				if !strings.Contains(string(up), fragment) {
					t.Errorf("up migration missing %q: %s", fragment, up)
				}
			}
			for _, fragment := range []string{"DROP INDEX IF EXISTS idx_session_injected_memories_expiry", "DROP TABLE IF EXISTS session_injected_memories"} {
				if !strings.Contains(string(down), fragment) {
					t.Errorf("down migration missing %q: %s", fragment, down)
				}
			}
		})
	}
}
