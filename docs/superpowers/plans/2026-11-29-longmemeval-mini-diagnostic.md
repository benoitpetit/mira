# LongMemEval Mini Diagnostic Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `superpowers:executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Add a repeatable LongMemEval mini diagnostic that evaluates ten varied questions with every judged evidence session and at most eight distractor sessions per question.

**Architecture:** Build a deterministic in-memory dataset sampler that selects questions across haystack-size ranges, retains all judged evidence, and chooses distractors by a fixed hash seed. Add a `mini` evaluation profile with diagnostic report metadata; leave current `smoke` and full-corpus behavior unchanged.

**Tech Stack:** Go 1.25, existing `internal/benchmark` conversation loader, evaluation runner, JSON report, and the user's Windows-native environment.

**Spec:** `docs/superpowers/specs/2026-11-29-longmemeval-mini-diagnostic-design.md`

## Global Constraints

- The `smoke` and `full` profiles keep their current behavior.
- The mini profile retains all judged evidence sessions and never truncates a retained session.
- Distractors are chosen only from the selected question's original LongMemEval haystack.
- Use seed `42`; repeated runs over the same source produce the same questions and sessions.
- Reports contain counts and hashes, never conversation, question, or answer text.
- The mini result is diagnostic and must not be described as a full LongMemEval baseline.
- Do not add or run tests; validate with a benchmark CLI build and one bounded mini run followed by report validation.

## Review Focus

- A selected query with multiple evidence judgments keeps every unique judged session.
- A query with fewer non-evidence sessions than requested keeps all available distractors.
- `--distractors-per-query 0` keeps only evidence sessions; negative values fail with a clear flag error.
- A requested query count greater than the eligible population selects the population without indexing the source out of range.
- Repeated selection with the same seed is deterministic and preserves original memory order in the sampled dataset.
- Mini reports identify both source population counts and selected counts, and do not contain source text.

---

### Task 1: Deterministic evidence-preserving sampler and metadata

**Files:**
- Modify: `internal/benchmark/query_sample.go`
- Modify: `internal/benchmark/report.go`

**Interfaces:**
- Produce `sampleLongMemEvalMini(dataset Dataset, queryLimit, distractorsPerQuery int, seed int64) (Dataset, DatasetSample, error)`.
- Extend `DatasetSample` with `population_memory_count`, `evidence_memory_count`, `distractor_memory_count`, and `distractors_per_query` JSON fields; existing smoke metadata remains valid.

- [x] Select queries deterministically across small, medium, and large haystack sizes; use a SHA-256 query-ID tie break and preserve the source query order in output.
- [x] For every selected query, include every unique memory ID referenced by its judgments, then include up to the requested number of non-evidence memories from that query's wing, ranked by SHA-256 of seed, query ID, and memory ID.
- [x] Copy complete memory records, then filter judgments and preserve source memory order; reject negative sample limits and validate the resulting dataset.
- [x] Add sample metadata and report validation for population/selected counts while keeping old smoke-report JSON valid.

### Task 2: Explicit `mini` profile in the evaluator

**Files:**
- Modify: `internal/benchmark/command_evaluate.go`
- Modify: `internal/benchmark/report.go` only if profile-specific validation is needed

**Interfaces:**
- Add `--profile mini` for `longmemeval` only.
- Add `--distractors-per-query N`, default `8` for `mini`; default mini query count is `10` unless `--sample-queries` is supplied.

- [x] Apply the mini defaults of zero warm-ups and one measured recall, while retaining explicit warm-up/repetition overrides consistently with `smoke`.
- [x] Require the existing single `full` ablation mode for mini; leave `smoke` and `full` command behavior unchanged.
- [x] Record the sampler method and seed in the manifest/report, attach the sample metadata, and suffix report variants with `mini-diagnostic`.
- [x] Print selected question, evidence, distractor, and total memory counts before indexing so runtime size is visible.

### Task 3: User instructions and bounded first run

**Files:**
- Modify: `benchmarks/README.md`
- Modify: `docs/superpowers/specs/2026-11-29-longmemeval-mini-diagnostic-design.md`
- Artifact: one report under `benchmarks/results/`

- [x] Document the mini profile command, the evidence/distractor sampling rule, why its metrics cannot stand in for full-corpus quality, and the current Windows model-loader limitation.
- [x] Build with `go build -tags fts5 ./cmd/mira-benchmark` (successful).
- [x] Run only the mini profile on the existing local LongMemEval file and pinned MiniLM model using `--sample-queries 10 --distractors-per-query 8`; track it until it exits. It selected 10/470 queries and 99/22,407 memories (19 evidence, 80 distractors), then stopped before encoding because Badger v3 does not support read-only mode on Windows.
- [ ] Complete the bounded mini run on Linux, keep its report local (the repository ignores `benchmarks/results/*.json`), validate it with `mira-benchmark validate --report <report>`, and record measured memories, elapsed time, and validation result in the spec. Do not start a full-profile run.
- [x] Commit the sampler, CLI, and documentation changes locally on `main`.

The report-validation checkbox remains open: the native run failed before producing a report or any performance/quality measurement. The implementation and documentation can still be committed locally; a Linux mini run is required to complete the first measurement.
