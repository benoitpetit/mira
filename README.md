<div align="center">
  <img src="./assets/mira-logo-readme.svg" alt="MIRA memory core logo" width="360">

# MIRA

  ### Persistent memory for AI coding agents.

  Give Claude Code, Codex, Cursor, Hermes, OpenCode, Pi Agent and other MCP agents
  a shared, project-scoped memory with local storage by default.

  ✓ Local-first · ✓ No API key for default local components · ✓ MCP native · ✓ Token-efficient · ✓ Persistent across models

  [![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat-square&logo=go)](https://golang.org/)
  [![License](https://img.shields.io/badge/License-PolyForm%20Noncommercial-blue?style=flat-square)](LICENSE)
  [![Version](https://img.shields.io/badge/Version-0.9.5-blue?style=flat-square)]()

  [Documentation](docs/INDEX.md) • [Benchmarks](https://mira.devbyben.fr/benchmarks) • [API Reference](docs/API_REFERENCES.md) • [Changelog](CHANGELOG.md) • [Skill](SKILL.md) • [Français](README_FR.md)

</div>

> **Licensing:** MIRA source code is source-available, noncommercial under the [PolyForm
> Noncommercial 1.0.0 license](LICENSE). Commercial use, commercial hosting,
> paid integration, and commercial redistribution require a separate written
> license from Benoît Petit. The project name, logo, and branding are separate;
> see [NOTICE.md](NOTICE.md), [docs/LICENSING.md](docs/LICENSING.md) and
> [BRAND_POLICY.md](BRAND_POLICY.md). This is not an OSI Open Source license.

> **Source and release status:** the version badge and downloadable installer refer
> to the latest published core release, v0.9.5. The checked-out source may contain
> later, unreleased changes; source documentation describes that checkout unless
> it explicitly names a release. No release is implied by those changes.

---

## Table of Contents

- [What is MIRA?](#what-is-mira)
- [How It Works](#how-it-works)
- [3-Level Architecture (T0/T1/T2)](#3-level-architecture-t0t1t2)
- [The CBA Algorithm](#the-cba-algorithm)
- [Enhanced Recall Pipeline](#enhanced-recall-pipeline)
- [Causal Graph](#causal-graph)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [Configuration](#configuration)
- [Data Handling](#data-handling)
- [MCP API](#mcp-api)
- [REST API](#rest-api)
- [Performance](#performance)
- [Technical Architecture](#technical-architecture)
- [Development](#development)
- [Licensing](#licensing)
- [Releases and version history](#releases-and-version-history)

---

## What is MIRA?

**MIRA** gives your AI coding agents persistent memory that survives across sessions, models, and tools. Its default storage and embedding path are local; optional network transports and Ollama extraction follow your configuration.

Claude Code learns your project architecture on Monday. Codex automatically knows your decisions on Tuesday. Cursor remembers your debugging session on Wednesday. **Same memory.**

- ✓ Local-first — default storage and embeddings run on your machine
- ✓ No API key required for the default local configuration
- ✓ MCP native — works with Claude Code, Codex, Cursor, Windsurf, Hermes, OpenCode, Pi Agent and more
- ✓ Budget-aware — CBA greedily selects and renders memories within a bounded body budget
- ✓ Persistent across models — switch LLMs without losing context

> **Identity persistence is built in.** MIRA includes `soul_*` tools for capturing continuity, recalling identity context, detecting drift, and handling model changes. They are enabled automatically.

### See the difference

**Without MIRA:**

```
User: "Continue the database migration we discussed last week."
Claude: "I don't have access to that previous conversation..."
```

**With MIRA:**

```
User: "Continue the database migration we discussed last week."
MIRA:
  Project: Acme API
  Decision: Migrate MySQL → PostgreSQL
  Reason: JSONB + existing PostgreSQL infrastructure
  Status: 72% complete
  Last action: PR #381
  Next step: Migrate user_events table
```

### How MIRA works

Instead of simple similarity retrieval, MIRA uses a greedy allocation heuristic to rank useful memories under a bounded rendered-body budget.

Each memory is stored in three forms — full text (T0), structured facts (T1), and a 384-dimensional embedding (T2) — enabling adaptive rendering that adjusts to the available budget.

**Traditional approaches fall short:**

- Simple RAG retrieves by similarity and ignores information density
- Sliding window loses critical information from the beginning
- Static summarization does not adapt to the current query
- Basic vector DB has O(n) complexity with no budget management

**MIRA provides:**

- **Context Budget Allocation (CBA)** — combines eight core scoring signals and a bounded diversity modifier
- **Triple representation (T0/T1/T2)** — adaptive rendering from full text down to a compact summary with a T0 reference
- **Hybrid search** — approximate HNSW vector search + backend-native lexical search, fused with Reciprocal Rank Fusion
- **Causal graph** — automatic detection of cause-effect relationships between memories
- **Clean architecture** — hexagonal, fully tested, extensible

---

## How It Works

### Storage

```
Text input  →  T1/T2 extraction  →  SQLite (T0 + T1) + HNSW index (T2)
```

When a memory is stored, the native extractor produces:

- **T1** — a structured JSON fingerprint (~15% of T0's estimated token cost)
- **T2** — a 384-dimensional embedding for semantic search

Both are derived atomically and stored alongside the original verbatim (T0).

### Recall

```
Query  →  Embed  →  HNSW top-200 (+ SQL lexical)  →  RRF fusion  →  CBA scoring  →  Greedy selection
```

The CBA selector greedily chooses the candidate with the best current score per estimated budget cost, then uses its richest representation that fits the remaining budget. Costs use a local estimate, not a model-specific tokenizer, and this heuristic does not guarantee a globally optimal selection.

### CBA Composite Score

**S(m | S) = ρ × δ × η × q × β × (1−σ(S)) × τ(S) × χ(S) × υ(S)**

| Symbol | Dimension | Formula |
|--------|-----------|---------|
| ρ | Semantic relevance | cos(embedding_m, query) |
| δ | Information density | sigmoid(facts / √stored content-size estimate) |
| η | Temporal weight | exp(−λ × age) |
| q | Quality envelope | extraction confidence × validation freshness × active lifecycle |
| β | Belief calibration | bounded local calibration in [0.75, 1.2] |
| σ | Max overlap | max similarity with already-selected memories |
| τ | Session boost | Configured boost for active/previous session context |
| χ | Causal relation factor | preserves and weights reliable causal neighbours |
| υ | Diversity modifier | optional boost for newly covered subjects |

The eight core signals are ρ, δ, η, q, β, σ, τ and χ. `υ` is an optional
diversity modifier. Relevance contributes once as a score signal. The adaptive
eligibility filter is based on extraction confidence, not a second cosine
threshold. Marginal scores are recomputed against already selected memories,
and non-active lifecycle rows are excluded. The heuristic does not guarantee
globally optimal information per budget unit.

---

## 3-Level Architecture (T0/T1/T2)

The human brain does not record everything with the same fidelity. MIRA mimics this hierarchy.

### T0 — Verbatim (Episodic Memory)

The complete original text, stored as UTF-8 (max 64 KB). Used when the budget allows full context.

- **Storage:** full UTF-8 text
- **Cost:** ~200 estimated tokens

### T1 — Fingerprint (Semantic Memory)

A structured canonical JSON with extracted facts, entities, decisions, and relationships.

```json
{
  "type": "decision",
  "decision": "PostgreSQL Migration",
  "rejected": ["MySQL", "MongoDB"],
  "reason": ["ACID robustness", "team expertise"],
  "assignee": "Jean",
  "deadline": "Sprint 5",
  "validated_by": "Sophie (PO)"
}
```

- **Storage:** canonical JSON
- **Cost:** ~30 estimated tokens (about 15% of T0)

### T2 — Embedding (Search Index)

A 384-dimensional float32 vector used exclusively for HNSW similarity search. Never rendered into the context.

- **Storage:** float32[384]
- **Cost:** 0 tokens (search only)

### Memory Types and Decay

| Type | λ (day⁻¹) | Half-life | Archive eligibility | Usage |
|------|-----------|-----------|---------------------|-------|
| `decision` | 0.001 | ~693 days | No | Architectural decisions |
| `fact` | 0.005 | ~139 days | No | Knowledge, facts |
| `preference` | 0.01 | ~69 days | No | User preferences |
| `session_note` | 0.1 | ~7 days | Explicit archive after 30 days by default | Session notes |
| `debug_log` | 0.5 | ~1.4 days | Explicit archive after 7 days by default | Debug logs |

---

## The CBA Algorithm

### Greedy algorithm

```
INPUT:  Query q, Budget B (estimated tokens), Wing w, Room r
OUTPUT: List of memories with render mode

1. EMBEDDING
   e_q ← Embed(q)  — with LRU cache (1000 entries)

2. VECTOR SEARCH
   C ← HNSW_Search(e_q, N=100, w, r)          // approximate nearest-neighbor candidates
   If HNSW not ready: C ← BruteForce_SQL(... )  // Portable fallback

3. CONFIDENCE FILTER
   C' ← candidates whose extraction confidence meets the adaptive threshold
   If explicitly requested, include lower-confidence candidates

4. INITIAL SCORING
   For each c ∈ C':
      c.score ← ρ(c) × δ_sigmoid(c) × η_recency(c) × q(c) × β(c)

5. GREEDY SELECTION with current marginal scores
   S ← ∅, used ← 0, remaining ← C'

   While remaining ≠ ∅ and used < B:
      Recompute each candidate's score against S:
        overlap ← max cosine with S
        causal ← confirmed relation factor against S
        session ← current/previous session factor
        diversity ← newly covered subject factor
      For each c, choose its richest available representation that fits B − used
      cost(c) ← estimated budget cost of that rendered body
      c ← highest current score / cost(c) (UUID breaks ties)
      If no representation fits: remove c from remaining; continue
      Add c and body to S; used ← used + cost(c)
      Remove c from remaining

6. RETURN S in greedy selection order
```

Each rendered body costs `ceil(max(1.3 × whitespace_words, Unicode_characters / 3.5))`.
Queries with fewer than five whitespace-delimited words use 80% of the selected
budget. Transport framing is excluded. This is a planning estimate, not an
exact count from the agent's tokenizer. The greedy heuristic does not guarantee
a global optimum and can return no memories when no candidate passes the
configured quality threshold.

### Adaptive Render Modes

| Available representations | Selection rule | Content |
|-------------------------|-----------------|---------|
| Verbatim, compressed summary, fingerprint, header | Use the richest representation that fits; candidate choice compares score per estimated cost | Full text or progressively shorter structured context |
| Header | Includes a short summary when available, followed by the T0 reference | Brief context plus a path to load the source |

---

## Enhanced Recall Pipeline

```
Query → Intent facets → Intent-aware expansion → Dense (HNSW) + Lexical (SQL) → RRF → Clustering → Confidence filter → Need-aware CBA → Adaptive rendering
```

### 1. Query Expansion

MIRA deterministically classifies independent facets such as negation, cause,
comparison, obligation, decision, identity, and time. It generates cleaned and
keyword-focused variants and averages their embeddings. Negated queries keep
their original wording; other variants are retained only when they preserve
the detected facets. Cross-language retrieval depends on the configured
embedding model and is not guaranteed.

### 2. Hybrid Search (Dense + Lexical)

- **Dense:** approximate nearest-neighbor vector search with HNSW
- **Lexical:** SQLite FTS5 or PostgreSQL GIN-backed simple text search
- **Fusion:** Reciprocal Rank Fusion (`k=60`) merges both rankings into a single candidate list

### 3. Search-Time Clustering

Candidates are grouped by cosine similarity ≥ 0.88. Clusters retain up to two representatives, preventing redundant memories from dominating the budget while preserving useful alternatives.

### 4. Tag-Based Retrieval

The `memory_tags` table indexes extracted entities, subjects, and keywords. Candidates matching query tags receive a small additive relevance boost.

### 5. Adaptive Extraction-Confidence Threshold

The configured method filters on extraction confidence, not semantic relevance:

| Method | Description | Default |
|--------|-------------|---------|
| `iqr` | First quartile of extraction-confidence values | Yes |
| `elbow` | Largest derivative drop | |
| `mean_stddev` | mean − stddev | |

The threshold is clamped between 0.15 (floor) and 0.75 (ceiling). With fewer
than three confidence values, the threshold is 0.3. If all candidates are
filtered, recall can return no memories; `include_low_confidence` is an
explicit exploratory option.

### Need-aware and causal recall

The detected facets guide a bounded score adjustment using structured memory
fields (for example reasons for causal questions, rejected alternatives for
comparisons, and validity dates for temporal questions). This is a ranking
signal, not a hard filter. For causal, decision, and obligation queries, recall
can expand up to three graph levels, with a limit of 24 additional candidates.
Contradictory or contested evidence can be returned with explicit conflict
context; archived and superseded memories remain excluded from ordinary recall.

### 7. Heuristic Reranker (Optional)

A lightweight pure-Go reranker blends semantic and lexical signals:

- Jaccard-like token overlap
- Exact phrase presence bonus
- Length balance preference

Blend: `0.7 × semantic + 0.3 × rerank`

### 8. Fallback Vector Store

If HNSW is not ready (e.g., rebuilding from scratch), a transparent fallback wrapper routes vector searches through an exhaustive scan of the configured SQL repository (SQLite or PostgreSQL). Windows uses this scan because HNSW is unavailable there. Recall remains available, with cost that grows with the number of memories.

### 9. Context Compression

Rule-based context compression for `session_note` verbatims. Summarised text is stored alongside the original and surfaced by the recall engine when the token budget is too tight for full verbatim.

- **No LLM required** — deterministic, instant compression
- **Auto-compress** at store time (async, non-fatal) or on-demand via `mira_compress`
- **Configurable** — set `min_tokens` threshold to skip short notes

```yaml
compression:
  auto_compress: false   # Auto-compress at store time
  min_tokens: 100        # Minimum token count to qualify
```

---

## Causal Graph

### Supported Relations

| Relation | Meaning | Triggered by |
|----------|---------|--------------|
| `BECAUSE` | B explains why A | "because", "since", "due to" |
| `TRIGGERED` | B triggered A | "following", "after", "in response to" |
| `CONTRADICTS` | A and B are incompatible | "contradicts", "however" |
| `UPDATES` | B replaces A | "updates", "replaces" |
| `RESOLVES` | B fixes problem A | "resolves", "solves", "fixes" |

### Automatic Detection

```go
causalPatterns := map[RelationType]*regexp.Regexp{
    RelTriggered:   regexp.MustCompile(`(?i)(?:following|after|in response to)`),
    RelBecause:     regexp.MustCompile(`(?i)(?:because|since|due to|in reason of)`),
    RelContradicts: regexp.MustCompile(`(?i)(?:contradicts|in contradiction|however)`),
    RelUpdates:     regexp.MustCompile(`(?i)(?:updates|replaces)`),
    RelResolves:    regexp.MustCompile(`(?i)(?:resolves|solves|fixes)`),
}
```

### Ask MIRA "Why?"

The causal graph is more than an internal optimization — it's a feature you can use directly. Ask MIRA why something was decided, and it traces the full reasoning chain.

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "Why are we using PostgreSQL?",
    "wing": "backend-team"
  }
}
```

**Response:**

```
=== MIRA CONTEXT ===

PostgreSQL
   ↓
Decision #421
   ↓
Chosen because:
   ├─ JSONB support
   ├─ existing infrastructure
   └─ migration from MySQL completed

Decision made: 2026-02-13

Related:
   PR #182
   ADR-004
```

You can also trace the full causal chain:

```json
{
  "tool": "mira_causal_chain",
  "arguments": {
    "id": "T0:uuid-of-the-decision",
    "max_depth": 3,
    "include_consequences": true
  }
}
```

This reveals not just **what** was decided, but **why** — and what it **led to**.

---

## Installation

### Prerequisites

- Go 1.25+ (if building from source)
- CGO C toolchain and OpenSSL development headers (`libssl-dev` on Debian/Ubuntu)
- SQLite is bundled through SQLCipher; no system SQLite package is required
- ~100 MB disk space for the embedding model

### From Source

```bash
git clone https://github.com/benoitpetit/mira.git
cd mira
go build -tags fts5 -o mira ./cmd/mira
./mira --version
```

### Via Go Install

```bash
go install github.com/benoitpetit/mira/cmd/mira@latest
```

### Easy Install

```bash
# Linux/macOS
curl -fsSL https://mira.devbyben.fr/install | bash

# Windows PowerShell
irm https://mira.devbyben.fr/install.ps1 | iex
```

### Binary Releases

Download pre-compiled binaries from the [Releases](https://github.com/benoitpetit/mira/releases) page:

Already using MIRA? On v0.9.2 or later, run `mira update`; older versions can use the [Linux/macOS installer](https://mira.devbyben.fr/install) or [Windows installer](https://mira.devbyben.fr/install.ps1).

```bash
# Linux/macOS
tar -xzf mira-linux-amd64.tar.gz
sudo mv mira /usr/local/bin/
mira --version

# Windows
unzip mira-windows-amd64.exe.zip
.\mira.exe --version
```

---

## Quick Start

### 1. Initialize

```bash
# Choose only the flags the user has approved; no flag means both stay private:
./mira init
# Or add --share-preferences, --share-soul, or both after separate confirmation.

# Verify the local database, embeddings and effective configuration
./mira --config .mira/config.yaml doctor

# Recommended: install MIRA autonomously in the detected agent. This registers
# MCP, managed instructions, recall injection and prudent automatic capture.
./mira agent install --client auto --scope project --policy standard --wing auto
./mira agent doctor

# Or choose a supported agent explicitly. `agent status` shows whether recall
# and capture are hook-driven, skill-guided, or unavailable for that client.
./mira agent install --client opencode --scope project --policy standard --wing auto
./mira agent install --client pi --scope project --policy standard --wing auto
./mira agent install --client hermes --scope project --policy standard --wing auto

# Low-level compatibility setup remains available:
./mira setup --client codex
./mira setup --client claude-code --scope local
./mira setup --client codex --automatic-memory --memory-wing api
./mira setup --client claude-code --automatic-memory --memory-wing api
./mira setup --client windsurf --automatic-memory --memory-wing api
# Capture completed replies too, when supported (explicit opt-in)
./mira setup --client codex --automatic-memory --include-assistant --memory-wing api
./mira setup --client claude-code --automatic-memory --include-assistant --memory-wing api
./mira setup --client windsurf --automatic-memory --include-assistant --memory-wing api
./mira setup --client cursor
./mira setup --client windsurf
./mira setup --client claude-desktop
```

Project memories always remain in the project-local database. General user
preferences and MIRA Soul identity can be shared independently between opted-in
projects; both options are private by default. Sharing uses a separate
user-level store and does not migrate existing memories. See
[agent integration](docs/agent-integration.md#installation).

### 2. Start the MCP Server

```bash
# Stdio mode — proxies through one project-local daemon for all clients
./mira --config .mira/config.yaml start

# Manage the shared database, embedder, and index owner
./mira --config .mira/config.yaml daemon start
./mira --config .mira/config.yaml daemon status
./mira --config .mira/config.yaml daemon stop

# Optional direct stdio mode (requires the daemon to be stopped)
./mira --config .mira/config.yaml server --standalone

# With a custom config file
./mira --config ./config.yaml server

# With a custom storage path (also: MIRA_DATA_PATH env var)
./mira --storage-path /data/mira server

# Network MCP transports: SSE or stateless JSON-RPC HTTP
./mira server --transport sse --mcp-addr localhost:3001
./mira server --transport http --mcp-addr localhost:3001 # POST requests to /mcp

# Enable the optional REST API
./mira server --with-api --api-addr :8080 --api-token my-secret

# Prometheus metrics (default: 127.0.0.1:9090)
./mira server --prometheus-addr 127.0.0.1:9091

# Disable Prometheus metrics
./mira server --no-metrics

# Ollama-backed extraction (requires a running Ollama instance)
./mira server --with-llm --llm-endpoint http://localhost:11434
```

### 3. Utility Commands

```bash
# Run database migrations and exit
./mira migrate

# System health check (human-readable or JSON)
./mira doctor
./mira doctor --json

# System status (for scripting/monitoring)
./mira status
./mira status --json

# One-shot recall from CLI
./mira query --query "Why did we choose PostgreSQL?" --wing backend-team
./mira query -q "API decisions" --json

# Store a single memory from CLI
./mira store --content "PostgreSQL chosen for primary DB" --wing backend-team --type decision

# Keep a historical fact without recalling it after its validity ends
./mira store --content "MySQL was the primary DB" --wing backend-team --type fact --valid-until 2026-04-14T23:59:59Z

# Delete a memory by UUID
./mira delete 5a159ddf-bc11-46a6-8a0d-f39f25853cb4

# Export memories to JSON (round-trippable with mira import)
./mira export --wing backend-team --output memories.json

# Export a human-readable Markdown snapshot (also importable)
./mira export --wing backend-team --format markdown --output memories.md

# Export a Mem0 V3 list-compatible JSON envelope
./mira export --wing backend-team --format mem0 --output memories.mem0.json

# Import memories from JSON or MIRA Markdown (validate first with --dry-run)
./mira import --file memories.json
./mira import --file memories.md
./mira import --file memories.json --dry-run

# Optimize a chat history file to fit a token budget (no LLM calls)
./mira optimize --file history.json --budget 2000
./mira optimize --file history.json --stats-only

# Update MIRA to the latest GitHub release (verifies SHA256SUMS, restarts the daemon)
./mira update
./mira update --check
./mira update --version 0.9.2

# Measure evidence coverage retained after compression (JSON array of strings)
./mira optimize --file history.json --assertions expected-evidence.json --stats-only

# Extract memories from an exported JSON conversation (preview first)
./mira ingest --file conversation.json --wing api --dry-run
./mira ingest --file conversation.json --wing api --include-assistant

# Receive live JSON Lines events from a local hook/exporter
conversation-hook --jsonl | ./mira ingest --stream --wing api

# Consume Cursor CLI structured events (assistant output requires opt-in)
cursor-agent --output-format stream-json "Summarize the database decision" | \
  ./mira ingest --stream --wing api --include-assistant

# Config validation and inspection
./mira config validate
./mira config show
./mira config show --json
```

### 4. Export & Import

JSON, Markdown and Mem0 export/import transfer memory content and selected metadata; they are not full database backups. For complete restoration—including SQL state, vectors and models—use the consistent SQL-aware backup and restore scripts below.

#### Export

```bash
# Export all memories
./mira export --output memories.json

# Export specific wing only
./mira export --wing backend-team --output backend-memories.json

# Limit the export size
./mira export --wing backend-team --limit 500 --output recent-memories.json

# Export a portable, human-readable snapshot
./mira export --wing backend-team --format markdown --output backend-memories.md
```

#### Import

```bash
# Import with validation (dry-run first)
./mira import --file memories.json --dry-run

# Import for real
./mira import --file memories.json

# Restore an exported MIRA Markdown snapshot
./mira import --file backend-memories.md --format markdown

# Import a Mem0 V3 list response or an array of Mem0 records
./mira import --file memories.mem0.json --format mem0

# Import with wing remapping
./mira import --file old-project.json --wing new-project
```

#### Backup & Restore

```bash
# Consistent project-local backup (SQLite online backup + vectors + models)
bash scripts/backup-mira.sh .mira .mira.backup.$(date +%Y%m%d-%H%M%S)

# Restore (refuses to overwrite an existing target unless --force is explicit)
bash scripts/restore-mira.sh .mira.backup.20260901 .mira --force

# Rebuild the derived HNSW index from the authoritative SQL embeddings
# (use the same configuration as the server/daemon)
mira reindex

# Migrate every embedding atomically to the configured model (backup first)
mira reembed --yes
```

If consolidation reports that SQL committed but index rebuilding failed, the
synthesis and superseded sources remain committed. Run `mira reindex` with the
same configuration to repair search; rerunning consolidation alone may do
nothing and does not guarantee index repair.

If a local daemon is running, it must have loaded the same configured model,
hash, and dimension as the CLI. Restart it after changing the embedding
configuration, then run `mira reembed --yes`.

Changing the configured model does not change database vectors until the
transactional re-embedding succeeds. If it fails before promotion, restore the
previous model configuration and restart MIRA before using recall; the old
vectors remain authoritative.

MiniLM stays the default local model. Select another local Cybertron model by
changing `embeddings.current_model`. For a local or remote service implementing
the OpenAI embeddings API, set `embeddings.provider` to `openai-compatible`,
configure `embeddings.endpoint` and `embeddings.current_model`, and set the
environment variable named by `embeddings.api_key_env` when authentication is
required. Set `embeddings.dimension` to the vector size returned by that model.
For `text-embedding-3-*`, MIRA requests the configured output dimension. Memory
text and search queries are sent to the configured endpoint when this provider
is selected. Changing model or provider requires `mira reembed --yes`.
An external endpoint is not automatically faster; latency and throughput depend
on its hardware and network, and remote use can incur provider charges.

Example for an OpenAI-compatible service:

```yaml
embeddings:
  provider: "openai-compatible"
  current_model: "text-embedding-3-small"
  endpoint: "https://api.openai.com/v1"
  api_key_env: "OPENAI_API_KEY"
  dimension: 384
```

> **Your AI memory belongs to you.** No lock-in, no cloud dependency. Export, backup, or migrate at any time.

### 4. Use MCP Tools

#### Store a Memory

```json
{
  "tool": "mira_store",
  "arguments": {
    "content": "We decided to migrate to PostgreSQL for v2. Rejected: MySQL (not ACID), MongoDB (not relational). Reason: ACID and team expertise. Approved by CTO. Assigned to Jean.",
    "wing": "backend-team",
    "room": "database-migration"
  }
}
```

#### Retrieve Context

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "Why did we choose PostgreSQL?",
    "budget": 2000,
    "wing": "backend-team"
  }
}
```

**Response:**

```
=== MIRA CONTEXT ===
Query: Why did we choose PostgreSQL? | Budget: 2000
Wing: backend-team

--- [1] FINGERPRINT (45 estimated tokens) ---
Decision: PostgreSQL Migration
Rejected: MySQL, MongoDB
Reason: ACID, team expertise
Approved by: CTO
Assigned: Jean

--- [2] VERBATIM (120 estimated tokens) ---
We decided to migrate to PostgreSQL for v2...

=== Total: 165/2000 estimated tokens (8.3%) ===
```

#### Causal Chain

```json
{
  "tool": "mira_causal_chain",
  "arguments": {
    "id": "uuid-of-the-decision",
    "max_depth": 3,
    "include_consequences": true
  }
}
```

---

## Configuration

### config.yaml

```yaml
# system.version is set from the core build version at runtime.

storage:
  path: ".mira"
  sqlite:
    journal_mode: WAL
    synchronous: NORMAL
    cache_size: -64000
    mmap_size: 268435456
    temp_store: MEMORY
    encryption_key: "" # Prefer MIRA_SQLITE_KEY; never commit a real key

embeddings:
  provider: "cybertron" # cybertron (local) or openai-compatible (local/remote HTTP API)
  current_model: "sentence-transformers/all-MiniLM-L6-v2"
  model_hash: "e9e2c8815f70dad4"
  dimension: 384
  batch_size: 32
  cache_size: 1000
  # Optional OpenAI-compatible provider settings; keep API keys in environment variables.
  # endpoint: "https://api.openai.com/v1"
  # api_key_env: "OPENAI_API_KEY"
  # timeout_seconds: 30

hnsw:
  M: 32
  Ml: 0.25
  seed: 42
  ef_construction: 0   # inactive — not supported by underlying library
  ef_search: 100
  encryption_key: ""  # Optional; otherwise vectors.bin is not encrypted

allocator:
  default_budget: 4000
  max_candidates: 100
  early_pruning_threshold: 0.6 # Deprecated compatibility field; recall uses extraction confidence
  session_window_seconds: 7200
  session_boost_beta: 0.2
  session_boost_max: 1.2
  causal_penalty_alpha: 0.15
  density_sigmoid:
    k: 2.0
    mu: 0.3

decay_rates:
  decision: 0.001
  fact: 0.005
  preference: 0.01
  session_note: 0.1
  debug_log: 0.5

archive_thresholds:
  session_note: 30
  debug_log: 7

overlap_cache:
  ttl_days: 30
  max_entries: 1000000

extraction:
  min_entity_length: 2
  causal_lookback: 50
  causal_max_days: 30

recall:
  adaptive_threshold_method: "iqr"
  adaptive_threshold_floor: 0.15
  adaptive_threshold_ceiling: 0.75
  enable_fts5: true
  fts5_limit: 200
  rrf_k: 60
  query_expansion:
    enabled: true
    num_variants: 3
    temperature: 0.3
  search_time_clustering:
    enabled: true
    similarity_threshold: 0.88
  reranker:
    enabled: false
    top_k: 30

# Built-in identity memory (enabled automatically)
agent_memory:
  enabled: true

mcp:
  name: "mira"
  # mcp.version is set from the core build version at runtime.
  transport: "stdio"   # "stdio", "sse", or stateless "http" at /mcp
  tool_profile: "full" # "full" advertises mira_* + soul_*; "minimal" advertises mira_* only
  address: "localhost:3001"
  auth_token: ""         # required for HTTP/SSE when address is not loopback
  timeout_seconds: 30

# Optional REST HTTP API
api:
  enabled: false
  address: ":8080"
  auth_token: ""
  read_timeout_seconds: 30
  write_timeout_seconds: 30

# Prometheus metrics
metrics:
  enabled: true
  prometheus_addr: "127.0.0.1:9090"
  report_interval_seconds: 60

# Webhook notifications
webhooks:
  enabled: false
  workers: 3
  queue_size: 1000
  timeout_seconds: 30
  endpoints: []
```

Set `MIRA_SQLITE_KEY` to encrypt the SQLite database with SQLCipher. The key
is applied before WAL is enabled, so a newly created database is encrypted from
its first page. Set `MIRA_HNSW_KEY` or `hnsw.encryption_key` to encrypt the
separate HNSW index. Encryption is opt-in: without these keys the database and
vector index are not encrypted. Keep keys outside the configuration file.

---

## Data Handling

MIRA stores memories locally by default and uses a local embedding model by default. Network MCP transports and optional Ollama-based extraction can send requests to configured endpoints. Review those endpoints and your deployment before storing sensitive data. MIRA does not currently enforce the `privacy.local_only`, `memory.allowed`/`forbidden`, or per-type retention settings shown in older examples.

### Data handling

The default embedding and native extraction paths run locally. If Ollama
extraction or network MCP is enabled, requests use the configured endpoint.
The shared memory-store use case redacts recognized secret patterns for hook,
MCP, REST, and CLI writes. Redaction is pattern-based rather than a complete
secret classifier, so review sensitive content before storing it.

`mira_archive` explicitly archives eligible old session notes and debug logs
using configured age thresholds. It is not a background retention scheduler;
archived records remain stored and available in timeline history, while active
recall excludes them. Use `mira_clear_memory` for permanent deletion.

`mira gc` previews eligible records by default. Pass `--apply` to archive them;
archived rows remain stored and can be restored.

### When to use each type

Choose the right memory type based on what you're storing:

| Type | Use when | Example |
|------|----------|---------|
| `decision` | You made a choice that affects the project | "We chose PostgreSQL over MySQL for ACID support" |
| `fact` | You discovered objective information | "API rate limit is 1000 req/min" |
| `preference` | The user expressed a subjective choice | "User prefers 4-space indentation" |
| `session_note` | Summarizing work done in a session | "Refactored auth middleware, updated tests" |
| `debug_log` | You fixed a bug or found a root cause | "Race condition in webhook manager, added mutex" |

> **Tip:** If unsure, omit the `type` — MIRA auto-detects it from content.

---

## MCP API

### Available Tools

| Tool | Description |
|------|-------------|
| `mira_store` | Store a memory with T0/T1/T2 extraction |
| `mira_ingest` | Extract history memories from structured conversation messages |
| `mira_recall` | Retrieve a heuristically selected context within a bounded rendered-body budget |
| `mira_load` | Load the full verbatim by UUID |
| `mira_causal_chain` | Trace causal chain from a memory |
| `mira_status` | System statistics and health |
| `mira_health` | Quick JSON health check |
| `mira_timeline` | Chronological memory reconstruction |
| `mira_archive` | Explicitly archive eligible old memories; archived records remain stored |
| `mira_clear_memory` | Permanently delete memories (global or room-scoped) |
| `mira_compress` | Run rule-based context compression on session_notes |
| `mira_update` | Update memory content and regenerate derived data |
| `mira_search` | Run semantic search without CBA allocation |
| `mira_consolidate` | Merge redundant session notes |

### Built-in identity tools

Agent identity and continuity are part of MIRA's core MCP surface. These tools
share the MIRA database, recall pipeline and token budget; they are available
automatically under the `soul_*` prefix.

The default `mcp.tool_profile: full` advertises all 14 `mira_*` and 8 `soul_*`
tools. Set it to `minimal` to advertise only the 14 `mira_*` tools; the
built-in identity service remains available in the server.

| Tool | Description | Main arguments |
|------|-------------|----------------|
| `soul_capture` | Capture and version identity from a conversation | `agent_id`, `conversation`, `model_id`, `session_id`, `behavioral_metrics` |
| `soul_recall` | Compose identity context and relevant MIRA memories within one budget | `agent_id`, `context`, `budget` |
| `soul_drift` | Measure changes across immutable identity versions | `agent_id`, `window` |
| `soul_swap` | Record a model change and reinforce continuity | `agent_id`, `from_model`, `to_model` |
| `soul_status` | Return the current identity snapshot | `agent_id` |
| `soul_history` | List immutable identity versions | `agent_id`, `limit` |
| `soul_update` | Apply a natural-language identity directive | `agent_id`, `directive`, `reason` |
| `soul_patch` | Apply explicit bounded identity fields | `agent_id`, identity fields, `reason` |

Example of a model transition:

```json
{
  "tool": "soul_swap",
  "arguments": {
    "agent_id": "coding-agent",
    "from_model": "model-a",
    "to_model": "model-b"
  }
}
```

### Fallback Wings

When recalling from a specific wing yields no results, `mira_recall` supports comma-separated fallback wings:

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "database migration strategy",
    "budget": 2000,
    "wing": "backend-team",
    "fallback_wings": "platform-team,dba-team"
  }
}
```

### Project and global memory

Use a project name as the `wing` for project-specific memories. Shared preferences
and conventions belong in the reserved `general` wing. When `kind` is omitted,
recall also searches that wing for `user` and `identity` memories, reserving 20%
of the effective estimated-token budget for them. Unused reserved budget remains
available to the other results. Other `general` memories remain subject to
`include_global` fallback behavior:

```bash
# Store a shared preference
./mira store --content "User prefers French" --global --type preference

# Search the project first, then the shared general wing
./mira query -q "preferred language" --wing api --include-global
```

The MCP and REST `mira_recall` requests also accept `include_global: true`.

### Memory kinds

`type` is the technical classification inferred by MIRA (`fact`, `decision`,
`preference`, …). `kind` is the business role of the memory: `identity`,
`user`, `project`, `task`, `knowledge`, or `history`. Use it to retrieve only
the role relevant to an agent step:

```bash
./mira store --content "The user prefers concise French answers" --global --type preference --kind user
./mira query -q "response style" --wing api --include-global --kind user
```

If omitted, MIRA assigns a sensible kind from the detected type. The same
`kind` field is supported by `mira_store`, `mira_recall`, REST search/recall,
and the JSON, Markdown, and Mem0 export/import formats.

### Multilingual Search

`mira_recall` can match paraphrases through embeddings and lexical retrieval.
The default `all-MiniLM-L6-v2` model is English-focused; cross-language results
depend on the configured embedding model and are not guaranteed. Multilingual
E5 is configurable, but French and code quality have not been measured here.
The broader fallback search does not translate the query.

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "règles de langue français anglais",
    "budget": 2000,
    "wing": "general"
  }
}
```

See [API_REFERENCES.md](docs/API_REFERENCES.md) for the full reference.

### Health Endpoints

When metrics are enabled, MIRA exposes health endpoints:

```bash
curl http://localhost:9090/health        # Full check (DB, Vector Store, Embedder)
curl http://localhost:9090/health/live   # Liveness probe (Kubernetes)
curl http://localhost:9090/health/ready  # Readiness probe (Kubernetes)
curl http://localhost:9090/metrics       # Prometheus metrics
```

---

## REST API

MIRA ships an optional REST HTTP API for scripting, dashboards, or non-MCP integrations. Disabled by default.

### Local Memory Explorer

Open [http://127.0.0.1:8080/](http://127.0.0.1:8080/) to browse memory statistics, semantic search results, the timeline, and causal context with **Why this memory?**.

```bash
./mira server --transport sse --with-api --api-addr 127.0.0.1:8080
```

When REST bearer authentication is enabled, enter the same token in the explorer's **API token** field. The token is kept in browser session storage and attached only to API requests.

### Enable

```bash
# Via CLI flag
./mira server --with-api --api-addr :8080 --api-token my-secret

# Via config.yaml
api:
  enabled: true
  address: ":8080"
  auth_token: "my-secret"
```

### Authentication

When `auth_token` is set, requests to `/api/v1` data endpoints must carry:

```
Authorization: Bearer my-secret
```

The `/openapi.json` endpoint and dashboard shell/assets are public; all `/api/v1` data endpoints remain protected by the configured shared bearer token. This is endpoint authentication, not per-user or per-wing authorization.

### Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/api/v1/memories` | Store a memory |
| `POST` | `/api/v1/memories/ingest` | Extract history memories from a structured conversation |
| `GET` | `/api/v1/memories/{id}` | Load full verbatim by UUID |
| `PUT` | `/api/v1/memories/{id}` | Update memory content |
| `DELETE` | `/api/v1/memories/{id}` | Delete a single memory |
| `POST` | `/api/v1/memories/recall` | Recall context (full CBA pipeline) |
| `POST` | `/api/v1/memories/search` | Semantic vector search |
| `POST` | `/api/v1/memories/consolidate` | Consolidate redundant memories |
| `POST` | `/api/v1/memories/revoke-consolidation` | Revert a synthesis to its source memories |
| `DELETE` | `/api/v1/memories` | Clear memories (global or scoped) |
| `GET` | `/api/v1/timeline` | Chronological memory timeline |
| `POST` | `/api/v1/archive` | Archive old memories |
| `GET` | `/api/v1/causal/{id}` | Causal chain for a memory |
| `GET` | `/api/v1/status` | System status (JSON) |
| `GET` | `/openapi.json` | OpenAPI 3.1 specification |

### Quick Examples

```bash
# Store a memory
curl -s -X POST http://localhost:8080/api/v1/memories \
  -H "Authorization: Bearer my-secret" \
  -H "Content-Type: application/json" \
  -d '{"content":"We chose PostgreSQL for v2","wing":"backend","type":"decision"}'

# Recall context
curl -s -X POST http://localhost:8080/api/v1/memories/recall \
  -H "Authorization: Bearer my-secret" \
  -H "Content-Type: application/json" \
  -d '{"query":"Why PostgreSQL?","budget":2000,"wing":"backend"}'

# Ingest selected conversation messages (use dry_run first to preview)
curl -s -X POST http://localhost:8080/api/v1/memories/ingest \
  -H "Authorization: Bearer my-secret" \
  -H "Content-Type: application/json" \
  -d '{"wing":"backend","messages":[{"role":"user","content":"We chose PostgreSQL for v2 because of JSONB support."}]}'

# Get OpenAPI spec (no auth required)
curl -s http://localhost:8080/openapi.json | jq .info
```

See [docs/API_REFERENCES.md](docs/API_REFERENCES.md) for full request/response schemas.

---

## Performance

### Algorithmic Complexity

| Operation | Complexity | Notes |
|-----------|------------|-------|
| Store T0, T1, T2 | O(1) | Atomic insertion |
| Vector search | Approximate nearest-neighbor search | HNSW ANN; latency depends on index, data, and host |
| CBA allocation | Greedy score-per-estimated-cost heuristic | No asymptotic or global-optimum guarantee is claimed |
| Causal graph BFS | O(V+E) | V = nodes, E = edges |

### Benchmarking

MIRA 0.9.1's LoCoMo retrieval report records 29.9% recall@10 (0.298752037) over 1,976 queries, with 0 warmups and 1 repetition. This is retrieval recall, not answer quality. See the [versioned report](https://mira.devbyben.fr/benchmarks/locomo#core-0.9.1). Other official v0.9.1 release reports are on the [MIRA benchmarks page](https://mira.devbyben.fr/benchmarks). SQLite and PostgreSQL pgvector results are separate and describe one run on one machine; they do not predict every workload. `make bench-locomo` remains a local CBA selector microbenchmark; despite its name, it does not run the LoCoMo dataset or measure full recall.

The reproducible public protocol separates recall quality from component and
application latency. It records raw samples and host, model, backend, dataset,
and source provenance. Its synthetic fixture checks behavior and regressions;
it does not measure general agent response quality. Single-observation setup
timings are not percentile estimates. See
[`benchmarks/README.md`](benchmarks/README.md) for setup, commands, validation,
and publication requirements. SQLite and PostgreSQL pgvector are measured in
separate backend-specific reports.

### Optimizations in v0.3.3

- **Query Expansion** — averages embeddings for cleaned and keyword-focused query variants; cross-language matching depends on the configured model
- **SQL Lexical Search** — SQLite FTS5 or PostgreSQL GIN-backed simple text search
- **RRF Hybrid Fusion** — Reciprocal Rank Fusion (`k=60`) combining HNSW and SQL lexical search
- **Search-Time Clustering** — real-time deduplication at cosine similarity ≥ 0.88
- **Tag-Based Retrieval** — `memory_tags` table with automatic tag boosting in CBA
- **Heuristic Reranker** — optional lightweight lexical reranker
- **Adaptive Threshold Methods** — dynamic pruning with `iqr`, `elbow`, `mean_stddev`
- **Fallback Vector Store** — transparent HNSW → portable SQL brute-force fallback
- **Persistent Session Cache** — selected memory IDs survive process restarts with TTL cleanup
- **Re-embedding** — `mira reembed` updates SQLite or PostgreSQL embeddings transactionally before rebuilding HNSW
- **Clear Memory Tool** — `mira_clear_memory` for global or room-scoped deletion
- **Causal Chain T0 Resolution** — `mira_causal_chain` resolves `T0:` verbatim references
- **ID Visibility in Outputs** — `mira_recall` and `mira_timeline` include memory IDs

### Optimizations in v0.3.1

- **Lazy Evaluation** — overlap calculation only for promising candidates
- **LRU Cache** — 1000 entries for query embeddings
- **HNSW Persistence** — fast index reload on restart
- **SQLite WAL Mode** — concurrent read/write performance
- **Adaptive Threshold** — filters low extraction-confidence candidates; it is not a small-corpus relevance floor
- **Default Room Mapping** — auto-assigns standard rooms based on memory type

---

## Technical Architecture

### Hexagonal Architecture (Clean Architecture)

**Domain** — enterprise rules, no external dependencies
- `entities`: Verbatim, Fingerprint, Embedding, Candidate
- `valueobjects`: MemoryType, RenderMode, RelationType

**Use Cases** — application rules, depends only on Domain
- StoreMemory, RecallMemory (CBA), LoadMemory
- GetTimeline, GetStatus, GetCausalChain, Archive
- `ports`: Repository and service interfaces

**Interface Adapters** — implements ports
- `storage`: SQLiteRepository
- `vector`: HNSWStore, portable brute-force fallback, SQL caches
- `extraction`: NativeExtractor, CybertronEmbedder
- `webhook`, `metrics`

**Frameworks & Drivers** — external technical details
- SQLite3, HNSW lib, Cybertron, MCP Server

### Project Structure

```
mira/
├── cmd/mira/              # Entry point (cobra CLI)
│   └── main.go            # Subcommands: server, migrate, doctor, query, export, import
├── internal/
│   ├── domain/
│   │   ├── entities/      # Business entities
│   │   └── valueobjects/  # Value objects
│   ├── usecases/
│   │   ├── ports/         # Interfaces (Repository, Services)
│   │   └── interactors/   # Use case implementations
│   ├── adapters/
│   │   ├── storage/       # SQLite repository
│   │   ├── vector/        # HNSW, SQLite vector store, overlap cache
│   │   ├── extraction/    # NLP, embeddings
│   │   ├── logging/       # Structured logging
│   │   ├── webhook/       # HTTP notifications
│   │   └── metrics/       # Prometheus metrics
│   ├── interfaces/
│   │   ├── mcp/           # MCP controller (stdio / SSE / HTTP)
│   │   └── rest/          # Optional REST HTTP API (:8080)
│   ├── config/
│   └── app/               # Composition root (dependency injection)
├── docs/
│   ├── INDEX.md
│   ├── ARCHITECTURE.md
│   ├── FEATURES.md
│   ├── API_REFERENCES.md
│   └── MARKET_REFERENCES.md
├── SKILL.md
├── config.example.yaml
└── README.md
```

---

## Development

### Testing

```bash
go test -tags fts5 -v ./...            # Unit tests
go test -tags fts5 -race ./...         # With race detector
go test -tags fts5 -bench=. -benchmem ./...  # Benchmarks
go test -tags fts5 -cover ./...        # Coverage
```

### Make Commands

```bash
make build        # Build
make test         # Tests (with race detector)
make test-short   # Quick tests
make bench        # Benchmarks
make bench-full   # Full benchmarks
make bench-locomo # Legacy CBA selector microbenchmark (not LoCoMo)
make bench-public # Versioned local quality and performance report
make bench-public-validate # Validate the local report
make bench-release VERSION=x.y.z # Validate, attach and export a tagged release benchmark
make run          # Build and run with config.yaml
make clean        # Clean build artifacts and data
make lint         # Run linters
make fmt          # Format code
make install      # Install to GOPATH/bin
make prepublish VERSION=x.y.z  # Prepare a release
```

## Licensing

MIRA is source-available under PolyForm Noncommercial 1.0.0 from v0.8.0.
Commercial use requires a separate written license. Historical releases remain
MIT-licensed, and future releases may use a different license without
retroactively changing rights already granted. Read [docs/LICENSING.md](docs/LICENSING.md)
for the project policy and [LICENSE](LICENSE) for the binding terms.

## Releases and version history

The canonical release notes live in [CHANGELOG.md](CHANGELOG.md). Browse the
[MIRA version history and benchmark status](https://mira.devbyben.fr/versions)
or download binaries from [GitHub Releases](https://github.com/benoitpetit/mira/releases).

---

## References

### Key Libraries

- local estimated-token cost calculation — shared by MIRA recall and built-in identity memory, with no tokenizer dependency
- Native Go implementation — rule-based NLP/NER
- [cybertron](https://github.com/nlpodyssey/cybertron) — Transformer embeddings
- [hnsw](https://github.com/coder/hnsw) — HNSW graphs
- [mcp-go](https://github.com/mark3labs/mcp-go) — MCP protocol

### Embedding Model

- **Model:** sentence-transformers/all-MiniLM-L6-v2
- **Dimensions:** 384
- **Size:** ~80 MB
- **Performance:** not published; depends on host, model runtime, and batch size

The default MiniLM model is English-focused. MIRA also supports configuring
[`intfloat/multilingual-e5-small`](https://huggingface.co/intfloat/multilingual-e5-small)
with the required `query:` / `passage:` prefixes and a transactional
`mira reembed`. We have not yet measured French or code recall quality, so the
default model remains unchanged until a representative evaluation is available.

---

<div align="center">

**MIRA** — _Memory with Information-theoretic Relevance Allocation_

_"Memory is the sap of artificial intelligence."_

[API Reference](docs/API_REFERENCES.md) • [Changelog](CHANGELOG.md)

</div>

### Local HTTP authentication

MCP HTTP, SSE, REST API data, metrics and health endpoints require a bearer token. When a loopback listener has no configured token, MIRA creates a shared random token in `<storage.path>/local-auth-token`, protected for the current user. Read that file locally to configure clients; never put it in logs or version control. `mcp.auth_token`, `api.auth_token`, API wing tokens and `metrics.auth_token` remain supported. Non-loopback listeners require explicit credentials. Host and Origin must match the listener. The REST dashboard shell and OpenAPI document can load without a token on the configured host; the dashboard asks for credentials before accessing data.

On wildcard listeners, authenticated API clients may use DNS hostnames; the unauthenticated dashboard shell accepts only IP literals and `localhost`. Loopback listeners accept `localhost` and loopback IP aliases. When an Origin header is present it must match the request host and port.
