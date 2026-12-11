# MIRA Documentation

Welcome to the comprehensive documentation for **MIRA** — *Memory with Information-theoretic Relevance Allocation*.

---

## What is MIRA?

MIRA is a **long-term memory system for Large Language Models (LLMs)** designed to select useful memories for a constrained context window. Unlike systems that retrieve only by similarity, MIRA combines ranking signals with a greedy budget heuristic. Its budget is an estimate and the selection does not guarantee a global optimum.

### Core Philosophy

- **Context is finite** — LLM windows range from 4K to 128K tokens, but projects span thousands of interactions.
- **Not all memories are equal** — information density, recency, causal links, and narrative coherence matter.
- **Local-first defaults** — SQLite, native extraction, and embeddings run locally by default; optional Ollama extraction and network MCP transports use configured endpoints.
- **[Market benchmark references](MARKET_REFERENCES.md)** — published competitor figures with explicit non-comparability guidance.

---

## Documentation Map

| Document | Description |
|----------|-------------|
| [README.md](../README.md) | Quick start, installation, high-level overview |
| [README_FR.md](../README_FR.md) | Version française du README |
| [API_REFERENCES.md](API_REFERENCES.md) | MCP tool examples, REST HTTP API (14 data endpoints), integration patterns |
| [ARCHITECTURE.md](ARCHITECTURE.md) | Clean Architecture, T0/T1/T2 memory model, CBA algorithm, causal graph |
| [FEATURES.md](FEATURES.md) | Complete feature catalog |
| [LICENSING.md](LICENSING.md) | Source-available license policy and commercial boundary |
| [agent-integration.md](agent-integration.md) | Autonomous agent installation, policies and lifecycle |
| [MARKET_REFERENCES.md](MARKET_REFERENCES.md) | Published market context and fair-comparison protocol |
| [Benchmark guide](../benchmarks/README.md) | Reproducible quality and performance protocol, provenance, and publication limits |
| [CHANGELOG.md](../CHANGELOG.md) | Full release history and version notes |
| [SKILL.md](../SKILL.md) | Agent guidelines for MCP memory loops |

---

## Key Capabilities

### Memory Storage
- **Triple Representation (T0/T1/T2)**: Verbatim text, structured fingerprint, semantic embedding
- **Automatic Type Detection**: decision, fact, preference, session_note, debug_log
- **Causal Graph Linking**: Auto-detects BECAUSE, TRIGGERED, CONTRADICTS, UPDATES, RESOLVES relations
- **Project-Scoped Storage**: Isolated `.mira/` databases per project with auto-gitignore
- **Independent opt-in sharing**: General preferences and MIRA Soul identity can use a separate user-level store; project memories stay local and existing memories are not migrated
- **Cross-Layer Validation**: T0/T1 coherence checks (entity presence, type/data alignment)
- **Negation Detection**: EN/FR patterns mark extracted fingerprints with `negated` flag
- **Exact Deduplication**: Concurrent stores with the same content and effective identity reuse an active memory and retain each capture’s provenance. See [Features](FEATURES.md).

### Memory Retrieval
- **Context Budget Allocation (CBA)**: Greedy selector with eight core signals, quality/belief calibration, optional diversity, and estimated token costs
- **HNSW Vector Search**: approximate nearest-neighbor retrieval; measured latency depends on index, data, and host
- **Hybrid Search**: Dense + FTS5 lexical fusion via Reciprocal Rank Fusion (RRF)
- **Query Expansion**: Embedding averages for cleaned and keyword-focused query variants; cross-language matching depends on the configured model
- **Search-Time Clustering**: Real-time deduplication of near-duplicate results
- **Heuristic Reranker**: Lightweight lexical reranking for precision boost
- **Dynamic Budget Adjustment**: Queries with fewer than five whitespace-delimited words use 80% of the configured budget
- **Multi-Turn Session Injection**: `session_id` boost recalls memories selected in previous turns
- **Composable Query Intent**: deterministic negation, cause, comparison, obligation, decision, identity, and temporal facets guide query expansion
- **Need-aware Causal Recall**: structured memory fields adjust ranking; directed causal expansion is bounded to three levels and 24 additional candidates
- **Historical Recall**: optional RFC3339 `at` selects the validity view for a past point in time

### Operations & Observability
- **14 MCP Tools**: store, ingest, recall, load, update, search, consolidate,
  causal_chain, timeline, status, health, archive, clear_memory, and compress
- **Built-in identity tools**: 8 `soul_*` tools; `mcp.tool_profile: full` advertises all 22 tools by default, while `minimal` advertises the 14 `mira_*` tools
- **REST HTTP API**: Optional HTTP server on `:8080` — 14 `/api/v1` data endpoints plus public `GET /openapi.json`, with optional Bearer token auth and graceful shutdown
- **Prometheus Metrics**: `/metrics`, `/health`, `/health/live`, `/health/ready` — counters for store/recall/search/embed/errors, gauges for memory/vector counts
- **Webhook delivery infrastructure**: HMAC, circuit breaker and DLQ support exist, but no application events are emitted; see [status](WEBHOOKS.md)
- **Zero-Config Startup**: Runs without `config.yaml` using embedded defaults
- **Network MCP transports**: Server-Sent Events (`transport: sse`) and
  stateless JSON-RPC at `POST /mcp` (`transport: http`) are available in
  addition to stdio
- **cobra CLI**: includes `gc` (preview by default, `--apply` to archive) and transactional `reembed`, alongside server, migration, query, and import/export commands

---

## Quick Links

- **Installation**: See [README.md#installation](../README.md#installation)
- **MCP Tool Reference**: [API_REFERENCES.md#mcp-tools](API_REFERENCES.md#mcp-tools)
- **REST HTTP API Reference**: [API_REFERENCES.md#rest-http-api](API_REFERENCES.md#rest-http-api)
- **Architecture Deep-Dive**: [ARCHITECTURE.md](ARCHITECTURE.md)
- **Feature Matrix**: [FEATURES.md](FEATURES.md)
- **License policy**: [LICENSING.md](LICENSING.md)
- **Changelog**: [CHANGELOG.md](../CHANGELOG.md)

---

*Documentation describes the current source checkout; the latest published core release is v0.9.6.*
*Last updated: 2026-12-11*
