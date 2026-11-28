# MIRA Stabilization Run Log

Date: 2026-11-14
Repository: C:\workspace\mira

## Baseline

- Branch: main; checkout normal, not a linked worktree.
- HEAD: b6515a715fb4b98d3f45006ff252f7d00a0f0871.
- origin/main: 907af17968011d78a6cc5741f0550bd72e3fec41; local branch is 11 commits ahead.
- Worktree: 60 tracked files changed, approximately 2,070 insertions and 463 deletions; the diff includes one deleted script and many untracked files.
- Toolchain: Go 1.27.0, Windows/amd64, CGO_ENABLED=0.
- Existing bin/mira.exe was built from 907af179 with CGO_ENABLED=0; it is not used as evidence for the current source.
- No tests were run during Task 1; current CGO=0 does not validate SQLite.

## Change inventory

The 11 local commits already contain credential redaction and provenance, local HTTP/Origin/Host hardening, shared daemon ownership, recall budget/ranking corrections, idempotent session injection, superseded/contested memory lifecycle, GC and Windsurf transcript handling, and transactional embedding migration work.

The uncommitted tracked and untracked changes are grouped as follows:

- Embeddings and compatibility: E5 encoder, model locks, compatibility state/gates, migration and health changes with unit/integration tests.
- Runtime, CI and integrations: daemon integration coverage, Windows local-auth changes, HTTP/SSE lifecycle changes, storage integration tests, and CGO/SQLite/PostgreSQL workflow changes.
- Benchmarks: conversation dataset loaders, ablations, paired bootstrap/comparison, report schema/validation, model preparation and performance measurements; local corpora/models remain ignored.
- Documentation and tooling: benchmark guide/schema updates, runtime/quality specs and plans, targeted diagnostic fixture, consistency checks, and removal of the old snapshot wrapper.

## Local data safeguards

git check-ignore -v confirmed the local LoCoMo corpus, LongMemEval corpus, both downloaded model weights, benchmark JSON results, and .mira/mira.db are ignored. git ls-files -- benchmarks/data .mira returned no tracked files. During Task 1, no raw corpus or database content was read or copied. Later bounded LongMemEval diagnostics created temporary local samples; they emitted no conversation text and were deleted after collecting aggregate counts.

## Snapshot exporter review

The deleted scripts/export_benchmark_snapshot.go only read a report and delegated to benchmark.ExportSiteSnapshot. The current mira-benchmark export-site command calls the same validated export path in internal/benchmark/command.go; it validates official-report requirements before writing. Existing TestExportSiteSnapshotChecksumProvenance and invalid-report coverage exercise the shared exporter. The old wrapper is redundant; retain the command and its validation tests.

## Task 1 outcome

Inventory complete. No production source, corpus, model, database, or commit history was changed by this task. Git reports LF-to-CRLF conversion warnings for several modified files; these are separate from whitespace errors.

## Validation update — 2026-11-14

- Embedding compatibility/migration packages passed with CGO and FTS5 under Linux: `go test -tags fts5 ./internal/app ./internal/adapters/extraction ./internal/usecases/interactors ./pkg/mira -count=1`. The added compatibility tests cover unavailable models, repository read errors, zero/nil vector coverage, reopening after interruption, and persisted HNSW replacement failure.
- Runtime/security packages passed under Linux/CGO: `go test -tags fts5 ./cmd/mira ./internal/daemon ./internal/agentbridge ./internal/interfaces/mcp ./internal/interfaces/rest ./internal/config ./internal/security -count=1`.
- Recall/lifecycle packages passed under Linux/CGO: `go test -tags fts5 ./internal/usecases/interactors ./internal/interfaces/mcp ./internal/agentbridge ./internal/adapters/vector ./internal/adapters/storage ./internal/domain/... ./cmd/mira -count=1`.
- With Docker available, the disposable pgvector container passed readiness and the required PostgreSQL embedding round-trip test. The full Linux suite passed with CGO/FTS5, race detection, and both SQLite and PostgreSQL required: `go test -p 1 -tags fts5 -race ./...`. Node tests passed: 9 passed, 0 failed, 0 skipped.
- At the initial run, Windows CGO/SQLite validation was not run: MSYS2/OpenSSL and a CGO compiler were unavailable; the attempted Chocolatey installation could not obtain its system package lock. The 2026-11-16 follow-up below supplies native Windows evidence.
- Both local corpus SHA-256 values and all nine locked model artifact hashes matched their manifests. The existing full LoCoMo MiniLM report and the existing targeted MiniLM/E5 comparison report validate. The comparison is diagnostic and does not support changing the default model.
- Two serial, time-bounded LongMemEval diagnostics produced no report. A one-query sample comprised 53 sessions, 550 turns, and 485,494 text characters; the evaluator remained CPU intensive and exited before report generation. The exact termination cause was not confirmed because WSL cgroup counters became inaccessible. The full corpus campaign was not started.
- Temporary diagnostic samples were removed. No change was made to the local source corpus, downloaded models, or `.mira` database. `git diff --check` exited 0; Git printed only its existing LF/CRLF conversion notices.
- The tree remains `main`, 11 commits ahead of `origin/main`, with the pre-existing user changes intact. No commit was created because Git author identity is unset; no identity was invented.

## Follow-up — 2026-11-16 (native Windows)

- MSYS2 was available at `C:\tools\msys64`; UCRT64 GCC 16.2.0 and OpenSSL 4.1.0 were installed there for this validation.
- The complete native Windows suite passed: `go test -tags fts5 ./...`, with `CGO_ENABLED=1`, `MIRA_REQUIRE_SQLITE=1`, UCRT64 `CC`, `CGO_CFLAGS`, and `CGO_LDFLAGS`. SQLite was required, so a skipped SQLite integration could not count as success.
- A second uncached Windows run passed all packages with both `MIRA_REQUIRE_SQLITE=1` and `MIRA_REQUIRE_POSTGRES=1`, using a temporary pgvector container and a database named `mira_test`. The container had no persistent volume and was removed after the run.
- `node --test tests/*.test.mjs` passed (9 passed, 0 failed, 0 skipped). All 24 JSON reports already present in `benchmarks/results` passed `mira-benchmark validate`.
- A representative Windows/amd64 `mira` binary was built in the system temporary directory, executed with `--version`, inspected with `go version -m`, and removed. It reported MIRA 0.8.6, Go 1.27.0, `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=1`, the `fts5` tag, and revision `b6515a715fb4b98d3f45006ff252f7d00a0f0871`; `vcs.modified=true`, so this is not a final clean-commit artifact.
- `git diff --check` and `git diff --cached --check` exited 0; Git emitted only the existing LF/CRLF conversion notices. `git ls-files -- benchmarks/data .mira` returned no tracked local corpus or database files. Temporary binaries were removed and the pre-existing dirty worktree remains intact.
- Benchmark attempts: native Windows decoded the local LongMemEval file, then Cybertron failed to open its read-only disk store because that mode is unsupported on Windows. In Linux, the benchmark runner validated an existing report; a full MiniLM attempt decoded the corpus and loaded the model, but was stopped before memory indexing/recall when physical free RAM reached 0.11 GiB (6 GiB container limit; 5.06 GiB virtual memory free). No LongMemEval report was written. The container was removed; host physical free RAM later recovered to 2.45 GiB.
- Resource/cleanup record: the corpus is 277,383,467 bytes and the loader materializes its decoded contents. Before the run, Windows had 15.9 GiB physical memory total and 3.3 GiB free. `go clean -testcache` and the unlinked `mira-go-buildcache`/`mira-go-modcache` Docker volumes were cleaned; the unused `golang:1.25-bookworm` image was removed. The `pgvector/pgvector:pg16` image and `mira_mira-postgres-data` volume were kept. There are no active containers; report timestamps are unchanged. The full campaign remains deferred until the host has substantially more free physical RAM and the parser/model memory peak is diagnosed.
- Documentation follow-up: the changelog now has draft `Unreleased` notes without a version bump; `docs/INDEX.md` distinguishes 13 `/api/v1` routes from public `/openapi.json`. The benchmark guide and evaluation plan no longer describe LongMemEval as running; they record that no complete report exists and use the planned 1-warmup/3-repetition protocol for future comparable campaigns. The existing LoCoMo report remains identified as an earlier 0/1 exploratory run.
- The runtime plan now records the local Linux/SQLite/PostgreSQL and Windows CGO/SQLite passes separately from the still-unrun remote GitHub Actions matrix.

## Follow-up — 2026-11-27 (local finalization)

- Branch/workspace audit: the only local branch is `main`, 11 commits ahead of `origin/main` (`907af17968011d78a6cc5741f0550bd72e3fec41`); there is no local `master`. `git worktree list` contains only `C:/workspace/mira`, and `.worktrees` is empty. GitHub metadata confirmed `origin/main`; `git fetch --all --prune` could not resolve DNS. No remote mutation was attempted.
- Data/tmp audit: `benchmarks/data/`, `benchmarks/results/`, `benchmarks/models/`, `.mira/`, and benchmark model/workspace caches are ignored; `git ls-files -- benchmarks/data .mira` is empty. The diagnostic LongMemEval sample created during this run was deleted. `tmp/` contains Go caches and older October logs/scripts; those pre-existing files were preserved.
- Local Git author identity was supplied by the user: `benoitpetit <110.benp@gmail.com>` from the connected GitHub profile. No global Git config was changed. At the time of this snapshot no commit or push had been made; three functional/audit commits and a final documentation-only verification commit were created later. No push has been made.
- Windows targeted run on 2026-11-27 passed `go test -count=1 -tags fts5 ./internal/config ./internal/interfaces/mcp ./cmd/mira ./internal/agentbridge`; the log is `tmp/win-targeted-tests-20261127.log`. This covers the Windows token DACL, active SSE shutdown, and hook fail-open tests. The token absence test `TestMetricsHealthHostAuthAndNoTokenInLogs` also asserts the token is absent from health/metrics bodies and application logs; the full Windows suite pass is recorded under 2026-11-16.
- New LoCoMo MiniLM report `benchmarks/results/locomo-full-20261127T171631Z.json` validates with the current validator. It records dataset revision `3eb6f2c585f5e1699204e3c3bdf7adc5c28cb376`, 1,976 queries, 2,800 judgments, 10 exclusions, 0 failed queries, 1 warm-up, 3 repetitions, model `sentence-transformers/all-MiniLM-L6-v2` revision `c21050a7ef692090620a6d037dd736908f9c7cf6`, source commit `b6515a715fb4b98d3f45006ff252f7d00a0f0871`, and `dirty=true`. Metrics are English-only: `Recall@5=0.03170`, `Recall@10=0.06337`, `Recall@20=0.12914`, `MRR=0.03595`, `nDCG@10=0.03003`.
- The report's memory field is a resident-set sample (`591,908,864` bytes), not peak RSS; no peak-memory budget claim should use it. The quality report contains only aggregates and validation found no schema error.
- LongMemEval diagnostic on 2026-11-27 reached 3.82 GiB / 4 GiB inside Docker before recall, with 1.94 GiB host RAM free. It was stopped without a report. Do not repeat the full run on the current memory allocation; the loader materializes the corpus.
- E5 LoCoMo was left running at the user's request. The last checked snapshot before monitoring was paused was 2026-11-27 17:57:32 UTC: 25 `Recall completed` events, container running at about 2.17 GiB / 4 GiB, no error lines, and no E5 report yet. Its final state has deliberately not been rechecked since the user asked to stop monitoring.
- Review decisions/limits: the recall-density sigmoid change is retained as a targeted regression fix for relevant sparse/unparsed memories (`TestRecallKeepsRelevantMemoryWithoutExtractedFacts`, `TestRecallKeepsSparseMemoryBelowDensityMidpoint`); it is not a general quality claim or a model-default change. Runtime embedding identity is derived from the configured model name (`util.ComputeModelHash(CurrentModel)`), not the weight bytes/revision, so replacing weights under the same name is not detected; narrow this guarantee or add artifact identity before making that claim. Paired reports compare commit and a dirty boolean, not a dirty-tree fingerprint; the MiniLM/E5 campaigns use the same code state, but the comparator does not prove arbitrary dirty trees match.
- At the time of this follow-up, the model remained MiniLM by default and LongMemEval/full E5 reports and paired full-corpus comparison were outstanding. The final clean binary and local verification were completed afterward as recorded below. Version stays at 0.8.6; no publish, tag or push is authorized.

## Reprise — registre MCP et build Windows (2026-11-27)

- Vérification ciblée réussie : `go test -tags fts5 ./internal/app -run 'TestApplicationMCPServerPreservesAllToolDefinitions|TestMinimalMCPProfileHidesOnlySoulToolDefinitions' -count=1`. Le profil complet expose 22 outils (14 `mira_*` et 8 `soul_*`); le profil minimal en expose 14. L’assemblage dans `Application.NewMCPServer` est bien la source d’autorité commune aux transports et au daemon.
- Un binaire Windows représentatif a été compilé avec MSYS2 UCRT64 (`gcc 16.2.0`), Go 1.27.0, `CGO_ENABLED=1` et le tag `fts5`; `--version` indique MIRA 0.8.6. `go version -m` confirme `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=1`, `-tags=fts5` et la révision source `b6515a715fb4b98d3f45006ff252f7d00a0f0871`. `vcs.modified=true` : ce binaire valide la chaîne native, mais ne représente pas encore un commit propre; le binaire final devra être rebâti après les commits locaux.
- Les checks `git diff --check` et `git diff --cached --check` passent; seuls les avis Git LF/CRLF subsistent. Le build de contrôle et le test n’ont pas modifié la source; les exécutables temporaires produits pour cette vérification ont été retirés, et les caches/journaux préexistants de `tmp/` ont été préservés.
- Conformément à la demande de l’utilisateur, aucun nouvel état ni journal E5 n’a été consulté. Les rapports LongMemEval et la comparaison complète restent non validés tant que l’utilisateur ne demande pas de reprendre ce suivi.

## Intégration locale sur main (2026-11-27)

- Les changements ont été intégrés par commits locaux cohérents sur `main`, sans réécriture des 11 commits antérieurs : `72f6560` (runtime/embeddings), `43e49bc` (évaluation), `c44cf4b` (audit initial), `4c32c46` et `039a4a0` (build/cleanup), `ee022be` (chargeur incrémental) et `48d114d` (mise à jour documentaire de cette mitigation). L’identité locale par commande est `benoitpetit <110.benp@gmail.com>`; aucune configuration Git globale n’a été modifiée.
- `node --test tests/*.test.mjs` passe : 9 réussis, 0 échec, 0 ignoré. Le test MCP ciblé passe également pour les profils `full` (22 outils) et `minimal` (14 outils).
- Ces commits ne publient rien et ne poussent pas vers le remote. Le premier binaire `CGO_ENABLED=1`/`fts5` avait été construit avant les commits, avec `vcs.modified=true`; le build propre après intégration est consigné ci-dessous.
- Le suivi E5 reste suspendu à la demande de l’utilisateur; l’état du conteneur et les journaux n’ont pas été consultés après cette demande.

## Build propre après intégration (2026-11-27)

- `go build -tags fts5 -o tmp/mira-final-clean-20261127T182641Z.exe ./cmd/mira` a terminé avec code 0. Le binaire de 54,262,987 octets démarre et affiche `mira version 0.8.6`.
- `go version -m` confirme `vcs.revision=c44cf4bbf44ee7e329b223651ecb8eb9891d37c0`, `vcs.modified=false`, Go 1.27.0, `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=1` et `-tags=fts5`. Le résultat est un build propre de la révision locale.
- Go a également affiché un avertissement d’accès refusé en écrivant son cache module dans `C:\Users\bensm\go\pkg\mod\cache\download`; la compilation a néanmoins terminé avec code 0, et l’exécutable a été lancé puis inspecté avec succès. Les trois exécutables temporaires de vérification ont été supprimés; aucun ancien fichier de `tmp/` n’a été supprimé.
- Immédiatement après ce build, seuls des documents avaient été ajustés. Le commit `ee022be` a ensuite modifié le chargeur de datasets; le build décrit dans cette section ne validait donc plus le code courant jusqu’à la reconstruction finale décrite plus bas. `main` reste local, sans push.

## Réduction mémoire du chargeur de corpus (2026-11-27)

- Le commit local `ee022be fix: stream public benchmark dataset ingestion` retire la copie intégrale du fichier JSON et le décodage intégral de tous les cas en mémoire. `LoadConversationFile` calcule désormais SHA-256 via `io.TeeReader` et limite la lecture à 1 Gio + 1 octet; les adaptateurs LoCoMo et LongMemEval décodent et transforment un record à la fois. Les champs réponses gold restent omis.
- `TestDecodeConversationArrayProcessesRecordsIncrementally` utilise un lecteur à barrière pour démontrer qu’un record est transformé avant que le second soit disponible. Les tests du chargeur (LoCoMo, LongMemEval, preuves, réponses gold, provenance/checksum) passent; la suite complète `go test -p 1 -tags fts5 ./internal/benchmark -count=1` passe sous Windows avec CGO/FTS5. Le test incrémental passe également sous le détecteur de courses : `go test -race -p 1 -tags fts5 ./internal/benchmark -run '^TestDecodeConversationArrayProcessesRecordsIncrementally$' -count=1`. `git diff --check` passe, avec les seuls avis LF/CRLF habituels.
- Ce résultat prouve le décodage incrémental, pas une empreinte mémoire réelle plus faible de la campagne complète. Aucun corpus réel ni conteneur n’a été relancé; la mesure bornée LongMemEval MiniLM reste à faire après vérification que les ressources sont disponibles. Le suivi E5 n’a pas été repris, conformément à la demande de l’utilisateur.
- Le binaire propre précédemment construit depuis `c44cf4b` est antérieur à ce changement; il faudra rebâtir depuis le nouveau code final avant de clôturer Task 7.

## Build après chargeur incrémental (2026-11-27)

- Depuis le HEAD propre `48d114d`, le build `go build -tags fts5 -o tmp/mira-current-clean-20261127T184751Z.exe ./cmd/mira` a terminé avec code 0. Le binaire démarre et affiche `mira version 0.8.6`.
- `go version -m` confirme `vcs.revision=48d114db019301ddf3659b248434b40f0e42bef5`, `vcs.modified=false`, Go 1.27.0, `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=1` et `-tags=fts5`. Le commit contient le chargeur `ee022be`; aucun changement de code n’a suivi ce build.
- Go a émis l’avertissement d’accès refusé sur son cache module utilisateur déjà observé, mais la compilation a retourné code 0 et l’exécutable a été lancé puis inspecté avec succès. L’exécutable temporaire a été supprimé après vérification; les caches et journaux préexistants de `tmp/` restent en place.

## Évaluation complète E5 LoCoMo (2026-11-28)

- Le conteneur `mira-locomo-e5-final-20261127` a terminé avec code 0, sans OOM ni erreur : 7 904 rappels pour 1 976 queries, avec 1 warm-up et 3 répétitions. Rapport local `benchmarks/results/locomo-full-20261128T112826Z.json`; `mira-benchmark validate` passe. Les rapports JSON restent ignorés par Git conformément à `.gitignore`.
- Le rapport MiniLM du 2026-11-27 et le rapport E5 partagent le même commit source (`b6515a7`, `dirty=true`), dataset/checksum, protocole et champs d’environnement, sauf `environment.host`, qui contient l’ID propre à chaque conteneur. Le comparateur ignore désormais ce seul identifiant lors du contrôle d’équivalence, garde les autres champs stricts et conserve l’hôte original dans le rapport candidat. Les tests ciblés de comparaison passent.
- La comparaison appariée, avec 10 000 rééchantillonnages et graine 42, est écrite dans `benchmarks/results/locomo-full-minilm-vs-e5-20261128.json` et valide. Les différences E5 − MiniLM sont négatives, IC 95 % entièrement sous zéro : Recall@5 −0,01113 [−0,02035; −0,00208], Recall@10 −0,03294 [−0,04495; −0,02091], Recall@20 −0,09871 [−0,11436; −0,08340], MRR −0,02628 [−0,03123; −0,02150], nDCG@10 −0,01617 [−0,02227; −0,01029]. LoCoMo est anglophone; ces données ne mesurent pas le bénéfice français/mixte.
- Latence de rappel E5 : p50 7 716,9 ms, p95 11 975,2 ms; MiniLM : p50 2 301,4 ms, p95 3 126,8 ms. E5 est environ 3,4× plus lent au p50 et 3,8× au p95 sur cette campagne.
- Décision : garder MiniLM comme modèle par défaut. E5 échoue au seuil de non-régression anglaise; aucun changement de défaut n’est justifié. La baseline MiniLM LongMemEval et la mesure mémoire réelle après chargeur incrémental restent à faire avant de clore le plan d’évaluation complet.
