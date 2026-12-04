# Webhook and local build status

## Webhooks

The webhook manager can register endpoints, queue events, sign deliveries, and
retry failures via its dead-letter queue. However, the application currently
has no production calls to `WebhookManager.Trigger`: enabling webhooks does
not itself produce notifications. The event names in `config.example.yaml`
are aspirational; in particular, `store.completed` has no defined event-specific
payload, transaction boundary, or deduplication semantics. Do not rely on it for
storage notifications. A future producer needs an agreed privacy-safe contract
(no verbatim or secrets), a post-commit boundary, and explicit delivery and
idempotency guarantees before it is wired in.

## GCC 16 and SQLCipher

On Linux x86-64 with GCC 16.2.1, the pinned
`github.com/benoitpetit/go-sqlcipher/v4 v4.17.0-mira.2` fails to link due to
`R_X86_64_DTPOFF32` relocations against `xoshiro_s` in `sqlite3.c`. No SQLCipher
replacement or storage format change has been validated here. A local workaround
is Clang (tested with 23.1.3), for example:

```sh
CC=clang go test -tags fts5 ./internal/agentmemory ./internal/adapters/storage -run 'TestCompactHistory|TestNewSQLiteRepository_EncryptsDatabase|TestSearchLexical$|TestSearchExact$' -count=1
CC=clang go build -tags fts5 ./cmd/mira
```

The targeted tests exercise identity compaction, encrypted database creation and
reopening, and FTS5 searches. This is not a validation of GCC or an upstream
SQLCipher replacement; verify the appropriate complete suite for your platform.

## Identity history retention

Increasing `MaxHistoryVersions` does not restore previously compacted snapshots
to public history. They remain stored and their parent links remain resolvable;
the increased limit applies to snapshots that have not already been compacted.
This was also the behavior before the compaction query was optimized.
