CREATE TABLE IF NOT EXISTS session_injected_memories (
    session_id TEXT NOT NULL,
    memory_id UUID NOT NULL,
    expires_at DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (session_id, memory_id)
);

CREATE INDEX IF NOT EXISTS idx_session_injected_memories_expiry
    ON session_injected_memories(expires_at);
