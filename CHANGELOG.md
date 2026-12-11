# Changelog

All notable changes to MIRA will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.9.6] - 2026-12-11

### Changed
- Consolidate agent setup under `mira agent install`, which registers MCP, writes managed instructions, installs native skills, and configures lifecycle hooks where supported; remove the duplicate `mira setup` command.

## [0.9.5] - 2026-12-11

### Added
- Optional cross-project sharing for general user preferences and MIRA Soul identity, controlled independently with `sharing.preferences` / `sharing.soul` or the `mira init` flags `--share-preferences` and `--share-soul`.
- Agent initialization instructions ask for each sharing choice before running `mira init`; both choices default to private.

### Changed
- Project memories remain isolated in project-local stores. Opted-in preferences and Soul use a separate user-level store and daemon; existing memories are never copied or migrated automatically.
- MCP and agent-hook routing applies the sharing policy consistently, reserves part of the recall budget for shared preferences, and keeps project-only memories local.

## [0.9.4] - 2026-12-09

### Added
- Explicit multi-signal capture decisions: every capture records its action (`store_durable`, `store_transient`, or skip), type, confidence, proposed flag, and signals. Strong durable evidence is auto-captured; ambiguous evidence is a short-lived proposed transient in classified mode; noise, direct requests/questions without durable evidence, and sensitive content without durable evidence are skipped. Redacted content is stored only when durable evidence survives redaction.
- `mira agent eval`, a read-only fixture-based evaluation of the capture policy with per-case decisions, false positives/negatives, durable/proposed/skipped counts, and `--json` output; it exits non-zero on mismatches.
- Tiered recall with an absolute `recall.min_score` floor, an optional soul availability check before spending budget, a 25% auto soul share capped at 40%, and selective soul observation with minimum length and interval guards.
- Manifest fields for durable/propose thresholds, proposed TTL, recall min chars/score, and soul budget/observation guards.

### Changed
- Hook capture now uses the explicit assessment and persists the decision metrics instead of relying on a hidden classifier verdict. Full mode still captures substantive content with an expiry for transient items.
- The agent bridge passes `recall.min_chars` alongside `min_score` and falls back to the unthresholded path only when both are zero; the eval set includes uncertain decisions and negation-aware constraints/preferences.
- Agent-saved memory and soul/identity entries default to English, with an explicit user-language override; automatically captured content keeps its original language.
- Soul recall is skipped when no soul snapshot exists and its budget is capped; assistant observations are limited by minimum length and interval unless explicitly configured.

### Fixed
- The default `recall.min_score` was lowered from `0.20` to `0.05`. The value is an absolute `Confidence` floor, and observed project recall often tops out around `0.20` or below `0.10`; the old default could filter every result and make a healthy-looking hook return `{}`. The threshold is documented as a calibration point, not a relevance score.
- Agent events now ensure the project-local daemon is running, with a bounded 10-second wait, so a cold daemon no longer makes a hook return `{}` silently. `mira daemon ensure` was added as an idempotent lifecycle command, and `mira agent doctor` warns when the daemon is stopped or not responding.
- Agent hooks and the MCP server now resolve the project config from the agent manifest instead of letting a root `config.yaml` shadow it. A development config with a non-loopback Prometheus address and no auth token no longer breaks Hermes recall/capture or MCP startup inside the project.
- The Hermes case in the agent install matrix test now uses an isolated `HERMES_HOME`, so test-binary hooks can no longer be written into the real Hermes profile.
- `mira agent eval --json` exited zero despite fixture mismatches; it now prints the JSON and returns a non-zero exit code.
- Reinstalling Hermes replaces previous MIRA shell hooks instead of appending duplicates, and registers the shared `mira server` without pinning a project config path.
- `mira agent status`, `doctor` and `event` select a manifest for the requested client; when the nearest project manifest belongs to another client they fall back to a matching user-scope manifest instead of failing or acting on the wrong integration.
- `mira agent doctor` warns when only a user-scope manifest is available instead of failing a valid user install.
- `mira agent status` and `doctor` default to `--client auto` behavior: they prefer an active hook integration in Hermes-marked projects, accept `--client auto`, and use one consistent user-scope warning. An explicit `--manifest` remains authoritative.
- Windows CI tests now use per-test temporary directories and the platform user-config path, so the agent hook/manifest tests run on Windows instead of assuming `/tmp` and `~/.config`.

### Benchmarks
- Synthetic recall quality: Recall@5/10/20 = 1.000, MRR = 0.917 and nDCG@10 = 0.905 over 6 queries and 5 repetitions on the fixed 20-memory fixture.
- Performance track at 100/1000/10000 memories: SQLite fixture setup, HNSW rebuild, warm HNSW search, SQL fallback and full MIRA recall. At 10,000 memories, the single fixture-ingestion observation is 469.6 s, HNSW rebuild p50 is 12.98 s, and full recall p50 is 358.9 ms; warm HNSW search p50 is 0.39 ms. The combined report and both tracks are published on the benchmark site.

## [0.9.3] - 2026-12-08

### Added
- Project-local configuration discovery: MIRA finds the nearest `.mira/config.yaml` from the current directory, and agent manifests and project configuration resolve from subdirectories too, so `--config` no longer has to be repeated.
- Hermes hook integration: `mira agent install` writes recall and capture shell hooks, normalizes their payloads, injects recall context, and prints the approval hint Hermes requires; `mira agent doctor` reports hooks that are installed but not yet approved.
- CLI help overhaul: MIRA banner, grouped commands, a shared version template, and examples for every visible command.

### Changed
- Agent client lists are generated from the agent registry; `mira setup` is now the legacy client setup command.
- `mira agent uninstall` removes artifacts from every detected client and cleans legacy files; shared configuration (such as Hermes profile MCP entries and hooks) is kept unless `--purge` is passed.
- User-scope artifacts are project-agnostic: they no longer embed a project's wing or configuration path, the MCP entry is registered as `mira server`, and the active wing follows the project the session runs in.
- Hermes YAML configuration is edited in place without losing comments.
- Runtime errors print the error alone instead of dumping the command usage.

### Fixed
- Correct user-scope paths across clients and the OpenCode MCP entry format.
- MCP ownership is matched exactly, user hooks stay project-agnostic, and the Hermes approval hint and stable wing are reported correctly.

## [0.9.2] - 2026-12-07

### Added
- Composable query-intent facets, need-aware recall ranking, and bounded multi-hop causal candidate expansion; benchmark reports can measure need utility without publishing conversation text.
- `mira update` installs the latest GitHub release with SHA-256 verification against the published SHA256SUMS file, replaces the running binary atomically on Unix (rename-aside on Windows), and restarts the project-local daemon when one is running (`--check`, `--version` and `--repo` flags).
- `mira_revoke_consolidation` MCP tool and the `POST /api/v1/memories/revoke-consolidation` REST route revoke a synthesis, restore its sources in one conditional transaction, and stay idempotent on retry.
- After a consolidation commit the vector index is rebuilt from SQL under the graph lock; `mira reindex` is the documented recovery path when that rebuild fails.

### Changed
- Recall uses detected negation, cause, comparison, obligation, decision, identity, and temporal intent to preserve query meaning, direct causal traversal, and surface relevant conflict context.
- Structured diagnostics go to stderr so MCP stdio, `mira query --json` and daemon transports keep machine-readable outputs.
- Consolidation only accepts sources valid at the same reference time; future-dated and expired notes are never eligible as synthesis support.
- Webhook delivery status is documented as having no application producer yet; the local GCC 16 CGO build workaround is recorded for affected toolchains.

### Fixed
- Persisted malformed vectors now fail candidate hydration explicitly; embedding-repository copies use a rooted source directory, and belief recency only breaks equal-confidence ties.
- Import dry-runs validate record types and kinds without writing; real imports report partial failures with a non-zero exit status.
- Clarify content-transfer exports versus full SQL-aware backups, and align retrieval documentation with top-200 candidates and up to two cluster representatives.
- Deleting a memory by verbatim UUID or fingerprint propagates SQL errors, reports unknown IDs as not found, and keeps the vector index synchronized.
- Concurrent exact stores, including MCP, agent captures and imports, reuse the active memory ID and append provenance. Identity includes redacted content, wing, effective room, type, kind and validity bounds. Existing duplicates and their evidence are preserved.
- MiniLM/BERT encoders no longer race on released inference tensors under concurrent use; full-vector and real-chunk regressions are covered by tests.
- Persisted HNSW indexes with stale vectors are rejected at load, and a failed rebuild marks the index not-ready so recall falls back to SQL instead of serving an outdated graph.

### Benchmarks
- MIRA 0.9.1 recorded LoCoMo retrieval recall@10 of 29.9% (0.298752037), not answer quality: 1,976 queries, 0 warmups and 1 repetition. See the [versioned report](https://mira.devbyben.fr/benchmarks/locomo#core-0.9.1).

## [0.9.1] - 2026-12-01

### Changed
- Recall returns memories ranked by final score instead of the allocator's gain-per-token order, with a deterministic UUID tie-break.
- Recall reserves 15% of the budget for the highest-scoring verbatim candidates and recomputes their confidence against the final selection.
- Candidate pool depth and FTS5 limit increased from 100 to 200 in code defaults, config example and application defaults.
- Query expansion keeps question words such as "when" and "where" and weights the caller's original embedding at 0.6.
- Similarity clustering keeps up to two representatives per cluster instead of one.
- Conversation evaluations record the real run start time in `run.started_at_utc` and `run.id`, normalized to UTC; smoke profiles accept `--ablation all`.

### Fixed
- LoCoMo adapter retains session dates and image captions in indexed memory content; judgment IDs and excluded-query counts are unchanged.
- Pairwise overlap similarity is memoized per recall, removing repeated SQL round trips from the greedy allocator.
- Production configuration defaults now match the experimental candidate depth.

### Benchmarks
- Full LoCoMo retrieval-only run: recall@5 0.205, recall@10 0.299, MRR 0.150, nDCG@10 0.172 on 1,976 queries (baseline v0.9.0: 0.033 / 0.063 / 0.035 / 0.029).
- Eleven-variant ablation on a 30-question subset; only relevance, density and belief calibration have bootstrap 95% intervals excluding zero for MRR.
- Reports are text-free and validated; latency from the concurrent run is explicitly not published as a performance figure.

## [0.9.0] - 2026-11-30

### Added
- Optional multilingual `intfloat/multilingual-e5-small` embeddings with a pinned model lock and role-specific query/passage prefixes. MiniLM remains the default.
- Optional local or remote OpenAI-compatible embedding endpoint, selected by configuration; MiniLM remains the default local provider/model.
- Local conversation-evaluation tooling for LoCoMo, LongMemEval, and the MIRA diagnostic dataset, including ablations, paired comparisons, and report validation.

### Changed
- Make embedding compatibility and re-embedding state explicit so a configured model is checked against persisted vectors before recall.
- Default conversation benchmarks to a deterministic one-query smoke sample; use `--profile full` for all eligible queries.
- Harden local HTTP/SSE transport checks and shared-daemon lifecycle handling.

### Fixed
- Preserve safe embedding migration and vector-store fallback behavior across SQLite and PostgreSQL.
- Protect Windows local-auth token files and validate request Host/Origin values for local HTTP services.
- Load local BERT/MiniLM and E5 models on Windows through a temporary writable
  copy of Cybertron's Badger embedding repository; close and remove the copy
  with the embedder.

## [0.8.6] - 2026-10-07

### Added
- **Published agent installation matrix**: `mira agent install` and its
  diagnostic lifecycle cover Codex, Claude Code, Windsurf, Cursor, Claude
  Desktop, Hermes, OpenCode, and Pi Agent with their actual recall and capture
  modes.
- **PostgreSQL benchmark path**: a disposable pgvector Compose service and a
  backend-specific full-recall benchmark report complement the SQLite report.

### Fixed
- **Agent diagnostics**: Claude Code resolves the installed `claude` command,
  and project-scoped Windsurf integrations keep MCP and hook files in the
  project.
- **PostgreSQL recall**: pgvector rows are decoded consistently for HNSW
  rebuild and candidate hydration, so persisted vectors can be recalled.

## [0.8.5] - 2026-10-05

### Added
- **Recall contracts and throughput**: enforce a shared rendered-body budget across configuration, REST, and MCP; batch causal-relation reads and add recall indexes.
- **Official benchmark handoff**: document the validated core-to-site report and snapshot export process.

### Changed
- **CBA allocation**: recompute marginal scores against the selected set, apply the eligibility threshold consistently, and resolve score ties deterministically.

### Fixed
- **Shell installer**: accept the architecture-suffixed executable stored in Linux and macOS release archives.

## [0.8.4] - 2026-10-04

### Added
- **Reproducible benchmarks**: a versioned quality and performance protocol, pinned dataset/model metadata, report validation, and site snapshot export.

### Fixed
- **Retrieval correctness**: semantic ranking, safe reranker defaults, stable HNSW rank after hydration, and bounded causal traversal.
- **Memory lifecycle**: preserve declared types on content updates, align validation across transports, remove stale tags, and reject updates to missing summaries.
- **Storage and recovery**: propagate query errors, repair incomplete HNSW state, stabilize pagination, and preserve embeddings through PostgreSQL round trips.
- **Runtime shutdown**: close owned embedders safely and bound shared shutdown waits.

## [0.8.3] - 2026-09-25

### Fixed
- **Release builds**: native CGO/OpenSSL toolchains now build functional SQLCipher binaries for Linux, macOS, and Windows amd64/arm64.
- **Windows toolchain setup**: MSYS2 OpenSSL paths are resolved dynamically on GitHub-hosted runners.
- **Cross-platform validation**: every release binary is smoke-tested with `mira --version` before packaging.

## [0.8.2] - 2026-09-25

### Fixed
- **Application cleanup**: close partially initialized resources after startup failures.
- **Windows installer**: extract the published executable names used by release archives.

## [0.8.1] - 2026-09-24

### Changed
- **Version metadata**: Runtime, configuration examples, agent skill metadata, API references, and public documentation now report MIRA 0.8.1 consistently.
- **Release maintenance**: The pre-publish script now updates the actual runtime version constant instead of rewriting CLI output directly.

## [0.8.0] - 2026-09-23

### Changed
- **License and ownership notices**: MIRA's current source is now offered under PolyForm Noncommercial 1.0.0. Historical versions before v0.8.0 remain under MIT; the MIRA name and branding are reserved separately.
- **Maintenance funding**: donations are documented as the current sole source of MIRA maintenance funding, without a support or SLA commitment.

## [0.7.0] - 2026-09-22

### Added
- **Portable SQL recall fallback**: HNSW warm-up and recovery now fall back to a repository-backed brute-force search on both SQLite and PostgreSQL.
- **Persistent session coherence**: selected memory IDs now survive process restarts with TTL cleanup.
- **PostgreSQL lexical and lifecycle parity**: GIN-backed lexical retrieval, portable SQL caches, and transactional re-embedding are available on PostgreSQL.

### Changed
- **Identity is core MIRA memory**: continuity snapshots, drift measurement, model-transition reinforcement, and all eight `soul_*` MCP tools are part of the standard runtime.
- **Public identity naming**: the MCP surface uses only `soul_*` tools; no former extension flag, API alias, or public compatibility facade remains.
- **PostgreSQL identity parity**: built-in identity memory uses MIRA's configured SQL dialect and initializes on PostgreSQL as well as SQLite.
- **Health diagnostics**: vector health compares the derived HNSW index with authoritative embeddings and exposes missing/orphaned counts.

### Fixed
- **Consolidation consistency**: synthesized facts now receive retrieval tags and source vectors are removed or rebuilt after consolidation, preventing deleted notes from remaining recallable.
- **PostgreSQL parameter binding**: batch UUID and tag lookups now use explicit bound placeholders instead of driver-dependent array arguments.
- **Cross-platform tests**: shared vector test helpers compile on Windows as well as Unix.

## [0.6.0] - 2026-09-21

### Added
- **Stateless MCP HTTP transport**: `transport: http` serves JSON-RPC requests
  at `POST /mcp`, alongside the existing stdio and SSE transports.
- **Operational endpoints**: Prometheus metrics and `/health`, `/health/live`,
  and `/health/ready` are served from the application-owned metrics server.

### Changed
- **SQLCipher runtime**: Mira now uses the maintained
  `github.com/benoitpetit/go-sqlcipher/v4` fork at `v4.17.0-mira.2`, bundling
  SQLCipher 4.17.0, SQLite 3.53.3, OpenSSL, and optional FTS5 support.
- **Dashboard authentication**: The dashboard shell remains accessible when
  REST authentication is enabled; API requests use a session-scoped Bearer
  token supplied by the user.

### Fixed
- **Encrypted SQLite creation**: A configured SQLCipher key is applied before
  WAL and other connection options, preventing a new database from being
  initialized in plaintext. Passphrases with quotes are covered by regression
  tests.
- **Storage errors**: Missing memories and fingerprints now map to typed
  not-found errors, so REST clients receive HTTP 404 responses.
- **Embedding cache recovery**: Incomplete Cybertron model downloads are
  discarded and retried rather than becoming a permanent fallback state.

## [0.4.7] - 2026-04-30

### Added
- **SSE Transport**: MCP server now supports `transport: sse` for Server-Sent Events over HTTP, enabling remote clients and web UIs. Configurable via `mcp.address`.
- **Multi-Turn Memory Injection**: `mira_recall` accepts an optional `session_id` parameter. Memories selected in previous turns of the same session receive a +30% relevance boost, improving conversational coherence across multiple agent turns.
- **Dynamic Budget Adjustment**: The recall budget automatically scales ±20% based on query complexity (token count). Short queries (< 5 tokens) reduce budget by 20%; long queries (> 50 tokens) increase it by 20%.
- **Diversity Boost in CBA**: The greedy Context Budget Allocator now applies a diversity boost (+10% α per new subject covered), favoring candidates that introduce novel topics and improving context coverage.
- **Exact Deduplication**: New `SearchExact` method on vector stores performs content-hash exact matching before storage, preventing identical verbatims from being stored twice.
- **Cross-Layer T0/T1 Validation**: `NativeExtractor` performs soft coherence checks between verbatim (T0) and fingerprint (T1). Validates entity presence, type/data alignment, and token ratio sanity. Inconsistencies are stored in `fingerprint.data.custom.validation_alerts`.
- **Negation Detection**: English and French negation patterns (`not`, `pas`, `jamais`, etc.) are detected during extraction and set `negated=true` on the fingerprint.
- **Semantic Causal Graph Filtering**: Causal relations now require shared subjects or entities between source and target fingerprints, drastically reducing false positives.
- **Health Check MCP Tool**: New `mira_health` tool returns a quick JSON status (`status`, `db_connected`, `memory_count`) for liveness/readiness probes.
- **Enhanced Metrics**: Prometheus metrics now include `mira_store_facts_total` and `mira_recall_selected_total` counters, plus `UpdateMemoryCount`/`UpdateVectorCount` gauges.
- **Structured Logging in RecallMemory**: Added `logger` support to `RecallMemory` with operational logging (budget, candidates, selected, duration).

### Changed
- **Graceful Shutdown**: SIGINT/SIGTERM handling now includes a 5-second timeout and proper SSE server shutdown before database closure.
- **MCP Transport Options**: `stdio` remains the default; `sse` is now a fully supported alternative.

### Fixed
- **ConsolidateMemories Bug**: Fixed critical bug where `ConsolidateMemories` deleted ALL memories in a room instead of only the cluster member UUIDs.
- **SQLite Concurrency**: Increased `maxOpenConns` from 1 to 10 for better concurrent read performance under WAL mode.
- **HNSW Validation**: Added runtime dimension and model-hash consistency checks at startup, with automatic rebuild on mismatch.

## [0.4.6] - 2026-04-24

### Changed
- Maintenance release — dependency updates and internal cleanup.

## [0.4.5] - 2026-04-24

### Added
- **Embedded identity configuration**: MIRA accepts identity tuning options in its own configuration, including extraction confidence, drift threshold, recall budget, model-transition behaviour and evolution history.
- **Embedded identity API**: Identity continuity is initialized directly by the MIRA application and shares its database and memory pipeline.

### Changed
- **Version bump**: 0.4.4 → 0.4.5

## [0.4.4] - 2026-04-23

### Added
- **Agent identity continuity (opt-in)**: MIRA can embed identity persistence across sessions and model changes.
  - Identity continuity was initially opt-in and added eight identity tools to the MCP surface.
  - Identity snapshots shared the MIRA database and memory context.

### Changed
- **Default mode was initially MIRA-only**: Identity continuity was later moved into the core runtime and enabled automatically.

## [0.4.3] - 2026-04-23

### Fixed
- **Identity MCP parameter names**: Corrected identity tool parameters to use explicit names such as `agent_id`, `model_id`, `from_model` and `to_model`.

## [0.4.2] - 2026-04-17

### Performance & Scalability
- **HNSW Tuned Defaults**: Increased `M` from 16 → 32 and `EfSearch` from 50 → 100 for better recall quality and graph connectivity at scale
- **Concurrent Embedding Pool**: Replaced the global mutex in `CybertronEmbedder` with a model instance pool (default 2 instances)
  - Multiple `Encode` calls now run in parallel instead of being fully serialized
  - Significant latency reduction under concurrent load (e.g. multiple `mira_recall` or `mira_store` operations)

### Changed
- **Parallel Recall Pipeline**: Dense HNSW search and lexical FTS5 search now execute concurrently via `errgroup`
  - Both branches run simultaneously and merge via RRF once complete
  - Reduces end-to-end `mira_recall` latency when FTS5 is enabled

### Fixed
- **Removed Ineffective HNSW Parameter**: `EfConstruction` was configured but never applied by the underlying `coder/hnsw` library (v0.4.0)
  - Parameter is now documented as inactive and defaults to `0` to avoid confusion

## [0.4.0] - 2026-04-17

### Added
- **Enhanced Recall Pipeline**: Multi-stage retrieval system transforming `mira_recall` from simple vector search into a hybrid intelligence pipeline
  - **Query Expansion**: Generates semantic variants (cleaned, stop-word-free, keyword-focused) and averages their embeddings for robust cross-lingual retrieval
  - **FTS5 Lexical Search**: SQLite full-text search via `verbatim_fts` virtual table with auto-triggers and automatic backfill
  - **RRF Hybrid Fusion**: Reciprocal Rank Fusion (`k=60`) merges dense HNSW and lexical FTS5 rankings into a unified candidate list
  - **Search-Time Clustering**: Real-time deduplication by grouping candidates with cosine similarity ≥ 0.88 and selecting the best representative per cluster
  - **Tag-Based Retrieval**: New `memory_tags` table indexing extracted entities, subjects, and keywords; matching tags receive an additive relevance boost during CBA scoring
  - **Heuristic Reranker**: Optional lightweight pure-Go reranker using Jaccard overlap, exact-phrase bonus, and length balance; blended at `0.7*semantic + 0.3*rerank`
  - **Adaptive Threshold Methods**: Dynamic relevance pruning with three strategies (`iqr`, `elbow`, `mean_stddev`), clamped between configurable floor (0.15) and ceiling (0.75)
  - **Fallback Vector Store**: Transparent `FallbackVectorStore` wrapper that auto-routes HNSW searches to SQLite vector store when the index is not ready

- **New `recall` Configuration Section**: Centralized configuration for all recall enhancements
  - `adaptive_threshold_method`, `enable_fts5`, `rrf_k`, `query_expansion`, `search_time_clustering`, `reranker`

- **TagRepository Port & Implementation**: `StoreTags`, `GetVerbatimsByTags`, `GetTagsForVerbatim` implemented in `SQLiteRepository`

- **StoreMemory Tag Extraction**: Automatic tag extraction from entities, subjects, and content keywords on every store operation

### Changed
- **Documentation Overhaul**
  - Added `docs/INDEX.md`: documentation entry point and capability map
  - Added `docs/ARCHITECTURE.md`: comprehensive technical deep-dive into Clean Architecture, T0/T1/T2, CBA algorithm, recall pipeline, storage layer, and configuration model
  - Added `docs/FEATURES.md`: complete feature catalog covering all MIRA capabilities
  - Updated `README.md` and `README_FR.md` with the enhanced recall pipeline, updated configuration examples, and revised project structure
  - Updated `docs/API_REFERENCES.md` with recall pipeline internals and configuration reference

- **Config Example Updated**: `config.example.yaml` now includes the complete `recall` section

### Fixed
- **HNSW Reliability**: Recall no longer fails when HNSW is still building from scratch; fallback vector store ensures 100% recall availability

## [0.3.3] - 2026-04-14

### Added
- **Clear Memory Tool**: New `mira_clear_memory` MCP tool for permanent memory deletion
  - `global` mode: deletes all memories across all wings/rooms and resets the HNSW index
  - `room` mode: deletes only memories within a specific `wing` and optional `room`
  - Implemented `ClearAll` and `ClearByRoom` in SQLite repository and HNSW vector store

- **T0 Reference Resolution for Causal Chain**: `mira_causal_chain` now correctly resolves `T0:<uuid>` verbatim references to fingerprint IDs before tracing the causal graph
  - Added `GetFingerprintByVerbatimID` repository method
  - Enables LLMs to chain tools using verbatim references returned by recall

- **ID Exposure in Tool Outputs**: `mira_recall` and `mira_timeline` now include exact memory IDs in their text output
  - Allows reliable downstream chaining to `mira_causal_chain` and `mira_load`

### Fixed
- **LLM Self-Correction for Invalid IDs**: `mira_causal_chain` and `mira_load` return explicit, actionable error messages when invalid or invented IDs are passed
  - Error text instructs the caller to use exact IDs from `mira_recall` or `mira_timeline`
  - Reduces hallucinated identifiers like `T0:b0p-session-note-1`

- **Cross-Language Recall Robustness**: Adaptive relevance threshold lowered from 0.30 to 0.15 for small corpora (<100 memories)
  - Significantly improves retrieval when querying in one language against memories stored in another (e.g., English query → French memories)

## [0.3.2] - 2026-04-13

### Added
- **Fallback Wings for Recall**: `mira_recall` now supports `fallback_wings` parameter
  - Comma-separated list of alternate wings to search when primary wing yields no results
  - Enables cross-team/cross-project knowledge retrieval without changing the query

- **Default Room Mapping**: Automatic room assignment based on detected memory type
  - `decision` → `decisions`, `fact` → `facts`, `preference` → `preferences`
  - `session_note` → `session`, `debug_log` → `debug`
  - Reduces friction when storing memories without explicit room metadata

- **Adaptive Relevance Threshold**: Recall now adapts pruning threshold for small corpora
  - Databases with fewer than 10 memories use a lowered threshold (0.3) so queries still return useful results

### Fixed
- **Fingerprint UUID Alignment**: `GetCandidatesWithEmbeddings` now correctly returns fingerprint IDs instead of verbatim IDs
- **Fingerprint Data Population**: JSON fingerprint data is now properly unmarshalled from SQLite (was returning empty Data fields)
- **HNSW ID Consistency**: `AddCandidate` now maps HNSW nodes using `Verbatim.ID` instead of `Fingerprint.ID`, aligning the vector index with the embeddings table
- **CLI Version String**: Corrected version output from `v0.3.0` to `v0.3.2`

### Changed
- **Replaced archived prose library with native Go implementation**
  - Removed `github.com/jdkato/prose` dependency (library is archived/unmaintained)
  - Created `NativeExtractor`: Rule-based NLP/NER using regex patterns and gazetteers
  - Full interface compliance: `FingerprintExtractor`, `Embedder`, `CausalRelationDetector`
  - Tokenization with `tiktoken-go` for accurate token counting
  - Entity extraction via capitalized word detection + known entity lists
  - Causal relation detection using regex patterns (BECAUSE, TRIGGERED, CONTRADICTS, etc.)
  - Zero breaking changes: External MCP API unchanged

- **Documentation Cleanup**: Removed internal development docs (`docs/adr/`, `docs/dev/`, `docs/PLAN.md`) and temporary debug files from public repository

- **Project-Scoped Data Storage**: Default storage path changed from `./mira_data` to `.mira/`
  - Each project now gets its own isolated, hidden memory database
  - MIRA automatically appends `.mira/` to `.gitignore` when a `.gitignore` file exists in the project root
  - Prevents accidental commits of runtime data

- **Zero-Config Startup & Multi-Platform Config Resolution**
  - MIRA can now start without any `config.yaml` file (uses built-in defaults)
  - Added `config.ResolveConfigPath()` with cross-platform fallbacks:
    - explicit `-config` flag → `MIRA_CONFIG` env var → `./config.yaml` → OS user config dir (`~/.config/mira/`, `~/Library/Application Support/mira/`, `%APPDATA%/mira/`)
  - Added `MIRA_DATA_PATH` environment variable to override the storage path without editing config files
  - Improves MCP client integration (e.g. b0p) by removing the hard dependency on a present `config.yaml`

## [0.3.1] - 2026-04-12

### Added
- **Structured Logging Interface**: New `Logger` port with implementations
  - `SimpleLogger`: Production-ready logger with prefix support
  - `NoOpLogger`: No-op implementation for testing
  - Integrated into `StoreMemory` to fix silent error handling
  - Logs warnings for non-fatal errors (vector store, causal graph)

- **Complete Causal Graph BFS**: Full implementation of causal chain traversal
  - `GetChain()`: BFS traversal up to `maxDepth` levels for ancestors
  - `GetConsequences()`: BFS traversal up to `maxDepth` levels for descendants
  - Proper cycle detection with visited node tracking
  - Respects the `max_depth` parameter in `mira_causal_chain` tool

- **EmbeddingSource Interface**: Dependency inversion for vector stores
  - New `EmbeddingSource` port defining data access for vector stores
  - `GetCandidatesWithEmbeddings()`: Batch fetch candidates by ID
  - `GetAllEmbeddings()`: Fetch all embeddings for index building
  - `HNSWStore` now depends on `EmbeddingSource` interface (was concrete `SQLiteRepository`)
  - Enables swapping SQLite with other storage backends

- **Centralized Vector Utilities**: Eliminated cosine similarity duplication
  - `util.CosineSimilarity()`: Full cosine similarity calculation
  - `util.CosineSimilarityNormalized()`: Optimized for pre-normalized vectors
  - `util.CosineDistance()`: Returns distance (1 - similarity)
  - Removed 4 duplicate implementations across the codebase
  - All vector operations now use centralized, tested functions

- **Comprehensive Documentation**: Complete godoc for all ports
  - Package-level documentation for `ports` packages
  - Interface documentation with usage examples
  - Method documentation with parameter descriptions
  - Architecture notes and dependency explanations

### Changed
- **Configuration Completeness**: Added missing config fields
  - `embeddings.model_hash`: Model identifier for tracking
  - `mcp.timeout_seconds`: MCP operation timeout
  - `storage.sqlite.*`: Full SQLite configuration (journal_mode, synchronous, cache_size, mmap_size, temp_store)
  - `overlap_cache.*`: TTL and max entries for overlap cache
  - All fields validated with sensible defaults

- **Documentation Accuracy**: 100% consistency between README and code
  - Removed references to non-existent files (WHITEPAPER.md, API_EXAMPLES.md)
  - Fixed Prometheus metrics names to match implementation
  - Synchronized causal detection patterns with actual code
  - Documented all webhook headers including legacy ones
  - Corrected project structure diagrams

### Removed
- **Unused Configuration**: Removed `max_concurrent_queries`
  - Parameter was documented but never implemented
  - Removed from config struct, validation, and documentation

### Fixed
- **Silent Error Handling**: StoreMemory now logs all non-fatal errors
  - Vector store addition failures
  - Causal node creation failures
  - Causal relation detection failures
  - Edge addition failures

---

## [0.3.0] - 2026-04-10

### Changed
- **Clean Architecture Refactor**: Complete codebase restructure following Uncle Bob's Clean Architecture principles
  - Clear separation: Domain → Use Cases → Interface Adapters → Frameworks
  - Dependency Inversion: inner layers define interfaces (ports), outer layers implement
  - Domain Layer (`internal/domain/`): Pure business entities and value objects
    - Entities: Verbatim, Fingerprint, Embedding, CausalNode, Candidate
    - Value Objects: MemoryType, RenderMode, RelationType
  - Use Cases Layer (`internal/usecases/`): Application business rules
    - Interactors: StoreMemory, RecallMemory, LoadMemory, GetTimeline, GetStatus, GetCausalChain, ArchiveMemories
    - Ports: Repository interfaces, Service interfaces
  - Adapters Layer (`internal/adapters/`): Concrete implementations
    - SQLite repository implementing all repository ports
    - Native Go NLP extractor with rule-based NER and cybertron/simple embedders
    - SQLite vector store and overlap cache
    - HNSW vector store for approximate nearest neighbor search
  - Interfaces Layer (`internal/interfaces/`): External protocol adapters
    - MCP controller decoupled from business logic
  - App Layer (`internal/app/`): Composition root with dependency injection
  - Full logic preservation: All algorithms (CBA scoring, extraction, causal detection) remain identical
  - Zero breaking changes: External MCP API unchanged
  - Enhanced testability: All use cases testable with mocks

- **Enhanced Error Handling**: Improved error handling throughout vector stores
  - HNSW search now returns errors for diagnostics instead of silently failing
  - Thread-safe error logging in HNSW search operations

- **Configuration Validation**: Automatic defaults for invalid values
  - Comprehensive validation for all config sections (Storage, Embeddings, Allocator, HNSW, Metrics, Webhooks, MCP)
  - Automatic application of sensible defaults for missing or invalid values
  - Config validation tests

### Added
- HNSW Vector Index: Fully integrated Hierarchical Navigable Small World graph
  - O(log n) approximate nearest neighbor search (vs O(n) SQLite before)
  - 100x+ speedup at scale (>100k memories)
  - Background index building from SQLite on startup via `BuildFromStore()`
  - Automatic fallback to SQLite exact search during build or for filtered queries
  - Hybrid search with metadata filtering (wing/room)

- Cybertron Embeddings: Real transformer embeddings via Cybertron library
  - Integrated sentence-transformers/all-MiniLM-L6-v2 model (384D)
  - Automatic model download on first run (~80MB)
  - Fallback to SimpleEmbedder if Cybertron fails to load
  - Thread-safe encoding with mutex protection

- Performance Metrics System: Comprehensive metrics collection
  - Counters for operations (store, recall, search)
  - Latency tracking with percentiles (p50, p90, p95, p99)
  - Gauges for active searches, queue depth, cache hit rates
  - Integrated into `mira_status` tool output
  - Thread-safe atomic operations

- Prometheus Metrics Export: External monitoring support
  - HTTP endpoint at `/metrics` for Prometheus scraping
  - Health check endpoints at `/health`, `/health/live`, `/health/ready`
  - Configurable listen address (default: `:9090`)
  - Histograms with configurable buckets
  - Enabled via `metrics.enabled: true` in config

- Webhook Notifications: HTTP callbacks for events
  - Event types: `embedding.completed`, `embedding.failed`, `store.completed`, `causal.detected`
  - HMAC signature support for security
  - Configurable retry logic with circuit breaker pattern
  - Fixed event routing to subscribed endpoints
  - Enabled via `webhooks.enabled: true` in config

- Retry Logic: Exponential backoff for resilient operations
  - Configurable max attempts, initial delay, max delay, multiplier
  - Support for custom retryable error types
  - Context-aware cancellation

- Circuit Breaker: Resilience pattern for external calls
  - States: Closed, Open, HalfOpen
  - Configurable failure thresholds and timeout
  - Thread-safe implementation

- Health Checks: Kubernetes-ready probes
  - Liveness probe (`/health/live`) - is the process running
  - Readiness probe (`/health/ready`) - is the service ready to accept traffic
  - Full health check (`/health`) - detailed component status

- API Examples Documentation: Practical usage guide
  - `API_EXAMPLES.md` with 7 sections
  - JSON examples for all MCP tools
  - Integration patterns (sessions, code reviews, onboarding)
  - Best practices and error handling

### Fixed
- **Critical Bug Fixes**
  - HNSW `BuildFromStore()` now properly loads all embeddings from SQLite on startup (was empty)
  - `SQLiteVectorStore.Search()` now sorts results by cosine similarity (was sorted by date only)
  - `GetFingerprintByID()` now properly implemented (was returning "not implemented" error)
  - Webhook manager now correctly routes events to subscribed endpoints (was comparing wrong IDs)
  - Causal detection now respects temporal ordering (cause must precede effect)
  - Data race in Cybertron embedder fixed with proper mutex locking

### Configuration
```yaml
metrics:
  enabled: true
  prometheus_addr: ":9090"

webhooks:
  enabled: false
  workers: 3
  endpoints: []

hnsw:
  M: 16
  Ml: 0.25
  ef_construction: 200
  ef_search: 50
```

## [0.2.0] - 2026-04-09

### Added
- Technical Whitepaper: Comprehensive architecture documentation
- Extended VectorStore Interface: Added AddCandidate() and Delete() methods
- BuildFromStore(): Rebuild HNSW index from all existing embeddings in SQLite

### Changed
- Default Vector Search: Now uses HNSW by default (was SQLite)
- Configuration: HNSW config section now active by default
- Complexity: Vector search O(log n) instead of O(n)

## [0.1.0] - 2026-04-08

### Added
- Initial release of MIRA
- T0/T1/T2 memory architecture
- CBA (Context Budget Allocator) algorithm
- SQLite storage with WAL mode
- MCP server with 7 tools: mira_store, mira_recall, mira_load, mira_causal_chain, mira_status, mira_timeline, mira_archive
- Causal graph with 5 relation types: BECAUSE, TRIGGERED, CONTRADICTS, UPDATES, RESOLVES
- UTF-8 extraction with entity recognition
- Sigmoid density scoring
- Session boost and causal penalty
- Greedy allocation with dynamic renormalization
- Embedding model versioning
- SimpleEmbedder (deterministic pseudo-random embeddings) for testing

---

[0.4.7]: https://github.com/benoitpetit/mira/releases/tag/v0.4.7
[0.8.4]: https://github.com/benoitpetit/mira/releases/tag/v0.8.4
[0.8.5]: https://github.com/benoitpetit/mira/releases/tag/v0.8.5
[0.8.3]: https://github.com/benoitpetit/mira/releases/tag/v0.8.3
[0.8.2]: https://github.com/benoitpetit/mira/releases/tag/v0.8.2
[0.8.1]: https://github.com/benoitpetit/mira/releases/tag/v0.8.1
[0.8.0]: https://github.com/benoitpetit/mira/releases/tag/v0.8.0
[0.4.6]: https://github.com/benoitpetit/mira/releases/tag/v0.4.6
[0.4.5]: https://github.com/benoitpetit/mira/releases/tag/v0.4.5
[0.4.4]: https://github.com/benoitpetit/mira/releases/tag/v0.4.4
[0.4.3]: https://github.com/benoitpetit/mira/releases/tag/v0.4.3
[0.4.2]: https://github.com/benoitpetit/mira/releases/tag/v0.4.2
[0.4.0]: https://github.com/benoitpetit/mira/releases/tag/v0.4.0
[0.3.3]: https://github.com/benoitpetit/mira/releases/tag/v0.3.3
[0.3.2]: https://github.com/benoitpetit/mira/releases/tag/v0.3.2
[0.3.1]: https://github.com/benoitpetit/mira/releases/tag/v0.3.1
[0.3.0]: https://github.com/benoitpetit/mira/releases/tag/v0.3.0
[0.2.0]: https://github.com/benoitpetit/mira/releases/tag/v0.2.0
[0.1.0]: https://github.com/benoitpetit/mira/releases/tag/v0.1.0
