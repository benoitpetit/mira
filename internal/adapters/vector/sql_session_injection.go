package vector

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// SQLSessionInjectionStore tracks delivered context independently from the
// session ranking cache.
type SQLSessionInjectionStore struct {
	db       *sql.DB
	postgres bool
}

func NewSQLSessionInjectionStore(db *sql.DB, dialect string) *SQLSessionInjectionStore {
	postgres := strings.EqualFold(strings.TrimSpace(dialect), "postgres") || strings.EqualFold(strings.TrimSpace(dialect), "postgresql")
	return &SQLSessionInjectionStore{db: db, postgres: postgres}
}

func (s *SQLSessionInjectionStore) LoadInjected(ctx context.Context, sessionID string) ([]uuid.UUID, error) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	now := float64(time.Now().Unix())
	deleteQuery := `DELETE FROM session_injected_memories WHERE expires_at <= ?`
	selectQuery := `SELECT memory_id FROM session_injected_memories WHERE session_id = ? AND expires_at > ? ORDER BY memory_id`
	if s.postgres {
		deleteQuery = `DELETE FROM session_injected_memories WHERE expires_at <= $1`
		selectQuery = `SELECT memory_id FROM session_injected_memories WHERE session_id = $1 AND expires_at > $2 ORDER BY memory_id`
	}
	if _, err := s.db.ExecContext(ctx, deleteQuery, now); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, selectQuery, sessionID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if s.postgres {
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
		} else {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return nil, err
			}
			parsed, err := uuid.FromBytes(raw)
			if err != nil {
				return nil, err
			}
			id = parsed
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *SQLSessionInjectionStore) MarkInjected(ctx context.Context, sessionID string, ids []uuid.UUID, expiresAt time.Time) error {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" || len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	query := `INSERT OR REPLACE INTO session_injected_memories(session_id, memory_id, expires_at) VALUES (?, ?, ?)`
	if s.postgres {
		query = `INSERT INTO session_injected_memories(session_id, memory_id, expires_at) VALUES ($1, $2, $3) ON CONFLICT (session_id, memory_id) DO UPDATE SET expires_at = EXCLUDED.expires_at`
	}
	for _, id := range ids {
		var memoryID any = id[:]
		if s.postgres {
			memoryID = id.String()
		}
		if _, err := tx.ExecContext(ctx, query, sessionID, memoryID, float64(expiresAt.Unix())); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLSessionInjectionStore) ResetInjected(ctx context.Context, sessionID string) error {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	query := `DELETE FROM session_injected_memories WHERE session_id = ?`
	if s.postgres {
		query = `DELETE FROM session_injected_memories WHERE session_id = $1`
	}
	_, err := s.db.ExecContext(ctx, query, sessionID)
	return err
}

var _ ports.SessionInjectionStore = (*SQLSessionInjectionStore)(nil)
