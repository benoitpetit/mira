# LongMemEval Throughput Optimization Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Shorten the full LongMemEval quality run without changing MIRA's product defaults or retrieval behavior.

**Architecture:** Add a provenance-aware public store entry point and return the verbatim ID from storage. The benchmark uses that fast path only for an empty database and a dataset with unique content per wing/room. It keeps the original global insertion order; all other cases keep the existing `Store` path.

**Tech Stack:** Go 1.25, SQLite, existing MIRA application/use-case APIs, Go tests.

**Spec:** `docs/superpowers/specs/2026-11-01-mira-lonmemeval-throughput.md`

## Global Constraints

- Use the same dataset, model, global memory insertion order, recall behavior, and product defaults.
- Skip exact-dedup queries only when the app database is empty and the dataset has no duplicate content in the same wing/room after MIRA secret redaction.
- Keep quality query execution, scoring, model settings, and user-facing MIRA defaults unchanged.
- Keep ingestion sequential in dataset order because HNSW graph insertion order can affect approximate recall.
- A full evaluation is not complete until its complete report validates.

## Review Focus

- Status lookup error: use the existing deduplicating `Store` path.
- Non-empty app database: use the existing `Store` path.
- Duplicate content in the same wing/room after redaction: use the existing `Store` path.
- Any HNSW-backed evaluation: retain global insertion order so approximate retrieval remains reproducible.
- Exact-dedup hit: return the original verbatim ID along with its fingerprint ID.

---

### Task 1: Provenance-aware store result

**Files:**
- Modify: `pkg/mira/api.go`
- Modify: `internal/usecases/interactors/store_memory.go`
- Test: `pkg/mira/api_test.go`
- Test: `internal/usecases/interactors/store_memory_test.go`

**Interfaces:**
- Produce `type MemoryProvenance = entities.MemoryProvenance` in `pkg/mira`.
- Produce `(*Application).StoreWithProvenance(ctx context.Context, content, wing string, room *string, forcedType *valueobjects.MemoryType, provenance *MemoryProvenance) (*StoreMemoryOutput, error)`.
- Add `VerbatimID string` with JSON name `verbatim_id` to `StoreMemoryOutput`; populate it on normal stores and exact-dedup hits.
- Leave `(*Application).Store` behavior unchanged.

- [x] Add API tests that store with provenance and assert both returned IDs are non-empty; assert regular `Store` still follows exact deduplication.
- [x] Add a use-case test proving exact-dedup output includes the existing verbatim ID.
- [x] Run `go test -tags fts5 ./pkg/mira ./internal/usecases/interactors` and confirm the new assertions fail before implementation.
- [x] Implement the additive API, alias, and output field; ensure the existing exact-dedup guard continues to depend on non-nil provenance.
- [x] Rerun `go test -tags fts5 ./pkg/mira ./internal/usecases/interactors` and confirm pass.

### Task 2: Safe benchmark fast path and deterministic ingestion

**Files:**
- Modify: `internal/benchmark/quality.go`
- Test: `internal/benchmark/quality_test.go` (create if no unit-test file exists)

**Interfaces:**
- Keep the exported `RunQualityTrackWithWarmups` signature unchanged.
- Add a private `qualityMemoryStore` interface with `GetStatus(context.Context) (*mira.GetStatusOutput, error)`, `Store(context.Context, string, string, *string, *mira.MemoryType) (*mira.StoreMemoryOutput, error)`, and `StoreWithProvenance(context.Context, string, string, *string, *mira.MemoryType, *mira.MemoryProvenance) (*mira.StoreMemoryOutput, error)` methods matching `pkg/mira.Application`.
- Add `ingestQualityMemories(ctx context.Context, app qualityMemoryStore, dataset Dataset) (map[string]string, error)`; its map keys are returned verbatim UUID strings and values are dataset memory IDs.
- On a failed status lookup or any non-empty verbatim/fingerprint/embedding count, use the existing sequential `Store` path.
- Keep fixture stores sequential in global dataset order to preserve HNSW insertion order.

- [x] Add tests for empty eligible storage, status failure, non-empty storage, duplicate `(wing, room, content)` fallback, and distinct secret-bearing strings that redact to identical stored content.
- [x] Add a test asserting the original global store order is preserved.
- [x] Run `go test -tags fts5 ./internal/benchmark` and confirm the new assertions fail before implementation.
- [x] Implement the eligibility check using `GetStatus` counts and exact dataset scope/content comparison after `security.RedactSecrets`; on uncertainty, fall back to normal `Store`.
- [x] On the eligible path, store with benchmark provenance in original dataset order and use returned `VerbatimID` directly; do not call `Load`.
- [x] Rerun `go test -tags fts5 ./internal/benchmark` and confirm pass.

### Task 3: Throughput and full-report verification

**Files:**
- Modify: `docs/superpowers/specs/2026-11-01-mira-lonmemeval-throughput.md` only if measured behavior changes the design.
- Artifacts: benchmark report under the configured benchmark output directory.

- [x] Run `go test -tags fts5 ./pkg/mira ./internal/usecases/interactors ./internal/benchmark` and record host/toolchain limitations without masking failures.
- [x] With the pinned model available, run a bounded diagnostic on representative LongMemEval data and compare ingestion throughput against the available prior-run measurements; mark the comparison unavailable if no comparable baseline exists, without treating the diagnostic as a corpus result. The 2026-11-29 mini profile indexed 99 sampled memories in 12m15s, but uses a reduced evidence/distractor corpus and is not a full-corpus throughput comparison.
- [ ] Run the complete LongMemEval quality evaluation only after the diagnostic finishes and the Docker/runtime environment is available. The mini diagnostic is complete; the full run remains deferred because prior execution projected roughly 43 hours.
- [ ] Validate the full report with `mira-benchmark validate --report <report>`; `--official` is reserved for the checked-in synthetic-v1 release report and rejects LongMemEval by design. Report any missing corpus/model provenance or failed queries.
