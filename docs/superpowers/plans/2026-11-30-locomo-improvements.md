# LoCoMo/MIRA benchmark improvements Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Apply the six corrections identified from the LoCoMo full run (recall@5 0.033) to MIRA's recall pipeline and conversation benchmark adapter.

**Architecture:** Keep all changes local to existing packages: `internal/usecases/interactors` (ranking, expansion, clustering, overlap memo), `internal/benchmark` (LoCoMo adapter), `internal/config`/config files (pool size), and benchmark docs. No new public API surface.

**Tech Stack:** Go 1.27, `go test`, SQLite/FTS5, MiniLM embeddings.

**Spec:** The audit in the conversation (previous assistant message) + `mira-bench-comparison-20261130/conversation/locomo-full-20261130T185420Z.json`.

## Global Constraints

- Default recall behavior must stay deterministic and budget-safe.
- No LoCoMo-derived conversation records may be checked into the repo (CC BY-NC 4.0).
- Every behavior change gets a failing test first; docs changes earn no test.
- Full `go test ./...` must stay green after each task.

## Review Focus

- Empty/single-candidate recall must not panic or change output.
- Seed memories (`preferenceSelected`) must keep their relative order intent after sorting.
- Overlap memo keys must be unordered so both pair directions hit the same cache entry.
- LoCoMo fixtures without `session_N_date_time` or `blip_caption` must still load unchanged.
- Increasing the candidate pool must not blow the rendered token budget.

---

### Task 1: Return selected memories in score order, not allocation order

**Files:**
- Modify: `internal/usecases/interactors/recall_memory.go` (`Execute`, after `selectGreedyWithSeed`)
- Test: `internal/usecases/interactors/recall_memory_test.go`

**Interfaces:** consumes `[]*valueobjects.SelectedMemory` from `selectGreedyWithSeed`; produces same slice sorted by `Confidence` descending with stable ID tie-break.

- [ ] **Step 1: Write failing test** `TestExecuteRanksSelectedMemoriesByFinalScore`: two candidates where the low-cost one has lower final score; assert `out.Memories[0]` is the higher-score one even though greedy picks the cheap one first. Use existing mocks and `createTestCandidateWithScore`.
- [ ] **Step 2:** `go test ./internal/usecases/interactors -run TestExecuteRanksSelectedMemoriesByFinalScore` → expected FAIL (order reversed).
- [ ] **Step 3:** implement stable descending sort of `selected` by `Confidence` (with ID tie-break) before building the output.
- [ ] **Step 4:** run test → PASS; run full package tests.
- [ ] **Step 5:** commit `fix(recall): return memories in relevance order`.

### Task 2: Memoize pairwise overlap inside one recall

**Files:**
- Modify: `internal/usecases/interactors/recall_memory.go` (`selectGreedyWithSeed`)
- Test: `internal/usecases/interactors/recall_memory_test.go`

**Interfaces:** consumes `ports.OverlapCache`; produces per-call memo so each unordered pair triggers at most one `Get`/`Set` on the underlying cache.

- [ ] **Step 1:** write failing test `TestSelectGreedyOverlapCacheTouchesEachPairOnce` with a counting overlap cache; assert `Get` calls ≤ number of unique pairs and that similar-memory selection still works.
- [ ] **Step 2:** run it → FAIL (calls scale with iterations).
- [ ] **Step 3:** add an in-call `map[pairKey]float64` memo around the existing cache/cosine logic; keep cosine as fallback and persist once per pair.
- [ ] **Step 4:** run test → PASS; run full package tests.
- [ ] **Step 5:** commit `perf(recall): memoize overlap pairs per recall`.

### Task 3: Ingest LoCoMo session dates and image captions

**Files:**
- Modify: `internal/benchmark/conversation_dataset.go` (`locomoSample`, `locomoTurn`, `LoadLoCoMo`)
- Test: `internal/benchmark/conversation_dataset_test.go`

**Interfaces:** produces memory content prefixed with `[session date]` and suffixed with `image: <blip_caption>` when present; existing `locomoFixture` with a date must change content accordingly.

- [ ] **Step 1:** write failing tests `TestLoadLoCoMoIncludesSessionDateInMemoryContent` and `TestLoadLoCoMoIncludesImageCaption`; assert literal strings in `dataset.Memories[0].Content`.
- [ ] **Step 2:** run them → FAIL (plain `Alice: I prefer tea.`).
- [ ] **Step 3:** decode `session_N_date_time` and optional `blip_caption`/`query` fields and include them in `conversationTurnContent` output; keep judgment IDs unchanged.
- [ ] **Step 4:** run tests → PASS; adjust existing fixture expectations if needed; run full package tests.
- [ ] **Step 5:** commit `fix(bench): retain LoCoMo session dates and image captions`.

### Task 4a: Increase candidate pool depth

**Files:** modify `internal/usecases/interactors/recall_memory.go` (`DefaultRecallMemoryConfig`), `config.yaml`, `config.example.yaml`.
- [x] **Step 1:** test `TestRecallRequestsConfiguredCandidateDepth`: fake vector store records `limit`; assert default config asks for 200 dense candidates without changing lexical handling.
- [x] **Step 2:** run → FAIL (100).
- [x] **Step 3:** set `MaxCandidates` and `FTS5Limit` defaults to 200 in code and both config examples. (Une tentative du 5 décembre pour passer à 500/500 avec ef_search 300 a été **annulée** : sur 500 questions LoCoMo appariées, recall@5 est tombé de 0,209 à 0,172. Voir docs/superpowers/specs/2026-12-04-recall-precision-analysis.md §7.)
- [x] **Step 4:** test → PASS; full suite.
- [x] **Step 5:** commit `perf(recall): deepen candidate pool to 200`.

### Task 4b: Preserve query intent in expansion

**Files:** modify `internal/usecases/interactors/query_expander.go`, `internal/usecases/interactors/recall_memory.go` (`getQueryEmbedding`).
- [ ] **Step 1:** tests: `TestExpandQueryKeepsTemporalQuestionWords` (variants contain `when`), `TestQueryEmbeddingWeightsOriginalVariant` with a hand-computed expected vector.
- [ ] **Step 2:** run → FAIL.
- [ ] **Step 3:** remove `when`/`where`/`why`/`how` from stop words used by expansion and weight the original embedding 0.6 vs 0.4 for the other variants (cosine is scale-invariant, so normalization is not required).
- [ ] **Step 4:** tests → PASS; full suite.
- [ ] **Step 5:** commit `fix(recall): keep question intent in expanded queries`.

### Task 5: Keep two cluster representatives

**Files:** `internal/usecases/interactors/search_time_clusterer.go`, test in `internal/usecases/interactors/search_time_clusterer_test.go`.
- [ ] **Step 1:** failing test `TestSelectClusterRepresentativesKeepsSecondBestForSimilarCluster` with three candidates, two similar; assert both high scorers survive.
- [ ] **Step 2:** run → FAIL (only one).
- [ ] **Step 3:** retain up to two representatives per cluster when `len(cluster) > 1`, sorted by `Score` with ID tie-break.
- [ ] **Step 4:** test → PASS; full suite.
- [ ] **Step 5:** commit `fix(recall): keep two representatives per similarity cluster`.

### Task 6: Document both benchmark profiles honestly

**Files:** `docs/MARKET_REFERENCES.md`, `benchmarks/README.md`.
- [ ] **Step 1:** add a table row with the local LoCoMo full result (recall@5 0.033, @10 0.063, MRR 0.035, 1976 queries, 0 warmups/1 repetition) beside the synthetic 1.000 result, with the explicit caveat that LoCoMo is answer-generation and drops no temporal metadata after Task 3.
- [ ] **Step 2:** state the existing `--profile smoke|full --sample-queries N` flags as the supported way to run a bounded conversation subset locally and that no derived records are published.
- [ ] **Step 3:** commit `docs(bench): publish synthetic and conversation profiles side by side`.

## Final verification

- `go test ./...` (full suite) green.
- `go vet ./...` clean.
- `git status --short` lists only intended files.
