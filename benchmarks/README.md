# MIRA benchmark guide

This directory separates the existing CBA selector microbenchmark from the
versioned public benchmark protocol. They answer different questions and their
numbers must not be compared as if they measured the same system.

## Existing CBA selector microbenchmark

`make bench-locomo` runs `BenchmarkLoCoMoRecall`. Despite the historical target
name, it does not run the LoCoMo dataset. It builds synthetic candidates with
preassigned relevance scores and a test interactor, then measures the CBA
selection path for a fixed query. It does not measure persistent storage,
embeddings, HNSW, SQL fallback, full application retrieval, or answer accuracy.
Treat its output as a local selector microbenchmark only.

```bash
make bench-locomo
```

The optional JSON output from this older command is diagnostic and is not a
public result. Do not cite its latency as a full MIRA recall measurement.

## Versioned public benchmark

The public protocol uses the authored and redistributable fixture at
[`datasets/synthetic-v1.json`](datasets/synthetic-v1.json). Its manifest records
the canonical SHA-256, generator version, seed, and record counts. Relevance
labels are fixed in that fixture and are never generated from MIRA's own scores.
The quality track uses `Recall@5/10/20`, MRR, and `nDCG@10`. The performance
track is independent and records named component timings, setup policy, raw
samples, and runtime provenance.

Reports follow [`schema/v1.schema.json`](schema/v1.schema.json). New reports
include the SHA-256 of the running evaluator binary. The optional `need_utility`
track records need-type accuracy, multi-hop completeness, contradiction
visibility, rendered-mode counts, and token cost per useful hit when the
dataset supplies those annotations; otherwise it is explicitly unavailable.
The quality track uses `Recall@5/10/20`, MRR, and `nDCG@10`; the performance
track records component timings and runtime provenance. Fixture setup is one standalone
observation, not a p50/p95 estimate. Timing results describe the recorded host
and protocol; they are not product SLOs. Synthetic quality results are not
LoCoMo scores and do not establish general answer accuracy.

## Run locally

Requirements: Go 1.25+, the checked-in fixture and model lock, and a local copy
of the locked model for the quality and full-recall cases. SQLite runs create
temporary storage and remove it when the command exits. PostgreSQL runs require
an explicit disposable URL whose database name ends in `_test`; MIRA clears its
benchmark records before and after the run. Model files remain in the supplied
local model directory and are verified by SHA-256 before use.

Set `MIRA_BENCH_MODEL_DIR` to the directory containing the locked model files,
or set `model_dir` in a copy of
[`config.example.json`](config.example.json). Then run from the core repository
root:

```bash
MIRA_BENCH_MODEL_DIR=/path/to/all-MiniLM-L6-v2 \
  go run -tags fts5 ./cmd/mira-benchmark run \
  --track all \
  --config benchmarks/config.example.json \
  --output benchmarks/results/local.json \
  --warmups 2 \
  --repetitions 5

go run -tags fts5 ./cmd/mira-benchmark validate \
  --report benchmarks/results/local.json
```

The example profile uses 100 and 1,000 records so a local check finishes
quickly. For routine checks, use zero warmups and one repetition. A reference run can include 10,000 records and at least five
measured repetitions. Local reports can be dirty and are never exportable as
the public snapshot. SQLite and PostgreSQL use separate reports and never reuse
one another's timings.

For PostgreSQL with the local pgvector service:

```bash
docker compose up -d postgres
MIRA_BENCH_MODEL_DIR=/path/to/all-MiniLM-L6-v2 \
  go run -tags fts5 ./cmd/mira-benchmark run \
  --track all \
  --config benchmarks/config.postgres.json \
  --database-url 'postgres://mira:mira@localhost:5433/mira_benchmark_test?sslmode=disable' \
  --output benchmarks/results/local-postgres.json \
  --warmups 2 \
  --repetitions 5
```

Temporary databases and indexes are created under the core checkout and
removed on exit. Set `MIRA_BENCH_TMP_DIR` to use another writable filesystem
when the checkout volume has limited space.

`make bench-public` runs the same local protocol. Override `BENCH_CONFIG`,
`MIRA_BENCH_REPORT`, `BENCH_WARMUPS`, and `BENCH_REPETITIONS` to select a profile
and output path. `make bench-public-validate` validates that local report.

### Candidate benchmark before release

To measure a version candidate before its release exists, keep the source tree
clean and set `CurrentVersion` to the candidate version. Set
`MIRA_BENCH_MODEL_DIR` to the pinned local MiniLM directory, then run:

```bash
make bench-candidate VERSION=0.9.0
```

This uses the same SQLite release profile, model lock, 100/1,000/10,000 memory
sizes, two warmups, and five measured repetitions as the release benchmark. It
writes `benchmarks/candidates/mira-benchmark-v0.9.0-candidate.json` and validates
the report against the public protocol. The candidate target does not create or
push a tag, contact GitHub, upload a release asset, or publish the site. Review
and commit the report before linking it from the site as a pre-release
candidate. Use `bench-release` only after a release tag and GitHub release exist.

## Conversation retrieval benchmarks

MIRA evaluates conversation retrieval from local files. It does not download
or bundle LoCoMo or LongMemEval. The checked-in `datasets/mira-targeted-v1.json`
is a small diagnostic fixture covering French, English, mixed-language, and
code queries.

Start with the default `smoke` profile: it evaluates one deterministic query
and is intended for checking that a model, dataset, and local setup work. Use
`--sample-queries N` to increase the sample. For example:

```bash
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset mira-targeted \
  --data-dir benchmarks/datasets \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --profile smoke --sample-queries 1 --ablation full \
  --out-dir benchmarks/results
```

Use `--profile mini` for an early diagnostic on LongMemEval. It selects ten
eligible questions across small, medium, and large haystacks, keeps evidence
sessions, and adds up to eight deterministic distractor sessions per question.
It uses zero warmups and one recall per question. Adjust the size with
`--sample-queries N` and `--distractors-per-query N`; zero distractors keeps
only evidence sessions. The source corpus is sampled in memory and is not
rewritten.

Use `--profile full` only when you need every eligible query. Full runs can
take many hours on large corpora, so estimate runtime with `smoke` or `mini`
first. The `--ablation` option supports `full`, `all`, and an individual
`without-<factor>` setting. `full` runs the configured retrieval system once.
`all` additionally runs each of the ten single-factor ablations and disables query
expansion, which multiplies the work; use it for a focused experiment.

For a LongMemEval mini diagnostic with the pinned local MiniLM model:

```bash
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset longmemeval \
  --data-dir benchmarks/data/longmemeval \
  --file longmemeval_s_cleaned.json \
  --revision 98d7416c24c778c2fee6e6f3006e7a073259d48f \
  --license MIT \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --model-dir benchmarks/data/models/sentence-transformers/all-MiniLM-L6-v2 \
  --model-lock benchmarks/models/all-MiniLM-L6-v2.lock.json \
  --profile mini --sample-queries 10 --distractors-per-query 8 --ablation full \
  --out-dir benchmarks/results
```

Reports include retrieval metrics, query language, recall latency, model
encoding samples, application startup time, and process memory. They do not
store conversation, question, or answer text. `mira-benchmark compare` compares
compatible full-profile reports with a paired bootstrap; use the same dataset
revision, model protocol, host, and storage backend. Results from `mira-targeted` are diagnostic and do
not establish LoCoMo/LongMemEval quality or generated-answer accuracy.
The synthetic public fixture (20 memories, 6 queries) and a conversation
profile such as LoCoMo measure very different things: the fixture is room-scoped
and reports recall@5 1.000, while the full LoCoMo retrieval-only run reports
recall@5 0.033 before the recall fixes and 0.205 after them (local, unpublished,
commit `92f38a3`). An 11-variant ablation on a 30-question smoke subset is
available in local reports; only relevance, density and belief calibration had
a bootstrap 95% interval excluding zero for MRR. Publish
them side by side with their protocols rather than
quoting the synthetic figure as general accuracy. Use
`--profile smoke --sample-queries N` for a deterministic bounded subset of a
conversation dataset locally, or `--profile full` for every eligible query;
do not publish derived conversation records.

### Need-aware counterfactual check

The local counterfactual test runs the real recall interactor against synthetic,
in-memory fixtures, paired `without-need` and `full` over six scenarios and five
repetitions per scenario. It does not load a model, access a network, or use
LoCoMo data. To retain its text-free report outside the repository:

```bash
mkdir -p /tmp/opencode
MIRA_NEED_UTILITY_REPORT="/tmp/opencode/need-counterfactuals-$(date +%s).json" \
  go test -tags fts5 ./internal/benchmark \
  -run '^TestPairedNeedCounterfactualsFiveScenariosFiveRepetitions$' -count=1
```

The report includes the test evaluator binary SHA-256, paired baseline/full
utility metrics, scenario count, and repetition count. The standard LoCoMo
quality evaluation remains separate and requires the corpus and pinned model to
be supplied locally; neither is downloaded by MIRA.

Datasets must be obtained from their upstream sources and used under the terms
for the exact local copy: [LoCoMo's repository and CC BY-NC 4.0
license](https://github.com/snap-research/LoCoMo/blob/main/LICENSE.txt) and the
[LongMemEval repository](https://github.com/xiaowu0162/LongMemEval) / [cleaned
dataset card](https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned).
The cleaned dataset card declares MIT; verify the dataset-card terms and source
revision before running. Keep local copies in ignored `benchmarks/data/` and do
not publish derived conversation records. LoCoMo's noncommercial restriction
does not permit a commercial benchmark run under that license. If an external
embedding endpoint is configured, benchmark conversation text and queries are
sent to that endpoint.

### Local pool dump (diagnostic only)

`MIRA_BENCH_POOL_DUMP` is an opt-in path to a **local** directory. When set, the
quality track requests per-query pool diagnostics through
`RecallWithDiagnostics` and appends one JSON object per line to
`pool-dump.jsonl` in that directory. Each line records `query_id`, the relevant
`evidence_ids` and the fixture-ID pools (`dense_ids`, `lexical_ids`,
`fused_ids`, `scored_ids`, `pruned_ids`, `selected_ids`), the `fallback_used`
flag (a broad/fallback-wing search rebuilt the pruned list; in that case
`pruned_ids` is the final allocator input), and the derived flags
`evidence_in_dense`, `evidence_in_lexical`, `evidence_in_fused`,
`evidence_in_scored`, `evidence_in_pruned`, `evidence_selected`, the 1-based
`first_evidence_rank_fused` / `first_evidence_rank_final` (0 = absent), and
`oracle_at_5/10/20` (recall from the first k fused candidates). `pruned_ids`
captures the state just after the confidence/IQR filter and before the
allocator. At the end of the run stdout prints an aggregate separating
`pool_miss_fused`, `fused_not_scored`, `pruned_ejected` (scored but pruned),
`allocator_ejected` (pruned but not selected), `selected_hit`, `no_evidence`
and the first-evidence-rank histograms.

```bash
MIRA_BENCH_MODEL_DIR=/path/to/all-MiniLM-L6-v2 \
MIRA_BENCH_POOL_DUMP=/tmp/local-pool-dump \
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset locomo --data-dir benchmarks/data/locomo \
  --profile smoke --sample-queries 2 \
  --out-dir benchmarks/results
```

The dump directory must be outside `--out-dir` (or `--output` for `run`);
otherwise the command fails. Dump files are never part of the report, never
listed in its schema, and never published. **Local only — do not publish any
text, IDs, or judgement derived from this dump**, especially from LoCoMo or
other licensed conversation datasets. Tracing does not change scoring, pool
sizes, budget, or ranking: recall metrics with and without the dump are
identical. Per-query latency samples include the local diagnosis write, so
leave the variable unset for timing runs and for normal runs.

## Comparisons

The first release intentionally has no competitor leaderboard. A meaningful
comparison needs matching data, model, hardware, storage backend, and protocol;
market figures are context, not head-to-head evidence. See
[`docs/MARKET_REFERENCES.md`](../docs/MARKET_REFERENCES.md).
