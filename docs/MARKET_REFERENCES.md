# Market benchmark references

This page records publicly reported competitor measurements as market context.
They must not be compared numerically with either of MIRA's local retrieval
profiles (the synthetic fixture or the conversation datasets) and are never
embedded in a MIRA benchmark report.

## Why there is no leaderboard

MIRA's legacy `make bench-locomo` command is a CBA selector microbenchmark; it
does not run LoCoMo or represent full-system recall. The versioned public
protocol uses a separate synthetic fixture of 20 memories, 6 queries, and 8
judgments, with no LLM call. MIRA's published reports measure retrieval, not
end-to-end answer quality. Published competitors commonly
measure end-to-end answer quality using a particular hosted model, prompt,
judge, managed service, data split, and retrieval budget. Comparing their
seconds or accuracy percentages directly would be misleading.

## Published references

| System | Source protocol | Published result | Interpretation |
|---|---|---|---|
| MIRA (synthetic) | Versioned retrieval-quality and component-performance protocol; 20 memories, 6 queries, 8 judgments | Recall@5 1.000, MRR 0.917 (official report, 0.9.1) | The fixture checks protocol and regressions; it is not LoCoMo, general answer-quality evidence, or a competitor score. |
| MIRA (LoCoMo v0.9.0 baseline, local/unpublished) | Retrieval-only adaptation of `locomo10.json`; 5,882 turns, 1,976 eligible QA, 2,800 judgments, 1024-token budget, 0 warmups / 1 repetition | **Before the recall fixes:** recall@5 0.033, recall@10 0.063, MRR 0.035, nDCG@10 0.029 | Diagnostic only. That run indexed turn text without session dates or image captions. |
| MIRA (LoCoMo post-fix, aggregate snapshot published) | Same dataset and protocol, release commit `92f38a3`, report validated with `mira-benchmark validate` | recall@5 0.205, recall@10 0.299, recall@20 0.382, MRR 0.150, nDCG@10 0.172 | Aggregate metrics and provenance only; no conversation text or per-query data is published. Session dates and image captions are retained, output is ranked by final score, and a share of the budget is reserved for high-score candidates. These are retrieval scores, not answer accuracy, and are not comparable to hosted end-to-end figures. The release run used a single repetition and no warmups; recall p50 was 459 ms. |
| Mem0 managed platform | LoCoMo, single-pass retrieval, top-200 budget | Score 92.5; mean 6,956 tokens; p50 0.88 s | Vendor-managed, end-to-end score. The authors state that managed optimizations are not identical to the open-source SDK. |
| Mem0 managed platform | LongMemEval, same managed stack | Score 94.4; mean 6,800 tokens; p50 1.09 s | Same caveat: not a local SDK or retrieval-only measurement. |
| Zep | LongMemEval, GPT-4o, hosted Zep service | 71.2% score; 2.58 s; 1.6K average context tokens | The paper reports a remote service and GPT-4o answer evaluation, unlike MIRA's local retrieval measurement. |
| Letta | Archived leaderboard harness | No current published LoCoMo/LongMemEval score retained here | The harness requires provider API keys and an LLM judge; code availability is not a measured result. |

Sources: [Mem0 README](https://github.com/mem0ai/mem0/blob/main/README.md),
[Mem0 research page](https://mem0.ai/research),
[Zep LongMemEval study](https://blog.getzep.com/content/files/2025/01/ZEP__USING_KNOWLEDGE_GRAPHS_TO_POWER_LLM_AGENT_MEMORY_2025011700.pdf),
and [Letta's archived leaderboard](https://github.com/letta-ai/letta-leaderboard).

## Fair comparison protocol, if commissioned later

1. Pin each product version and record the exact commit or container digest.
2. Use the same dataset split, answer model, embedding model, prompt, token
   budget, machine, and warm-up policy for every system.
3. Run at least five repetitions for each published latency and publish raw outputs, percentiles, token
   accounting, failures, and confidence intervals.
4. Report retrieval-only latency separately from ingestion, LLM answer latency,
   and LLM-as-a-judge accuracy.
5. Treat LoCoMo results carefully: its public scoring methodology has been
   disputed, so retain scripts and raw answers for audit.

Until that protocol has been executed, MIRA makes no performance or accuracy
claim against Mem0, Zep, or Letta.
