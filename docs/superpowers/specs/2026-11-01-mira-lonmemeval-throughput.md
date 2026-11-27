# LongMemEval Throughput Optimization

## Goal

Reduce the wall time of the full LongMemEval quality run while preserving the
same dataset, model, global memory insertion order, recall behavior, and product
defaults.

## Design

- Add an additive public `StoreWithProvenance` API and expose the existing
  `MemoryProvenance` type. Existing `Store` keeps its current exact-dedup
  behavior.
- Extend `StoreMemoryOutput` with the stored verbatim ID. Populate it for both
  normal stores and exact-dedup hits, so benchmark ID mapping does not reload
  the complete memory with `Load`.
- In the quality runner, use the provenance path to skip exact-dedup queries
  only when the application database is empty and the dataset has no duplicate
  content in the same wing/room after MIRA's secret redaction. Otherwise use the
  existing `Store` path.
- Keep fixture insertion sequential in dataset order. Concurrent writes would
  change the HNSW insertion order and could change approximate retrieval
  results, even for memories in independent wings.
- Keep query execution, scoring, model settings, and user-facing MIRA defaults
  unchanged. Do not change the corpus or claim a full evaluation until the
  complete report validates.

## Verification

- Add focused tests for provenance storage, returned verbatim IDs, fast-path
  eligibility/fallback, and global dataset insertion order.
- Run the relevant Go packages and project checks available on this host.
- Compare ingestion throughput on a bounded diagnostic run, then run the full
  LongMemEval evaluation and validate its report before release work continues.

## Risks and safeguards

The fast path changes only how an isolated benchmark fixture is imported; it is
disabled for non-empty databases or datasets with same-scope duplicate content
after secret redaction. The original global insertion order stays intact so the
HNSW graph and per-wing causal relations remain reproducible.
