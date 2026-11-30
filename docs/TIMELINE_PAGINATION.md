# Timeline dates and pagination

`since` and `until` accept RFC3339 timestamps (including offsets) and ISO calendar dates (`YYYY-MM-DD`). Timestamp offsets are normalized to UTC. Calendar-date `since` values include the day from UTC midnight; calendar-date `until` values include the full UTC day. Both timestamp bounds are inclusive.

Timeline results keep their existing display timestamp format. Pass `next_cursor` back unchanged to continue pagination. New cursors use the opaque versioned format `v1:<RFC3339 timestamp>|<UUID>` and order rows by timestamp descending, then UUID descending. The timestamp is stored as fractional Unix seconds at millisecond precision in the SQLite/PostgreSQL `extracted_at` numeric column; no schema migration is needed. Values written by older releases with whole-second precision decode unchanged, so existing databases keep working without a backfill.

Legacy RFC3339 timestamp-only cursors remain accepted. Because they do not contain a row ID, resuming from one cannot continue inside a group of rows with equal timestamps; rows at that exact timestamp are skipped. A legacy cursor is interpreted at whole-second precision and may skip more rows near the boundary than a versioned cursor. Use the returned versioned cursor for reliable pagination through ties.
