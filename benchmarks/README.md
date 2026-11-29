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

Reports follow [`schema/v1.schema.json`](schema/v1.schema.json). A local run may
be dirty or have an unavailable track, but it must state those facts. An
official website snapshot requires a clean source revision, the checked-in
dataset hash, a pinned model identity, host/backend provenance, complete quality
coverage, and at least five measured samples for each repeated latency case.
Fixture setup is reported as one standalone observation because setup is
excluded from repeated latency measurements; it must not be interpreted as a
p50/p95 estimate. Timing results describe the recorded host and protocol; they
are not product SLOs. Synthetic quality results are not LoCoMo scores and do
not establish general answer accuracy.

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

The example profile uses 100 and 1,000 records so a local smoke run finishes
quickly. A reference run should include 10,000 records and at least five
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

## Attach a benchmark to a release

After the release tag exists on GitHub, run this from a clean core checkout with
the pinned model available locally. The target uses the release profile
(100/1,000/10,000 records), validates the report as official, uploads the raw
JSON to the matching GitHub Release, exports versioned and current website
snapshots, then tests and builds the site:

```bash
MIRA_BENCH_MODEL_DIR=/path/to/all-MiniLM-L6-v2 \
MIRA_BENCH_POSTGRES_URL='postgres://mira:mira@localhost:5433/mira_benchmark_test?sslmode=disable' \
  make bench-release VERSION=0.8.6 MIRA_SITE_DIR=../mira-landing
```

When `MIRA_BENCH_POSTGRES_URL` is set, the target validates and attaches a
second, PostgreSQL-specific report and exports a versioned companion snapshot.

The release workflow first builds binaries and tests the tagged core. The
benchmark remains on the release host so future releases can be measured with
the same pinned model and documented hardware. Keep the host and protocol
consistent for comparisons; the site records provenance and does not compare
timings from different environments as if they were equivalent. The version
history lists releases from 0.8.0, but versions before this protocol have no
retroactive measurements.

## Official site export

An official export requires a clean core commit, complete quality queries,
matching dataset checksum, the pinned model files, host/backend provenance,
and at least five samples per repeated timing case (fixture setup is a single
observation):

```bash
go run -tags fts5 ./cmd/mira-benchmark validate \
  --report benchmarks/results/<run-id>.json --official

go run -tags fts5 ./cmd/mira-benchmark export-site \
  --report benchmarks/results/<run-id>.json \
  --out ../mira-landing/public/data/benchmarks/current.json
```

The exporter refuses dirty, incomplete, or mismatched reports. It records the
raw report checksum, source core commit, and stable report URL in the static
site snapshot. Review the report and page before publishing; this workflow
does not deploy the website. The public page must not generalize host-specific
latencies into an SLO.

`scripts/benchmark.html` is a legacy visualization demo with hard-coded sample
values. It is not connected to the report validator and must not be used as
benchmark evidence.

## Real conversational benchmarks

The local adapters are available in `internal/benchmark`:

- `LoadLoCoMo` reads the official `locomo10.json` conversation/QA layout and
  maps each evidence dialogue ID to one indexed turn. It accepts compound
  evidence references and excludes/counts a question if any reference is
  malformed or unresolved; it never guesses or keeps partial judgments.
- `LoadLongMemEval` reads the official JSON array and maps each evidence
  session ID to one indexed session. Abstention questions (IDs ending in
  `_abs`, or questions without evidence sessions) are counted as excluded.
  Identical repeated copies of a session are collapsed; conflicting content
  under the same session ID is rejected. Retrieval evidence metrics cannot
  score answer abstention.
- `LoadConversationFile` requires a local file path, upstream revision, and
  license label, and records the file SHA-256. It performs no download. The
  original diagnostic fixture `datasets/mira-targeted-v1.json` is separate from
  both public datasets and covers French, English, mixed-language, and code
  queries.

The adapters deliberately do not decode gold `answer` fields. They never put
questions or judgments in the indexed corpus. Every included evidence ID must
resolve to a conversation turn/session; excluded questions are counted in the
dataset report. The resulting `Dataset` keeps queries and judgments separate
from `Memories` for local measurement.

`mira-benchmark evaluate` defaults to `--profile smoke`, which samples one
deterministic query; `--sample-queries N` expands it. Use `--profile full` to
evaluate every eligible query. The separate `--ablation` option supports
`full`, `all`, and an individual `without-<factor>` setting. `all` runs the
full profile, each of the nine single-factor ablations, and query expansion
disabled. Ablations affect only the isolated benchmark application; product
defaults remain unchanged. Each ablation report includes a paired bootstrap
comparison with the full profile.
Reports also contain passage/query encoding samples, application startup time,
process memory, and recall latency samples. `mira-benchmark compare` compares
two compatible full-profile reports (for example MiniLM and a multilingual
candidate) with a paired bootstrap. Dataset, source revision, protocol, and
environment must match.

Example with the default MiniLM lock and the authored diagnostic dataset:

```bash
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset mira-targeted \
  --data-dir benchmarks/datasets \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --profile full \
  --ablation all \
  --out-dir benchmarks/results
```

Use `--model` and `--model-lock` to evaluate the multilingual E5 candidate:

```bash
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset mira-targeted \
  --data-dir benchmarks/datasets \
  --model intfloat/multilingual-e5-small \
  --model-dir benchmarks/data/models/intfloat/multilingual-e5-small \
  --model-lock benchmarks/models/multilingual-e5-small.lock.json \
  --profile full \
  --ablation full \
  --out-dir benchmarks/results
```

After collecting matching `full` reports for the same local corpus and host:

```bash
go run -tags fts5 ./cmd/mira-benchmark compare \
  --baseline benchmarks/results/<minilm-full-report>.json \
  --candidate benchmarks/results/<e5-full-report>.json \
  --out benchmarks/results/model-comparison.json \
  --seed 42 \
  --resamples 10000
```

Pinned local copies of both public corpora and both model artifacts are now
installed under ignored `benchmarks/data/`. The LoCoMo copy is pinned to
`3eb6f2c585f5e1699204e3c3bdf7adc5c28cb376` (SHA-256
`79fa87e90f04081343b8c8debecb80a9a6842b76a7aa537dc9fdf651ea698ff4`,
CC-BY-NC-4.0); the cleaned LongMemEval copy is pinned to
`98d7416c24c778c2fee6e6f3006e7a073259d48f` (SHA-256
`d6f21ea9d60a0d56f34a05b609c79c88a451d2ae03597821ea3d5a9678c3a442`, MIT).
The targeted diagnostic set has full-profile and isolated-ablation reports for
MiniLM and multilingual E5. The stabilization protocol for comparable
full-profile model campaigns uses every eligible query, one warmup, and three
measured repetitions (`--warmups 1 --repetitions 3`). Reports stay local and
contain no conversation, question, or answer text. The earlier E5 disk-space
failure was resolved. The `bench-locomo` target remains the synthetic selector
microbenchmark above.

The verified full LoCoMo MiniLM baseline is
`benchmarks/results/locomo-full-20261029T161513Z.json`: 1,976 eligible queries,
10 excluded queries, and no failures. It reports `Recall@5=0.03279`,
`Recall@10=0.06285`, `Recall@20=0.12470`, `MRR=0.03440`, and
`nDCG@10=0.02893`. This is one exploratory run with one latency sample per
query under the earlier `--warmups 0 --repetitions 1` protocol, not a
production SLO or a model-selection decision. As of 2026-11-16, no complete
LongMemEval MiniLM report is available and no campaign is running. A Linux
attempt decoded the corpus and loaded MiniLM, then was stopped before indexing
or recall when host physical free RAM reached 0.11 GiB; it produced no report.
The full MiniLM/E5 LoCoMo comparison completed on 2026-11-28 and favored
MiniLM on both retrieval quality and latency; an E5 LongMemEval campaign is
not planned. Native Windows MiniLM loading now uses a disposable writable
copy of the pinned embedding repository because Badger v3 does not support
read-only mode on Windows. A native encode produced the expected 384 values
and removed its temporary repository on close. The benchmark command also
needs CGO for its SQLite backend; the local Go environment has CGO disabled,
so its one-query end-to-end check stopped at SQLite initialization.

The full LongMemEval MiniLM run started on 2026-11-28 was stopped on
2026-11-29 after about 21 hours, with 10,873 of 22,407 memories stored and no
report. The default `smoke` profile now samples one deterministic eligible
query and its complete haystack from any supported conversation dataset, uses
zero warmups and one recall, and logs memory/query progress. Increase the
sample with `--sample-queries N`. Use `--profile full` to run every eligible
query. Smoke reports include the sampling method and seed and are diagnostic;
they do not provide full-corpus quality evidence. The five-query smoke report
below predates the one-query default.

Run the smoke profile with:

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
  --profile smoke --sample-queries 1 --ablation full \
  --out-dir benchmarks/results
```

For a broader but still small LongMemEval diagnostic, use `--profile mini`.
It selects ten eligible questions across small, medium, and large haystacks,
keeps every judged evidence session, and adds up to eight deterministic
distractor sessions per question. It uses zero warmups and one recall per
question. Tune the size with `--sample-queries N` and
`--distractors-per-query N`; zero distractors keeps only evidence. The source
corpus is sampled in memory and is not rewritten. Reports record the source and
selected counts, seed, and method, and are named `mini-diagnostic`. Their scores
are for early screening only: removing distractors can make retrieval easier,
so they are not comparable to the full-corpus baseline.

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

On Windows, model loading copies only the embedding repository to a temporary
writable directory and removes it when the embedder closes. The pinned model
files stay unchanged. Build the benchmark with a working CGO toolchain to use
its SQLite backend on Windows.

The full-profile runner requires the exact source revision and license label,
uses pinned local model artifacts, creates disposable SQLite storage, and
writes an aggregate report without conversation/query text:

```bash
go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset locomo \
  --data-dir benchmarks/data/locomo \
  --revision 3eb6f2c585f5e1699204e3c3bdf7adc5c28cb376 \
  --license CC-BY-NC-4.0 \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --model-dir benchmarks/data/models/sentence-transformers/all-MiniLM-L6-v2 \
  --model-lock benchmarks/models/all-MiniLM-L6-v2.lock.json \
  --profile full --ablation full --warmups 1 --repetitions 3 \
  --out-dir benchmarks/results

go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset longmemeval \
  --data-dir benchmarks/data/longmemeval \
  --file longmemeval_s_cleaned.json \
  --revision 98d7416c24c778c2fee6e6f3006e7a073259d48f \
  --license MIT \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --model-dir benchmarks/data/models/sentence-transformers/all-MiniLM-L6-v2 \
  --model-lock benchmarks/models/all-MiniLM-L6-v2.lock.json \
  --profile full --ablation full --warmups 1 --repetitions 3 \
  --out-dir benchmarks/results

go run -tags fts5 ./cmd/mira-benchmark evaluate \
  --dataset mira-targeted \
  --data-dir benchmarks/datasets \
  --model sentence-transformers/all-MiniLM-L6-v2 \
  --model-dir benchmarks/data/models/sentence-transformers/all-MiniLM-L6-v2 \
  --model-lock benchmarks/models/all-MiniLM-L6-v2.lock.json \
  --profile full --ablation all --warmups 1 --repetitions 3 \
  --out-dir benchmarks/results
```

`evaluate` records retrieval quality by query language, repeated recall
latencies, model encoding samples, app startup time, and process memory. The
`all` profile provides the isolated ablation matrix; `compare` produces the
paired model comparison report. No output from a synthetic diagnostic dataset
is evidence of LoCoMo/LongMemEval quality or generated-answer accuracy. Do not
change production defaults based on one local subset; apply the predeclared
quality and performance gates to complete, matched real-corpus reports first.

Obtain datasets only from their upstream sources and follow the terms that
apply to the exact local copy: [LoCoMo's repository and CC BY-NC 4.0
license](https://github.com/snap-research/LoCoMo/blob/main/LICENSE.txt) and the
[LongMemEval repository](https://github.com/xiaowu0162/LongMemEval) / [cleaned
dataset card](https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned).
The cleaned dataset card currently declares MIT; the repository's MIT LICENSE
is for code, so record and verify the dataset-card terms and revision used.
Do not bundle datasets in MIRA or publish derived conversation records. Keep
local copies in ignored `benchmarks/data/`; LoCoMo's noncommercial restriction
does not permit a commercial benchmark run under that license. Do not send
conversation contents to an external answer model or judge.

The future evaluation report must keep annotated questions and gold answers out
of the searchable memory, freeze the exact ingestion/retrieval protocol, and
report retrieval evidence coverage separately from answer quality and latency.
It must record dataset revision and checksum, MIRA commit, model and hash,
backend, host, protocol, and repeated measurements without storing raw
conversation, question, or answer text.

For the planned ablation, compare the full configuration with one-at-a-time
removal of all nine selection factors: relevance (ρ), density (δ), recency (η),
quality (q), belief calibration (β), overlap (σ), session (τ), causal relation
(χ), and optional diversity (υ). Run query expansion on/off as a separate
ablation. Do not change model or ranking defaults based on synthetic results
or a single unreplicated real-data run.

## Comparisons

The first release intentionally has no competitor leaderboard. A meaningful
comparison needs matching data, model, hardware, storage backend, and protocol;
market figures are context, not head-to-head evidence. See
[`docs/MARKET_REFERENCES.md`](../docs/MARKET_REFERENCES.md).
