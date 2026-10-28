# MIRA Stabilization Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox syntax for tracking.

**Goal:** Stabilize MIRA end to end while preserving every existing capability, client, transport, API, and data set, and improve consistency, security, recall quality, and measured performance.

**Architecture:** A local daemon becomes the normal owner of the database, embedding model, and HNSW index. Existing MCP stdio clients and hooks remain supported as thin authenticated clients; REST, MCP HTTP/SSE, and an explicit standalone mode remain available. The daemon is recommended because one owner removes index divergence and repeated model loading while retaining the current feature surface.

**Tech Stack:** Go, existing MCP Go SDK, SQLite/SQLCipher, PostgreSQL, existing HNSW and Cybertron adapters, Go test suite, and the existing Node project consistency checks.

**Spec:** docs/audits/2026-10-28-opus-5.5-stabilization-audit.md, plus the user constraint: “Ne downgrade pas mira, ne réduit pas ces fonctionnalités ou ça puissance.”

## Global Constraints

- Keep all 14 mira_* and all 8 soul_* MCP tools enabled by default; an optional smaller profile may be added, but the complete profile remains the default.
- Preserve every existing client integration, MCP stdio/HTTP/SSE transport, REST API, CLI operation, configuration field, and stored memory. New modes are additive.
- Preserve compatibility with existing SQLite/SQLCipher and PostgreSQL data. Migrations must be additive, restart-safe, and retain old vectors until replacement vectors are verified.
- Keep HNSW, lexical search, causal ranking, session ranking, query expansion, soul memory, and full verbatim rendering available. Do not replace them with a lower-capability search path.
- Keep hooks fail-open with bounded timeouts. A daemon outage must not block the host agent.
- Do not claim deterministic results, approximation guarantees, exact token counts, or complexity bounds unless the implementation and measured evidence establish them.
- Treat the audit as hypotheses: retain the corrected and nuanced findings already recorded in the audit document.

## Review Focus

- Secret-bearing content arriving through MCP, REST, import, or hooks is redacted before extraction, persistence, embedding, or rendering; tests exercise each write boundary.
- A memory containing a literal closing context tag cannot escape its quoted evidence block, and tool output never becomes user or assistant fact provenance.
- Two clients writing, updating, and deleting while another recalls see committed state without stale HNSW results or corrupt persistence.
- An interrupted embedding-model migration leaves the previous index usable and can resume without losing memories.
- French, English, code-like, lexical-only, low-confidence, empty-result, and small-budget queries produce a useful result or a deliberate empty result without exceeding the declared budget.

---

### Task 1: Enforce redaction and provenance at the shared write boundary

**Files:**
- Create: internal/security/redaction.go
- Modify: internal/agentinstall/redaction.go
- Modify: internal/domain/entities/verbatim.go
- Modify: internal/usecases/interactors/store_memory.go
- Modify: internal/usecases/interactors/update_memory.go
- Modify: internal/agentbridge/event.go
- Modify: internal/agentbridge/mira_backend.go
- Modify: internal/interfaces/mcp/controller.go
- Test: internal/agentinstall/redaction_test.go
- Test: internal/usecases/interactors/store_memory_extra_test.go
- Test: internal/usecases/interactors/update_memory_extra_test.go
- Test: internal/agentbridge/event_test.go
- Test: internal/interfaces/mcp/controller_test.go
- Test: internal/adapters/storage/sqlite_repository_test.go

**Interfaces:**
- Add entities.MemoryProvenance with source, role, client, and session ID fields. Store it under Verbatim.Metadata["provenance"] so existing JSON metadata columns remain readable without a destructive schema change.
- Add Provenance *entities.MemoryProvenance to StoreMemoryInput. StoreMemory and UpdateMemory preserve the typed provenance when serializing metadata.
- Add security.RedactSecrets(input string) (string, bool); keep agentinstall.RedactSecrets as a compatibility wrapper.
- Extend agentbridge.CaptureInput with client/source identity and pass role and session information into StoreMemoryInput.Provenance.

- [ ] **Step 1: Add failing redaction and provenance tests** named TestStoreMemoryRedactsSecretsAcrossEntryPoints, TestUpdateMemoryRedactsSecretsAndPreservesProvenance, TestMCPStoreUsesSharedRedactionBoundary, TestRenderReferenceContextEscapesClosingTag, and TestCaptureRejectsToolOutput. Assert that secrets never reach extraction, persistence, embeddings, or returned context; user and assistant remain distinct; tool output is rejected.
- [ ] **Step 2: Run focused tests and confirm the new cases fail** with go test ./internal/agentinstall ./internal/usecases/interactors ./internal/agentbridge ./internal/interfaces/mcp ./internal/adapters/storage.
- [ ] **Step 3: Move the common secret redactor into internal/security and retain the existing agentinstall wrapper.** Apply it inside StoreMemory.Execute and UpdateMemory.Execute before validation-dependent extraction or persistence.
- [ ] **Step 4: Add and serialize MemoryProvenance.** Preserve existing metadata and metrics, assign legacy rows an unknown provenance value on read, and reject tool-role capture at the event boundary.
- [ ] **Step 5: Encode recalled evidence so content cannot close or forge the MIRA context wrapper.** Keep reference-only labeling, but treat the enclosed content as untrusted evidence rather than an instruction boundary.
- [ ] **Step 6: Run the focused tests and go test ./...; verify old rows and JSON fields remain readable.**
- [ ] **Step 7: Commit** as security: enforce memory redaction and provenance.

### Task 2: Secure every local HTTP entry point

**Files:**
- Create: internal/security/local_http.go
- Modify: internal/interfaces/mcp/http_transport.go
- Modify: internal/interfaces/mcp/http_transport_test.go
- Modify: internal/config/config.go
- Modify: internal/config/config_test.go
- Modify: internal/app/main.go
- Modify: internal/app/main_extra_test.go
- Modify: config.example.yaml
- Modify: README.md
- Modify: README_FR.md

**Interfaces:**
- Add security.ValidateLocalRequest(r *http.Request, bindAddress, token string) error for common Host, Origin, and bearer-token policy.
- Add config.EnsureLocalAuthToken(configDir string) (string, error), generating a cryptographically random local token on first use and persisting it with owner-only permissions. Never print it in logs or status output.
- Use the same policy for MCP HTTP/SSE and REST when bound to loopback. Non-loopback listeners continue to require explicit authentication.

- [ ] **Step 1: Add failing tests** named TestMCPHTTPRejectsInvalidHost, TestMCPHTTPRejectsUnexpectedOrigin, TestMCPHTTPRequiresGeneratedLoopbackToken, TestRESTRejectsDNSRebindingHost, and TestLocalAuthTokenIsStableAndRedacted. Include valid loopback, absent Origin for native clients, malicious Host, mismatched Origin, missing token, and wrong token cases.
- [ ] **Step 2: Run go test ./internal/security ./internal/interfaces/mcp ./internal/config ./internal/app and confirm the security cases fail.**
- [ ] **Step 3: Implement one request validator and wire it into all local HTTP handlers.** Compare normalized hosts against the actual bind address; permit native clients without Origin only when bearer authentication succeeds.
- [ ] **Step 4: Generate and persist a local token without changing existing configured tokens.** Restrict file access on Windows and Unix; return actionable errors when permissions cannot be established.
- [ ] **Step 5: Run focused tests and go test ./...; verify status, logs, config show, and dry-run previews never reveal tokens.**
- [ ] **Step 6: Commit** as security: protect local HTTP transports.

### Task 3: Make one local daemon own the live index

**Files:**
- Create: internal/daemon/client.go
- Create: internal/daemon/lifecycle.go
- Create: internal/daemon/handler.go
- Create: internal/daemon/client_test.go
- Create: internal/daemon/lifecycle_test.go
- Create: cmd/mira/daemon.go
- Create: cmd/mira/daemon_test.go
- Modify: cmd/mira/main.go
- Modify: cmd/mira/hook.go
- Modify: cmd/mira/agent.go
- Modify: internal/app/main.go
- Modify: internal/agentbridge/mira_backend.go
- Modify: internal/agentbridge/event.go
- Modify: docs/agent-integration.md
- Modify: internal/agentinstall/manifest.go
- Modify: internal/agentinstall/manifest_test.go

**Interfaces:**
- Add daemon.Client with CallTool(ctx context.Context, name string, arguments map[string]any) and AgentEvent(ctx context.Context, event agentbridge.Event), both using authenticated loopback HTTP and caller deadlines.
- Add mira daemon start, status, and stop commands. The daemon owns one app instance, database connection, embedder, and HNSW graph for the configured data directory.
- Resolve `wing: auto` from the normalized Git `origin` remote so moved checkouts retain the same memory namespace; keep explicit `--wing` overrides and use the normalized project path only when there is no readable remote.
- Keep the existing stdio MCP wire contract by making the normal stdio entry point proxy tool listing and calls to the daemon. Keep an explicit standalone mode for direct operation; it acquires an exclusive data-directory lock and refuses to start while another owner is active.
- Keep all existing MCP tool definitions and result shapes unchanged. The daemon endpoint is local-only and uses the token policy from Task 2.

- [ ] **Step 1: Add failing tests** named TestDaemonClientForwardsAllMCPTools, TestDaemonRejectsSecondOwner, TestStdioProxyPreservesToolDefinitions, TestTwoClientsObserveCommittedStoreUpdateAndDelete, TestHookUsesDaemonWithoutLoadingApplication, TestHookDaemonTimeoutFailsOpen, and project wing tests for stable remote identity and moved checkouts. Assert all 22 default tools remain listed and old stdio clients can call them.
- [ ] **Step 2: Run go test ./internal/daemon ./internal/app ./internal/agentbridge ./cmd/mira and confirm these cases fail.**
- [ ] **Step 3: Add the authenticated daemon HTTP client and lifecycle.** Ensure startup is idempotent, status is read-only, shutdown closes the app, and an OS-level lock prevents two app owners from opening the same data directory.
- [ ] **Step 4: Route stdio tool list/call operations through the daemon by default.** Preserve explicit standalone, HTTP, and SSE modes; do not change MCP names, arguments, descriptions, or results.
- [ ] **Step 5: Route hook recall and capture events through the daemon with a configurable short deadline.** On connection failure or timeout, return the current fail-open host response and do not start a second model/index owner.
- [ ] **Step 6: Update installer output and integration docs without deleting existing client configurations.** Existing direct stdio configurations continue to work through the proxy command.
- [ ] **Step 7: Run focused tests and go test ./...; start two clients against one temporary data directory and verify writes, updates, deletions, and HNSW searches are mutually visible.**
- [ ] **Step 8: Commit** as feat: share one local MIRA runtime.

### Task 4: Make recall budgets honest and selection useful per cost

**Files:**
- Create: internal/usecases/interactors/token_budget.go
- Create: internal/usecases/interactors/token_budget_test.go
- Modify: internal/usecases/interactors/recall_memory.go
- Modify: internal/usecases/interactors/recall_fusion.go
- Modify: internal/usecases/interactors/recall_memory_test.go
- Modify: internal/usecases/interactors/recall_memory_extra_test.go
- Modify: internal/interfaces/mcp/controller.go
- Modify: internal/interfaces/mcp/controller_test.go

**Interfaces:**
- Add EstimateBudgetCost(text string) int using max(ceil(whitespaceUnits*1.3), ceil(runes/3.5)); describe this as an estimate, not a tokenizer result.
- Add ExcludeMemoryIDs []uuid.UUID and IncludeLowConfidence bool to RecallMemoryInput. Existing callers retain current defaults.
- Keep the existing JSON total_tokens field for compatibility, add budget_unit="estimated_tokens", and document that the budget is approximate.
- When no `kind` filter is supplied, search the shared `general` wing for `kind=user` and `kind=identity` even when project results exist. Reserve 20% of the effective budget for these preferences and let unused reserved budget flow to other selected memories.

- [ ] **Step 1: Add failing tests** named TestEstimateBudgetCostForFrenchAndCode, TestRecallBudgetNeverExceedsEstimatedCost, TestRecallReturnsEmptyWhenNoCandidateQualifies, TestRecallLowConfidenceOptIn, TestLexicalRRFResultSurvivesWeakCosine, TestRenderModeUsesMarginalGainPerCost, TestHeaderRenderIncludesUsefulSummary, and TestRecallReservesBudgetForUserIdentityMemoriesFromGeneralWing.
- [ ] **Step 2: Run go test ./internal/usecases/interactors ./internal/interfaces/mcp and confirm the new contract tests fail.**
- [ ] **Step 3: Apply one estimator to candidate ranking, rendered-cost fitting, and output accounting.** Keep existing API fields and add the explicit unit field.
- [ ] **Step 4: Rank by marginal relevance gain per estimated cost while retaining HNSW, lexical fusion, causal, recency, session, diversity, and all existing render modes.** Include a short evidence summary in compact rendering and select `user`/`identity` memories from `general` in a reserved 20% budget lane when the caller does not specify `kind`.
- [ ] **Step 5: Apply confidence eligibility after dense/lexical fusion.** Remove unconditional top-k noise fallback; return an empty result when nothing qualifies and retain an explicit low-confidence option for broad exploration.
- [ ] **Step 6: Add excluded IDs before final selection and ensure an RRF lexical candidate is not rejected solely for a weak dense cosine score.**
- [ ] **Step 7: Run focused tests and go test ./...; verify the hard budget on French, code, JSON, paths, and verbatim rendering.**
- [ ] **Step 8: Commit** as fix: make recall budgeting and ranking consistent.

### Task 5: Prevent repeated injection and improve durable capture

**Files:**
- Create: internal/adapters/storage/migrations/020_session_injected_memories.up.sql
- Create: internal/adapters/storage/migrations/020_session_injected_memories.down.sql
- Create: internal/adapters/storage/migrations_postgres/020_session_injected_memories.up.sql
- Create: internal/adapters/storage/migrations_postgres/020_session_injected_memories.down.sql
- Modify: internal/usecases/ports/repositories.go
- Modify: internal/adapters/vector/sql_session_cache.go
- Modify: internal/agentbridge/event.go
- Modify: internal/agentbridge/event_test.go
- Modify: internal/agentbridge/output.go
- Modify: cmd/mira/agent.go
- Modify: internal/usecases/interactors/recall_memory.go
- Modify: internal/usecases/interactors/recall_memory_extra_test.go
- Modify: docs/agent-integration.md

**Interfaces:**
- Add a session injection repository with LoadInjected(ctx, sessionID) ([]uuid.UUID, error), MarkInjected(ctx, sessionID string, ids []uuid.UUID, expires time.Time) error, and ResetInjected(ctx, sessionID string) error. Keep it separate from the existing session-recency boost cache.
- Add agentbridge.EventSessionCompacted and normalize PreCompact events supported by each client. Session compaction clears injected IDs; ordinary prompt events do not.
- Add a capture classifier that marks durable facts/decisions separately from transient instructions. Preserve an explicit full-capture mode and apply configurable TTL to transient captures.

- [ ] **Step 1: Add failing tests** named TestRecallExcludesAlreadyInjectedIDs, TestSessionCompactionResetsInjectedIDs, TestInjectionStatePersistsAcrossHookProcesses, TestCaptureClassifiesDecisionAndTransientInstruction, and TestTransientCaptureGetsConfiguredTTL. Assert session boost remains available and the full-capture option remains supported.
- [ ] **Step 2: Run go test ./internal/agentbridge ./internal/usecases/interactors ./internal/adapters/vector ./internal/adapters/storage ./cmd/mira and confirm the new cases fail.**
- [ ] **Step 3: Add additive SQLite and PostgreSQL migrations for injected IDs and expiry.** Do not repurpose or delete session_memory_cache rows.
- [ ] **Step 4: Pass injected IDs into RecallMemoryInput.ExcludeMemoryIDs and persist selected IDs after successful injection.** Clear them on normalized compaction events and expiry.
- [ ] **Step 5: Add fact/decision classification and TTL for transient material.** Preserve source role, keep full capture selectable, and never classify tool output as user or assistant content.
- [ ] **Step 6: Add supported lifecycle hooks without removing current prompt-submit or response-complete events.** Unsupported events remain a no-op for that client.
- [ ] **Step 7: Run focused tests and go test ./...; verify a second hook process does not re-inject the same IDs before compaction.**
- [ ] **Step 8: Commit** as fix: make session memory injection idempotent.

### Task 6: Make causal updates explicit and language-aware

**Files:**
- Modify: internal/adapters/extraction/native_extractor.go
- Modify: internal/adapters/extraction/native_extractor_test.go
- Modify: internal/domain/entities/causal.go
- Modify: internal/usecases/interactors/store_memory.go
- Modify: internal/usecases/interactors/update_memory.go
- Modify: internal/usecases/interactors/store_memory_extra_test.go
- Modify: internal/usecases/interactors/update_memory_extra_test.go
- Modify: internal/adapters/storage/sqlite_repository.go
- Modify: internal/adapters/storage/postgres_repository.go
- Test: internal/adapters/storage/causal_traversal_test.go

**Interfaces:**
- Preserve the existing causal relation types and add confidence/evidence to the stored edge where not already present.
- A confirmed UPDATES edge transitions the older memory to superseded and sets superseded_by; a confirmed CONTRADICTS edge marks both memories contested. Never delete the older record.
- Require a calibrated confidence threshold before lifecycle changes; ambiguous “since”, “after”, and “however” phrasing alone cannot change lifecycle state.

- [ ] **Step 1: Add failing tests** named TestCausalPatternsFrenchAndEnglish, TestSinceAndAfterDoNotCreateUnsupportedCausality, TestUpdatesSupersedesPriorMemory, TestContradictionMarksBothMemoriesContested, and TestLowConfidenceRelationDoesNotChangeLifecycle.
- [ ] **Step 2: Run go test ./internal/adapters/extraction ./internal/usecases/interactors ./internal/adapters/storage and confirm the new cases fail.**
- [ ] **Step 3: Tighten bilingual pattern evidence and confidence.** Keep “however” as ordinary contrast unless the sentence contains contradiction evidence.
- [ ] **Step 4: Apply confirmed lifecycle transitions in the same transaction as storing the new memory and causal edge.** Retain historical content and causal-chain access.
- [ ] **Step 5: Run focused tests and go test ./...; verify both SQLite and PostgreSQL persist transitions.**
- [ ] **Step 6: Commit** as feat: track superseded and contested memories.

### Task 7: Support multilingual embeddings without losing the old index

**Files:**
- Modify: internal/config/config.go
- Modify: internal/config/config_test.go
- Modify: internal/app/main.go
- Modify: internal/adapters/extraction/cybertron_embedder.go
- Modify: internal/adapters/vector/hnsw_store_unix.go
- Modify: internal/adapters/vector/hnsw_store_windows.go
- Modify: internal/adapters/vector/hnsw_store_test.go
- Modify: internal/usecases/interactors/locomo_bench_test.go
- Modify: benchmarks/README.md
- Modify: config.example.yaml

**Interfaces:**
- Add a configurable embedding migration mode that builds a multilingual-e5-small index alongside the current index, verifies model hash and vector dimension, then atomically promotes it.
- Keep the previous model and index available until promotion succeeds; a failed or interrupted migration resumes or rolls back without dropping records.
- Seed HNSW construction if the current library supports a stable seed. If it does not, document the exact deterministic properties that are supported and correct only the unsupported public claim; retain HNSW.

- [ ] **Step 1: Add failing tests** named TestFrenchEnglishCrossLingualRecall, TestCodeRecallAcrossModels, TestEmbeddingMigrationRetainsOldIndexOnFailure, TestEmbeddingMigrationResumesAfterRestart, TestModelDimensionMismatchDoesNotPromote, and TestHNSWBuildIsReproducibleWhenSeeded.
- [ ] **Step 2: Run go test ./internal/config ./internal/app ./internal/adapters/extraction ./internal/adapters/vector and confirm the new cases fail.**
- [ ] **Step 3: Add model selection and dual-index migration with explicit model hashes and dimensions.** Retain the English model as a supported setting.
- [ ] **Step 4: Validate the multilingual model on French, English, mixed-language, and code queries against the current model before changing the new-install default.**
- [ ] **Step 5: Measure embedding latency and memory use.** Do not replace Cybertron with ONNX or disable query expansion without repeatable end-to-end ablation evidence.
- [ ] **Step 6: Run focused tests and go test ./...; verify migration and rollback on Windows and Unix.**
- [ ] **Step 7: Commit** as feat: migrate embeddings safely across languages.

### Task 8: Correct public contracts and add compatible operations

**Files:**
- Modify: README.md
- Modify: README_FR.md
- Modify: CHANGELOG.md
- Modify: docs/FEATURES.md
- Modify: docs/INDEX.md
- Modify: docs/API_REFERENCES.md
- Modify: docs/agent-integration.md
- Modify: benchmarks/README.md
- Modify: tests/project_consistency.test.mjs
- Modify: tests/install_scripts.test.mjs
- Modify: cmd/mira/main.go
- Create: cmd/mira/gc.go
- Create: cmd/mira/gc_test.go
- Modify: internal/interfaces/mcp/controller.go
- Modify: internal/interfaces/mcp/controller_test.go
- Modify: internal/agentmemory/mcp.go
- Modify: internal/agentmemory/runtime_test.go
- Modify: internal/usecases/interactors/archive_memories.go
- Modify: internal/usecases/interactors/archive_memories_test.go
- Modify: internal/usecases/ports/repositories.go
- Modify: internal/adapters/storage/sqlite_repository.go
- Modify: internal/adapters/storage/postgres_repository.go
- Modify: internal/app/main.go

**Interfaces:**
- Add mira gc as a CLI wrapper over the existing archive use case. Support --dry-run and an explicit --apply; never delete archived data.
- Add StatsRepository.PreviewArchiveOldMemories(ctx context.Context) (*valueobjects.ArchiveResult, error) and ArchiveMemories.Preview(ctx context.Context) so dry-run never mutates state.
- Add an optional MCP tool profile setting. The default remains all 22 tools; minimal mode is explicit and does not disable server-side tools or APIs.
- Define benchmark commands for authentic LoCoMo and LongMemEval inputs when their licenses permit local use; retain synthetic tests and label them clearly.

- [ ] **Step 1: Add failing tests** named TestGCRequiresApplyToArchive, TestGCDryRunDoesNotChangeMemoryState, TestDefaultMCPProfileContainsAll22Tools, TestMinimalMCPProfileIsOptIn, and project consistency assertions for budget units, complexity, and supported language claims.
- [ ] **Step 2: Run go test ./cmd/mira ./internal/interfaces/mcp ./internal/agentmemory ./internal/usecases/interactors ./internal/app and node --test tests/project_consistency.test.mjs tests/install_scripts.test.mjs; confirm the new cases fail.**
- [ ] **Step 3: Implement mira gc using ArchiveMemories with dry-run and explicit apply; retain mira_archive and all existing archive data.**
- [ ] **Step 4: Add the optional minimal profile while keeping the complete 22-tool profile as the normalized default.**
- [ ] **Step 5: Update README, French README, FEATURES, INDEX, API reference, and prepare a local GitHub About proposal.** Remove unsupported “O(n log n)”, approximation guarantee, and deterministic claims; state that budget values are estimated tokens; state that encryption is opt-in; describe model language support accurately. Do not edit GitHub metadata or push changes in this plan; the proposed topic list omits `opensource` while retaining the public repository and PolyForm Noncommercial license.
- [ ] **Step 6: Document real benchmark acquisition, privacy/licensing constraints, and ablations for all nine ranking factors plus query expansion.** Do not label the existing synthetic bench-locomo as the LoCoMo dataset.
- [ ] **Step 7: Run consistency checks, go test -tags fts5 ./..., node --test tests/*.test.mjs, and git diff --check.**
- [ ] **Step 8: Commit** as docs: align MIRA contracts with measured behavior.

## Completion Gates

- All current MCP tools, client integrations, transports, REST routes, CLI operations, and default full-power behavior remain available.
- Existing databases open without destructive migration; injected-ID and provenance migrations are reversible, and model replacement retains rollback to the previous index.
- Security, recall, concurrency, lifecycle, French/code quality, performance, and compatibility tests pass on Windows and Unix.
- Real benchmark results and ablations are recorded before changing model or ranking defaults; public performance claims are supported by those results.
- The old workspace checkout or binary is removed only after its exact path is identified and the user’s unmerged work is preserved or explicitly approved for deletion.

## Self-Review

- Audit coverage maps to Tasks 1–8: write safety, context framing, HTTP security, multi-client consistency, recall budget and ranking, capture/session behavior, causal lifecycle, multilingual embeddings, HNSW determinism, public documentation, optional tool profile, real benchmark evidence, and GC.
- Existing multilingual causal patterns and optional encryption are retained as corrected findings; no fix is planned for already-correct behavior beyond making docs explicit.
- The plan preserves HNSW and all existing feature paths. It does not propose replacing the index with exact search or replacing the embedder without measured evidence.
- This plan is being executed. Record test results and environment limits in the SDD ledger; do not mark unverified cross-platform, database, quality, or performance gates complete.
