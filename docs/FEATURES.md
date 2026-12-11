# MIRA Feature Catalog

Complete inventory of MIRA capabilities.

---

## Memory Model

### Autonomous agent installation

- `mira agent install` configures MIRA in Codex, Claude Code, Windsurf, Cursor, Claude Desktop, Hermes, OpenCode and Pi Agent.
- Managed instruction blocks are idempotent and preserve user-authored content.
- `minimal`, `standard` and `complete` policies bound automatic capture and recall injection.
- Native hooks use a short-lived fail-open event bridge; `agent status` reports `hook`, `skill-guided` or `none` separately for recall and capture.
- Credential-shaped values are redacted before storage or injected context.
- Project memories remain local; `sharing.preferences` and `sharing.soul`
  independently opt a project into a separate user-level store. Both default
  to false, and existing memories are never migrated automatically.

### Coherence and autonomy

- Role-aware soul capture with bounded trait evidence; only assistant observations are normative.
- Immutable snapshot retention with milestone preservation and non-destructive compaction.
- Reversible consolidation (`active` → `superseded`; synthesis revocation restores sources).
- Evidence-backed causal edges with confidence, status, detector and configured temporal windows.
- Quality-aware CBA using extraction confidence, validation freshness and lifecycle state.
- Versioned local belief registry with bounded feedback calibration.

The SQL repository remains authoritative for lifecycle and belief projections.
Active recall excludes `superseded`, `archived`, `contested` and `revoked`
projections; derived vector, tag, causal and belief indexes can therefore be
rebuilt without changing the T0/T1/T2 records. Explicit decisions and
preferences may create deterministic beliefs with temporal validity and source
provenance. Feedback is recorded through atomic per-belief/type counters and
calibrates source reliability inside the bounded `[0.75, 1.20]` interval.

| Feature | Description |
|---------|-------------|
| T0 Verbatim Storage | Full UTF-8 text up to 64KB |
| T1 Fingerprint Extraction | Structured JSON with entities, subjects, decisions, negation flag |
| T2 Embedding Generation | 384D vectors via Cybertron (local transformer) |
| Triple Representation Pipeline | Automatic T0→T1→T2 extraction on store |
| Render Mode Adaptation | Header / Fingerprint / Verbatim based on remaining budget |
| Embedding LRU Cache | 1000-entry thread-safe cache for query embeddings |
| Cross-Layer Validation | Soft T0/T1 coherence checks: entity presence, type/data alignment, token ratio sanity |
| Negation Detection | EN/FR regex patterns (`not`, `pas`, `jamais`…) set `negated=true` on fingerprints |
| Exact Deduplication | Stores reuse the active memory with the same redacted content, wing, effective room, kind, type and validity bounds (stored to the second). Each capture appends a provenance event; the scalar metadata keeps the first origin. Updating a memory to an identity held by another active memory fails and leaves both intact. |

---

## Memory Types & Lifecycle

| Feature | Description |
|---------|-------------|
| Auto Type Detection | Detects decision, fact, preference, session_note, debug_log |
| Business Memory Kinds | Persistent `identity`, `user`, `project`, `task`, `knowledge`, and `history` roles, independently filterable from type |
| Decay Rate System | Per-type exponential decay (λ from 0.001 to 0.5) |
| Eligible for Archive | Session notes (>30d) and debug logs (>7d) become eligible under the configured age thresholds; archival is explicitly triggered |
| Archive Tool (`mira_archive`) | Explicitly archive eligible records and report an estimated token count archived from active recall; records remain stored |
| Archive CLI (`mira gc`) | Read-only preview by default; `--apply` archives eligible records without deleting them |
| Clear Memory Tool (`mira_clear_memory`) | Global or wing/room-scoped permanent deletion |
| Lifecycle Authority | `active`, `superseded`, `archived` and `contested` are persisted on T0 and mirrored in metadata |
| Default Room Mapping | Auto-assigns rooms based on detected memory type |

---

## Retrieval & Ranking

Query wording is classified into composable deterministic facets: negation,
cause, comparison, obligation, decision, identity, and temporal. Facets are
used to preserve intent during expansion, apply a bounded need-match ranking
signal from structured memory fields, and choose directed causal neighbors.
This signal does not by itself filter candidates. Causal expansion is limited
to three levels and 24 additional candidates. Conflict rendering can surface
contradictory or contested evidence; ordinary recall still excludes archived
and superseded memories. Historical recall can select a validity point with an
optional RFC3339 `at` value.

| Feature | Description |
|---------|-------------|
| Context Budget Allocation (CBA) | Greedy budget heuristic with quality, belief, causal and diversity modifiers; it has no global-optimum guarantee |
| Budget Cost Estimate | `ceil(max(1.3 × whitespace words, Unicode characters / 3.5))` per rendered body; not a model tokenizer count |
| Eight-Signal Scoring | Relevance × Density × Recency × Quality × Belief × (1-Overlap) × Session × Causal |
| Greedy Selection | Chooses highest current score per estimated cost; no global-optimum guarantee |
| Diversity Modifier | Optional bounded boost for newly covered subjects during greedy selection |
| Session Boost | Configurable time-window boost; defaults to +20% within two hours |
| Session Memory Injection | `session_id` parameter boosts memories selected in previous turns (default +30%) |
| Dynamic Budget Adjustment | Queries with fewer than five whitespace-delimited words use 80% of the selected budget |
| Causal Relation Modifier | Reliable causal neighbours adjust selection without hiding contradictions |
| Dynamic Renormalization | Overlap, causal relation, session and diversity modifiers recalculated during greedy selection |
| Adaptive Confidence Threshold | IQR mode uses the first quartile of extraction confidence with a configured floor; low-confidence inclusion is opt-in and recall may return no results |
| Cross-Language Recall | Depends on the configured embedding model; the default MiniLM is English-focused, multilingual E5 is configurable, and local/remote OpenAI-compatible embedding endpoints are optional |
| User Preference Lane | With no explicit `kind` filter, recalls `user` and `identity` memories from `general` using 20% of the effective estimated-token budget; unused budget flows to other results |
| Fallback Wings | Comma-separated alternate wings searched if primary is empty |
| Query Expansion | Generates query variants and averages embeddings |
| SQL Lexical Search | SQLite FTS5 or PostgreSQL GIN-backed simple text search |
| Hybrid Search (RRF) | Reciprocal Rank Fusion (k=60) merging dense HNSW and SQL lexical results |
| Search-Time Clustering | Real-time deduplication by clustering candidates with cos-sim ≥ 0.88 |
| Tag-Based Retrieval | `memory_tags` table with automatic tag boost in scoring |
| Heuristic Reranker | Lightweight lexical reranker (Jaccard + phrase bonus + length balance) |
| Adaptive Threshold Methods | Three methods: `iqr` (default), `elbow`, `mean_stddev` |
| Fallback Vector Store | Transparent HNSW → portable SQL brute-force fallback when index is not ready |
| Persistent Session Cache | Selected memory IDs survive restarts and expire by TTL |
| Consolidation Index Coherence | Rebuilds the derived vector index when a consolidation update cannot be applied incrementally |
| Exact Vector Search | `SearchExact` content-hash matching for precise lookups |
| Quality-Aware Recall | Extraction confidence, validation freshness, lifecycle and bounded belief calibration are included before greedy re-normalization |

---

## Vector Search Infrastructure

| Feature | Description |
|---------|-------------|
| HNSW Approximate NN | Approximate vector search with M=32, efSearch=100; measured latency depends on the index, data, and host |
| HNSW Validation | Runtime dimension + model-hash consistency check; auto-rebuild on mismatch |
| HNSW Persistence | Saves/loads `vectors.bin` across restarts |
| HNSW Seed | Configurable RNG seed (default 42); repeatability still depends on ordered input and graph traversal ties |
| HNSW Encryption | Optional AES-256-GCM encryption; without a key the index is stored unencrypted |
| Background Index Build | Builds HNSW from authoritative SQL embeddings on startup if needed |
| Portable Brute-Force Vector Store | Exact cosine similarity fallback over the authoritative repository |
| Fallback Vector Store Wrapper | Automatic failover when HNSW reports "not ready" |
| Cross-Platform HNSW | Unix full support + Windows stub fallback |

PostgreSQL is supported as an authoritative backend. `mira reembed` prepares
and validates the complete vector batch, promotes SQLite/PostgreSQL rows in one
transaction, and then installs the verified HNSW index. A configured model
change requires restarting a resident daemon with the target configuration.

---

## Causal Graph

| Feature | Description |
|---------|-------------|
| 5 Relation Types | BECAUSE, TRIGGERED, CONTRADICTS, UPDATES, RESOLVES |
| Semantic Filtering | Relations require shared subjects/entities between source and target |
| Pattern-Based Detection | Regex detection from verbatim content (EN + FR) |
| Temporal Validation | Cause must precede effect in time |
| BFS Chain Traversal | `mira_causal_chain` upstream with configurable `max_depth` |
| Consequence Traversal | Optional downstream effect inclusion |
| T0 Reference Resolution | Resolves `T0:<uuid>` verbatim refs to fingerprint IDs |
| Cycle Detection | Visited-node tracking prevents infinite loops |

---

## MCP API Tools

| Tool | Description |
|------|-------------|
| `mira_store` | Store memory with auto-extraction; exact retries return the active memory ID and record another capture |
| `mira_ingest` | Select substantive conversation messages and store history memories |
| `mira_recall` | Retrieve context via multi-stage pipeline (expansion, hybrid search, clustering, reranker). Supports `session_id` for multi-turn injection |
| `mira_load` | Load full verbatim by ID |
| `mira_update` | Replace memory content and regenerate derived data |
| `mira_search` | Raw semantic search; requires a wing unless global search is explicit |
| `mira_consolidate` | Merge redundant session notes within a wing |
| `mira_causal_chain` | Trace causal relationships |
| `mira_timeline` | Chronological reconstruction with filters |
| `mira_status` | System statistics, health, version, and uptime |
| `mira_health` | Quick health check: JSON with `status`, `db_connected`, `memory_count` |
| `mira_archive` | Explicitly archive eligible old memories; records remain stored |
| `mira_clear_memory` | Permanent deletion (global or room-scoped) |
| `mira_compress` | Create a rule-based summary for an eligible session note |

### Built-in identity tools

| Tool | Description |
|------|-------------|
| `soul_capture` | Capture and version identity from a conversation |
| `soul_recall` | Compose identity context and relevant MIRA memories under one token budget |
| `soul_drift` | Measure identity drift across immutable versions |
| `soul_swap` | Preserve identity continuity across model transitions |
| `soul_status` | Inspect the current identity snapshot |
| `soul_history` | Inspect immutable identity versions and lineage |
| `soul_update` | Apply a natural-language identity directive |
| `soul_patch` | Apply explicit bounded identity fields |

The default MCP profile is `full` and advertises all 14 `mira_*` and 8
`soul_*` tools. `mcp.tool_profile: minimal` advertises only the 14 `mira_*`
tools; identity functionality remains registered by the server.

These eight tools are enabled automatically. They use the same database,
encryption boundary, MIRA recall pipeline and allocator budget as the rest of
the server.

---

## Observability & Operations

| Feature | Description |
|---------|-------------|
| Prometheus Metrics | Counters (`store_total`, `recall_total`, `search_total`, `errors_total`, `store_facts_total`, `recall_selected_total`), histograms (`*_duration_seconds`), gauges (`memory_count`, `vector_count`) exposed on `:9090/metrics` |
| Health Endpoints | `/health`, `/health/live`, `/health/ready` |
| Health Check Tool | `mira_health` MCP tool for quick liveness probes |
| Structured Metrics Output | Latency percentiles (p50/p90/p95/p99) in `mira_status` |
| Webhook Notifications | Delivery infrastructure exists, but no application events are emitted; see [status](WEBHOOKS.md) |
| Circuit Breaker | Resilience pattern for webhook HTTP calls |
| Retry Logic | DLQ retry loop every 60s + exponential backoff |
| Structured Logging | `SimpleLogger` with prefix support integrated into StoreMemory and RecallMemory |
| Graceful Shutdown | 5-second timeout on SIGINT/SIGTERM; SSE server shutdown before DB close |

---

## REST HTTP API

| Feature | Description |
|---------|-------------|
| Optional REST Server | Disabled by default; enable via `api.enabled: true` or `--with-api` flag |
| Local Memory Explorer | Embedded dashboard at `/` with statistics, wing-scoped or explicitly global semantic search, timeline lifecycle badges, filters, causal context and session-scoped bearer-token support |
| 14 Endpoints | `POST /memories`, `POST /memories/ingest`, `GET/PUT/DELETE /memories/{id}`, `POST /memories/recall`, `POST /memories/search`, `POST /memories/consolidate`, `DELETE /memories`, `GET /timeline`, `POST /archive`, `GET /causal/{id}`, `GET /status`, `GET /openapi.json` |
| Bearer Token Auth | Optional `Authorization: Bearer <token>` — `/openapi.json` and dashboard assets are public while `/api/v1` data stays protected |
| OpenAPI 3.1 Spec | Machine-generated Go struct spec served at `GET /openapi.json` (zero external deps) |
| Middleware Stack | Recovery (panic → 500), structured access logging, auth — all composable |
| Configurable Timeouts | `read_timeout_seconds` and `write_timeout_seconds` (default 30s each) |
| Graceful Shutdown | REST server shut down within 5s on SIGINT/SIGTERM before MCP server and DB |

---

## CLI (cobra)

| Feature | Description |
|---------|-------------|
| `server` subcommand | Start the MCP server (stdio/SSE/stateless HTTP at `/mcp`); flags: `--with-api`, `--api-addr`, `--api-token`; built-in identity memory is automatic |
| `init` sharing flags | `--share-preferences` and `--share-soul` independently opt in; the shared user-level daemon starts on demand and is separate from project daemons |
| `migrate` subcommand | Run SQLite schema migrations and exit |
| `doctor` subcommand | Check system health and print a human-readable configuration summary |
| `setup` subcommand | One-click MCP registration for Codex and Claude Code (`--automatic-memory` prompt hook plus optional final-response `Stop` hook; Claude scope `local|project|user`), Windsurf (native prompt hook, optional response hook), Cursor and Claude Desktop, with dry-run and protected JSON merges |
| `query` subcommand | One-shot recall query from the terminal (`--query`, `--wing`, `--room`, `--kind`, `--budget`) |
| `export` subcommand | Export MIRA JSON, portable Markdown, or a Mem0 V3 list-compatible JSON envelope (`--format`, `--wing`, `--output`, `--limit`) |
| `import` subcommand | Import JSON, MIRA Markdown, or Mem0 V3 list exports, with auto-detection and dry-run (`--format`, `--file`, `--wing`) |
| `ingest` subcommand | Extract T0/T1/T2 history memories from JSON exports or an immediate JSONL stdin stream (`--stream`); previews selected messages and can include assistant replies explicitly |
| `gc` subcommand | Preview eligible archive records; `--apply` archives without deleting them |
| `reembed` subcommand | Atomically migrate all embeddings to the configured SQLite or PostgreSQL model after `--yes` |
| Context-efficiency evaluation | `mira optimize --assertions expected.json --stats-only` measures retained evidence coverage and coverage per 1K optimized tokens without an LLM |
| Global `--config` / `-c` flag | Resolves config path: flag → `MIRA_CONFIG` env → `./config.yaml` → OS config dir |
| `--version` flag | Print MIRA version and exit |

---

## Configuration & Deployment

| Feature | Description |
|---------|-------------|
| YAML Configuration | Full `config.yaml` with validation |
| Zero-Config Startup | Embedded defaults; no config file required |
| Multi-Platform Config Resolution | `--config` → `MIRA_CONFIG` → `./config.yaml` → OS config dir |
| `MIRA_DATA_PATH` Override | Environment variable to change storage path |
| Project-Scoped Storage | Default `.mira/` per project with auto-gitignore |
| At-Rest Encryption | Optional SQLCipher for SQLite and AES-256-GCM for HNSW; without separate keys neither file is encrypted |
| Config Validation | Sensible defaults applied for all missing/invalid fields |
| SSE Transport | MCP server can run over Server-Sent Events (`transport: sse`) in addition to stdio |
| HTTP Transport | Stateless JSON-RPC MCP requests are served at `POST /mcp` (`transport: http`) |
| REST API Config | `api.enabled`, `api.address`, `api.auth_token`, `api.read_timeout_seconds`, `api.write_timeout_seconds` |

---

## NLP & Extraction

| Feature | Description |
|---------|-------------|
| Native Go Extractor | Rule-based NER replacing archived `prose` library |
| Entity Extraction | Capitalized word detection + known entity gazetteers |
| Subject Inference | Infers subjects from sentence structure |
| Token Cost Estimation | Local conservative estimates using whitespace count and Unicode character count; values are not exact counts from a model-specific tokenizer |
| Default Embedding Model | `all-MiniLM-L6-v2` (English-focused); Cybertron model IDs and OpenAI-compatible local/remote endpoints are configurable |
| Causal Pattern Detection | Regex-based relation detection (EN + FR) |
| Model Hash Tracking | Tracks which embedding model generated each vector |
| T0/T1 Validation Alerts | Inconsistencies stored in `fingerprint.data.custom.validation_alerts` |

---

## Testing & Quality

| Feature | Description |
|---------|-------------|
| Unit Tests | ~77% coverage across domain, usecases, adapters |
| Race Detector Tests | `go test -tags fts5 -race ./...` |
| Legacy selector microbenchmark | `make bench-locomo` measures the CBA selector using synthetic candidates; it is not the LoCoMo dataset and does not measure full application recall |
| Versioned benchmark protocol | `make bench-public` runs the independent quality and performance tracks; `make bench-public-validate` validates local reports; official results require clean source and complete provenance |
| Benchmark visualization | The legacy `scripts/benchmark.html` is a hard-coded demo and is not evidence; public measurements appear at [mira.devbyben.fr/benchmarks](https://mira.devbyben.fr/benchmarks) only after official validation |
| Health Check Tests | Tests for liveness, readiness, component status |

---

*Describes the current source checkout; the latest published core release is v0.9.5.*
*Last updated: 2026-12-11*
