# Plan de stabilisation de MIRA

> **Pour l’exécution :** appliquer `superpowers:executing-plans` tâche par tâche. Garder les cases à cocher comme journal d’avancement. Aucun changement de code n’est autorisé par ce document seul : commencer par la revue de l’arbre actuel et ne poursuivre qu’avec les validations de chaque tâche.

**Objectif :** stabiliser l’arbre local de MIRA, prouver les contrats de stockage, de rappel et d’intégration sur les environnements pris en charge, puis terminer les évaluations réelles sans perdre de travail ni réduire les capacités existantes.

**Approche :** conserver les 11 commits déjà présents sur `main`, auditer le diff non commité avant de le découper, puis traiter les chantiers dans l’ordre : compatibilité des embeddings, intégrations et CI, régressions fonctionnelles, benchmarks, documentation et préparation de version. Les plans runtime et qualité déjà présents restent les références détaillées de leurs domaines; ce plan les coordonne et explicite les portes de sortie communes.

**Technologies :** Go 1.25+, CGO/FTS5 et SQLCipher, SQLite, PostgreSQL avec pgvector, GitHub Actions, tests Node, jeux de données et modèles locaux verrouillés par checksum.

**État de référence au 2026-11-14 :** dépôt source `C:\workspace\mira`; `main` à `b6515a7`, 11 commits devant `origin/main` (`907af17`, `v0.8.6`); environ 60 fichiers suivis modifiés et de nombreux fichiers non suivis. L’environnement courant indique `CGO_ENABLED=0`; `bin/mira.exe` est issu de `907af17` et ne valide pas le code actuel. Les corpus, modèles et la base `.mira` présents sur la machine sont des données locales : ne pas les ajouter au dépôt ni les modifier pendant les vérifications.

**Références existantes :** `docs/specs/2026-10-29-mira-stabilization-followups.md`, `docs/specs/2026-10-29-mira-runtime-verification.md`, `docs/specs/2026-10-29-mira-quality-evaluation.md`, `docs/superpowers/plans/2026-10-29-mira-runtime-verification.md`, `docs/superpowers/plans/2026-10-29-mira-quality-evaluation.md`, `docs/superpowers/plans/2026-11-01-mira-lonmemeval-throughput.md`.

## Contraintes générales

- Ne pas lancer `git reset`, `git clean`, ni réécrire l’historique. Ne pas remplacer, déplacer ou écraser la base `.mira`, les corpus ou les modèles locaux.
- Préserver les 22 outils MCP par défaut, les transports et intégrations existants, REST, CLI, HNSW, fallback vectoriel, recherche lexicale, expansion de requête, causalité et rendu verbatim.
- Ne pas changer le modèle d’embedding par défaut : MiniLM reste le défaut tant que les critères de comparaison appariée du présent plan ne sont pas satisfaits.
- Une base avec des vecteurs manquants ou incompatibles ne doit pas effectuer de rappel sémantique trompeur. Les migrations doivent conserver les anciens vecteurs jusqu’à la promotion transactionnelle réussie.
- Les hooks restent fail-open et bornés dans le temps. Les opérations de diagnostic et `mira reembed` restent disponibles en état de migration requise.
- Les corpus réels restent locaux; ne pas indexer les questions, réponses de référence ou jugements. Les rapports ne contiennent pas de texte brut de conversation.
- Les résultats et rapports doivent indiquer leur jeu, checksum, modèle, révision source, état dirty, backend et environnement. Un résultat manquant ou ignoré n’est jamais compté comme un succès.
- Les commits existants ne sont pas réécrits. Les nouveaux changements sont découpés en petits commits après validation de chaque tâche; aucune publication, poussée ou création de tag n’est incluse.

## Points de revue obligatoires

- **Arbre local déjà modifié :** toute modification suivie, ajoutée ou supprimée est attribuée à un chantier avant d’être commitée; les données locales sont exclues.
- **Vecteurs partiels ou mélangés :** couverture incomplète, mauvais hash, mauvaise dimension, modèle absent et échec/interruption de `reembed` doivent bloquer les opérations vectorielles sans perdre l’ancien index.
- **Clients concurrents :** deux clients MCP et un hook doivent voir les écritures validées du même daemon, même pendant des opérations concurrentes de mise à jour ou de suppression.
- **Recherche avec signaux atypiques :** français, anglais, mélange de langues, code, lexical seul, faible confiance et budget faible doivent produire un résultat cohérent ou une réponse vide délibérée.
- **Données d’évaluation :** référence absente, ambiguë ou dupliquée doit exclure la requête proprement; aucune réponse de référence ne doit se retrouver dans les souvenirs indexés ou les rapports.
- **Sécurité locale Windows :** validation Host/Origin/token, permissions du fichier de token, chemins Windows et arrêt SSE doivent être testés sur Windows avec CGO actif.

---

### Task 1 : préserver l’état et inventorier le diff avant toute édition

**Fichiers :** créer `docs/audits/2026-11-14-mira-stabilization-run.md` pour noter révisions, état Git, toolchain, commandes et résultats vérifiés; inspecter `.gitignore`, les diffs suivis, les fichiers non suivis, `benchmarks/data/`, `benchmarks/models/`, `benchmarks/results/` et `.mira/`.

- [x] Consigner `git status --short --branch`, `git rev-parse HEAD`, `git rev-parse origin/main`, `git diff --stat` et `go env CGO_ENABLED GOOS GOARCH` dans `docs/audits/2026-11-14-mira-stabilization-run.md`.
- [x] Examiner les 11 commits locaux sans les modifier; associer leurs fonctionnalités déjà livrées aux tests et plans existants.
- [x] Classer tous les changements suivis et non suivis en quatre lots : embeddings/compatibilité, runtime/CI/intégrations, benchmarks, documentation/outillage.
- [x] Vérifier que le contenu de `benchmarks/data/`, les modèles téléchargés, les rapports personnels et `.mira/` sont ignorés par Git; ne pas afficher ni copier leur contenu brut.
- [x] Examiner la suppression de `scripts/export_benchmark_snapshot.go`; confirmer que `mira-benchmark export-site` couvre le flux attendu avant d’accepter la suppression.
- [x] Ne pas reformater ni corriger des fichiers dans cette tâche. Noter les avertissements LF/CRLF séparément des erreurs de whitespace.

**Critère de sortie :** tous les changements locaux ont un propriétaire fonctionnel et un test associé; aucune donnée personnelle, base ou corpus local n’est candidate à l’ajout Git; rien n’a été perdu ou réécrit.

### Task 2 : verrouiller la compatibilité du modèle et la migration des embeddings

**Fichiers :**
- Revoir : `internal/app/embedding_compatibility.go`, `internal/app/main.go`, `internal/app/embedding_migration.go`, `internal/app/health.go`.
- Revoir : `internal/adapters/extraction/cybertron_embedder.go`, `internal/adapters/extraction/e5_text_encoding.go`, `internal/config/config.go`.
- Tests : `internal/app/embedding_compatibility_test.go`, `internal/app/embedding_compatibility_integration_test.go`, `internal/app/embedding_migration_test.go`, `internal/adapters/extraction/cybertron_embedder_test.go`.

- [x] Exécuter et examiner les tests ciblés existants : `TestEmbeddingCompatibilityBlocksMixedModelsAndDimensions`, `TestEmbeddingCompatibilityBlocksMissingCoverage`, `TestEmbeddingCompatibilityAcceptsEmptyAndMatchingStores`, `TestEmbeddingCompatibilityGuardBlocksUntilReembed`, `TestEmbeddingCompatibilityGuardPreservesRoleAwareQueryEncoding`, `TestFailedReembedLeavesOldVectorsAndCompatibilityBlocked` et `TestSuccessfulReembedRestoresCompatibilityAndMissingCoverage`.
- [x] Compléter les cas manquants : modèle non disponible, erreur de lecture du dépôt, couverture nulle, vecteur nil, redémarrage pendant migration et échec de reconstruction HNSW.
- [x] Vérifier que statut, santé, export et `mira reembed` restent accessibles lorsque le rappel et l’écriture vectorielle sont bloqués.
- [x] Vérifier que le hash et la dimension sont vérifiés sur tous les vecteurs persistés, et que l’état compatible n’est publié qu’après commit de migration et reconstruction réussis.
- [x] Vérifier l’encodage E5 avec préfixes/rôles requête et passage; conserver l’interface MiniLM actuelle et ses défauts.
- [x] Exécuter `go test -tags fts5 ./internal/app ./internal/adapters/extraction ./internal/usecases/interactors ./pkg/mira` avec CGO actif. Un passage sans CGO ne valide pas les chemins SQLite.

**Critère de sortie :** aucun appel normal ne lit ou mélange silencieusement des embeddings d’un autre modèle; un échec conserve l’ancien état et un message actionnable; une migration réussie rétablit le rappel.

### Task 3 : prouver le runtime partagé et la sécurité des transports

**Fichiers :**
- Revoir : `cmd/mira/daemon.go`, `cmd/mira/daemon_integration_test.go`, `internal/daemon/`, `internal/ownerlock/`, `internal/agentbridge/`.
- Revoir : `internal/security/local_http.go`, `internal/interfaces/mcp/http_transport.go`, `internal/interfaces/mcp/sse_transport.go`, `internal/interfaces/rest/`, `internal/config/local_auth_windows.go`.
- Tests : `internal/interfaces/mcp/*security*_test.go`, `internal/interfaces/mcp/sse_transport_test.go`, `internal/interfaces/rest/local_security_test.go`, `internal/config/local_auth_windows_test.go`.

- [x] Exécuter les tests daemon `TestDaemonMCPClientsShareCommittedMemoriesAndHookRecall`, `TestDaemonConcurrentClientsShareOneRuntime` et `TestDaemonClientsObserveUpdateAndDelete` sous SQLite puis PostgreSQL.
- [x] Confirmer qu’un seul propriétaire charge le modèle et l’index pour un répertoire de données; tester refus du second propriétaire et reprise après arrêt.
- [x] Confirmer la visibilité immédiate des écritures confirmées entre deux clients MCP, hooks, mises à jour et suppressions, sans redémarrer le daemon.
- [x] Tester Host/Origin/token sur MCP HTTP, SSE et REST : loopback valide, Host malveillant, Origin inattendue, token manquant/incorrect et client natif sans Origin.
- [x] Tester les ACL Windows du token (`TestLocalAuthTokenWindowsDACL`), son absence dans les réponses/logs (`TestMetricsHealthHostAuthAndNoTokenInLogs`), l’arrêt SSE avec connexions actives (`TestSSEConcurrentShutdownStopsStreams`) et le comportement fail-open des hooks (`TestHookDaemonTimeoutFailsOpen`). Le run Windows ciblé du 2026-11-27 passe pour config, MCP, CLI et agentbridge; le test app token/logs est couvert par la suite Windows complète consignée au 2026-11-16.
- [x] Exécuter les paquets ciblés sous CGO : `go test -tags fts5 ./cmd/mira ./internal/daemon ./internal/agentbridge ./internal/interfaces/mcp ./internal/interfaces/rest ./internal/config ./internal/security`.

**Critère de sortie :** tests SQLite et PostgreSQL réellement exécutés; pas de test requis ignoré; les transports refusent les accès invalides et les intégrations restent utilisables si le daemon tombe.

### Task 4 : confirmer les contrats de rappel et de cycle de vie sans changer les défauts

**Fichiers :** `internal/usecases/interactors/recall_memory.go`, `internal/usecases/interactors/token_budget.go`, `internal/usecases/interactors/causal_lifecycle.go`, `internal/usecases/interactors/store_memory.go`, `internal/usecases/interactors/update_memory.go`, `internal/interfaces/mcp/controller.go`, `cmd/mira/agent.go`.

- [x] Rejouer les suites des commits de rappel, déduplication de session et cycle causal avant toute modification : `go test -tags fts5 ./internal/usecases/interactors ./internal/interfaces/mcp ./internal/agentbridge ./internal/adapters/vector ./internal/adapters/storage ./internal/domain/... ./cmd/mira`.
- [x] Vérifier les budgets faible et élevé, l’unité estimée, les formats fingerprint/verbatim, l’ordre de classement, les candidats lexicaux et l’option explicite de faible confiance.
- [x] Vérifier que les IDs déjà injectés sont exclus du rappel suivant, que la compaction les réinitialise et que le boost de session reste disponible.
- [x] Vérifier les transitions `superseded` et `contested` sur SQLite et PostgreSQL, y compris les relations causales de faible confiance et les historiques conservés.
- [x] Vérifier `mira gc` en dry-run et `--apply` uniquement sur bases temporaires de test; ne pas utiliser la base `.mira` réelle.
- [x] Ne changer le comportement que si un test de régression démontre un défaut; ajouter d’abord un test ciblé, puis exécuter le paquet propriétaire et la suite complète.

**Critère de sortie :** les contrats de rappel sont documentés et testés, les outils MCP existants restent disponibles, et aucun défaut de classement ou de modèle n’est changé sans mesure et décision séparée.

### Task 5 : exécuter la matrice de tests native et obligatoire

**Fichiers :** `.github/workflows/ci.yml`, `internal/adapters/storage/postgres_repository_integration_test.go`, tests Windows d’installation/chemins, `tests/*.test.mjs`.

- [x] Sur Linux avec CGO/FTS5, exécuter `CGO_ENABLED=1 go test -p 1 -tags fts5 -race ./...` et `node --test tests/*.test.mjs`.
- [x] Démarrer le service jetable pgvector; définir `MIRA_POSTGRES_URL` vers une base dont le nom finit par `_test`, `MIRA_REQUIRE_POSTGRES=1` et `MIRA_REQUIRE_SQLITE=1`; confirmer que les intégrations échouent si elles sont ignorées.
- [x] Sur Windows natif, configurer MSYS2 UCRT64 (GCC 16.2.0, OpenSSL 4.1.0), puis exécuter `go test -tags fts5 ./...` avec `CGO_ENABLED=1` et `MIRA_REQUIRE_SQLITE=1` (Go 1.27.0, 2026-11-16).
- [x] Vérifier que CI couvre daemon + migrations sur SQLite et PostgreSQL, et SQLite avec CGO sur Windows. Un build seul ou un test qui a été ignoré n’est pas une validation.
- [x] Aucun échec n'a été observé dans les suites exécutées; aucun correctif supplémentaire n'a été nécessaire.

**Critère de sortie :** jobs Linux, Windows, Node et PostgreSQL verts sur le commit courant; aucun test requis ignoré; résultats archivés avec les versions Go/CGO et de la base.

### Task 6 : terminer les benchmarks réels sans fuite de données

**Fichiers :** `internal/benchmark/`, `cmd/mira-benchmark`, `benchmarks/README.md`, `benchmarks/schema/v1.schema.json`, `benchmarks/models/*.lock.json`, sortie locale sous `benchmarks/results/`.

- [x] Exécuter `go test -tags fts5 ./internal/benchmark`; confirmer `TestConversationLoaderKeepsGoldOutOfMemories`, les cas d’évidence inconnue/dupliquée, checksum local, ablations et comparaison appariée.
- [x] Contrôler les checksums des deux modèles verrouillés et le manifeste de chaque corpus; les chemins de données restent locaux et ne sont jamais téléversés.
- [x] Faire un diagnostic LongMemEval MiniLM borné. Le smoke du 2026-11-27 a atteint 3,82 Gio sur la limite conteneur de 4 Gio avant le rappel et a été arrêté sans rapport. Après l’ajout du profil mini, le run du 2026-11-29 a indexé 99 mémoires en 12 min 15, exécuté 10 rappels et produit un rapport validé; ses métriques restent diagnostiques et n’annoncent pas de baseline complète.
- [x] Exécuter et valider la baseline LoCoMo MiniLM : `benchmarks/results/locomo-full-20261127T171631Z.json`, 1 976 requêtes, 0 échec, 10 exclusions, 1 warm-up et 3 répétitions; `Recall@5=0.03170`, `Recall@10=0.06337`, `Recall@20=0.12914`, `MRR=0.03595`, `nDCG@10=0.03003`. Le rapport ne contient des mesures que pour `en`; ne pas l’utiliser pour conclure sur le français/mixte.
- [x] Faire du profil `smoke` le défaut pour les benchmarks conversationnels : 1 requête déterministe et son haystack complet, 0 échauffement, 1 rappel, progression mémoire/requête; `--sample-queries N` permet d’agrandir l’échantillon et `--profile full` rend les campagnes complètes explicites. Le smoke par défaut validé `benchmarks/results/longmemeval-full-smoke-20261129T152742Z.json` couvre 1 requête/48 mémoires sans échec; le précédent rapport à 5 requêtes/226 mémoires reste aussi diagnostique.
- [x] Ajouter le profil `mini` pour LongMemEval : 10 questions stratifiées, toutes les preuves et jusqu’à 8 distracteurs par question. Le rapport local validé `benchmarks/results/longmemeval-full-mini-diagnostic-20261129T214456Z.json` contient 10 questions/99 mémoires, indexation 12 min 15, R@5=0,76 et R@10=0,9167; il reste diagnostique et son marqueur dirty reflète le montage CRLF sous Debian.
- [x] Corriger le chargement natif Windows de MiniLM/E5 en copiant le dépôt Badger épinglé dans un répertoire temporaire inscriptible; un encode MiniLM natif a renvoyé 384 dimensions et confirmé le nettoyage de la copie. Le mini benchmark d’une requête s’est arrêté ensuite à SQLite, car le Go local est compilé avec `CGO_ENABLED=0`.
- [ ] Baseline MiniLM LongMemEval complète différée à la demande du 2026-11-29 : le run démarré le 2026-11-28 a été arrêté le 2026-11-29 après environ 21 h, à 10 873/22 407 mémoires, sans rapport. Ne pas relancer tant que la méthode full-corpus n’est pas rendue praticable et que l’utilisateur ne le demande pas.
- [x] Terminer et comparer E5 LoCoMo le 2026-11-28. Le rapport E5 et la comparaison MiniLM/E5 sont validés; E5 régresse sur les métriques de rappel et la latence, donc E5 LongMemEval n’est pas lancé et MiniLM reste le défaut.
- [x] Compléter les ablations du jeu diagnostic MIRA pour les neuf facteurs et l’expansion séparément; les rapports correspondants sont présents dans `benchmarks/results`, et les 24 rapports préexistants ont passé le validateur.
- [x] Exécuter et valider les campagnes LoCoMo complètes MiniLM/E5 : `benchmarks/results/locomo-full-20261127T171631Z.json` et `benchmarks/results/locomo-full-20261128T112826Z.json`. Le profil `full` reste requis pour toute nouvelle campagne intégrale; les profils courts servent aux itérations.
- [x] Comparer les rapports complets MiniLM et E5 avec 10 000 rééchantillonnages et graine 42; `benchmarks/results/locomo-full-minilm-vs-e5-20261128.json` est valide. Les trois rapports ont été revalidés le 2026-11-29. Ne pas utiliser `--official` pour LoCoMo ou LongMemEval.
- [x] Décider du modèle par défaut uniquement si la borne basse du gain à 95 % est strictement positive en français/mixte, au moins nulle en anglais/code, et si les budgets latence/mémoire définis avant les runs sont respectés. Sinon garder MiniLM et qualifier E5 d’exploratoire.

**Critère de sortie :** rapports LoCoMo MiniLM/E5 complets et comparés, provenance et exclusions explicites, aucune donnée brute dans les rapports, décision sur le modèle conforme aux seuils préétablis. La baseline LongMemEval complète reste différée; E5 LongMemEval n'est pas planifié après sa régression LoCoMo. Garder cette partie du plan ouverte jusqu'à décision sur une méthode full-corpus praticable.

### Task 7 : aligner les documents et préparer un binaire représentatif

**Fichiers :** `CHANGELOG.md`, `README.md`, `README_FR.md`, `docs/INDEX.md`, `docs/FEATURES.md`, `docs/API_REFERENCES.md`, `docs/ARCHITECTURE.md`, `benchmarks/README.md`, `internal/config/config.go`, `scripts/export_benchmark_snapshot.go` ou son remplacement.

- [x] Mettre à jour les cases à cocher et résumés des plans runtime, benchmark et stabilisation seulement à partir de résultats vérifiés; garder l’audit historique intact et daté.
- [x] Aligner les versions, descriptions de modèles, sécurité, transports, budgets estimés, benchmarks et fonctionnalités réellement disponibles. Les contrôles de cohérence documentaire passent; l’état et le protocole des campagnes réelles ont été clarifiés sans annoncer de score LongMemEval.
- [x] Rédiger les notes `Unreleased` correspondant aux changements retenus; la version reste 0.8.6 jusqu’à satisfaction des portes de stabilisation.
- [x] Vérifier le remplacement de l’ancien exporter de snapshot et garder `export-site` derrière ses contrôles de rapport officiel et de commit propre.
- [x] Rebâtir les artefacts avec CGO et FTS5 selon les cibles prises en charge; vérifier `--version` et `go version -m` pour confirmer que la révision correspond au code final et que `CGO_ENABLED=1`. Le 2026-11-27, le binaire Windows/amd64 MIRA 0.8.6 a été reconstruit depuis `48d114d` (incluant `ee022be`) avec `CGO_ENABLED=1`, le tag `fts5` et `vcs.modified=false`; il démarre correctement.

**Critère de sortie :** documentation cohérente avec la version et les preuves; binaire issu du commit final; aucun export officiel d’un rapport dirty ou incomplet.

### Task 8 : porte finale de stabilisation

- [ ] Vérifications CI restantes après le dernier changement : le 2026-11-30, toute la suite Go/Linux avec race detector, SQLite et PostgreSQL éphémère passe dans Docker (Go 1.27.4; la CI épingle 1.25), et les 9 tests Node passent sous Node 24.21. L'encode MiniLM natif à deux instances passe aussi. La suite d'extraction lancée directement sous Windows échoue sur trois tests Ollama qui ne peuvent pas joindre `127.0.0.1` dans le sandbox; son exécution Linux passe. Le job Windows/CGO n'a pas été rejoué faute de compilateur MSYS2 local, et les jobs GitHub Actions distants ne sont pas déclenchés depuis cette branche.
- [x] Exécuter `git diff --check` et `git diff --cached --check` (2026-11-27; code de sortie 0, avertissements de conversion LF/CRLF uniquement).
- [x] Examiner le diff final, les fichiers supprimés, tous les fichiers non suivis et les limites d’ignorance avant staging; les trois lots ont été commités séparément après revue.
- [x] Confirmer que les corpus, modèles, bases, secrets et rapports contenant du texte brut ne sont pas suivis; les chemins locaux sont ignorés et les `git ls-files` ne contiennent que les verrous de modèles.
- [x] Confirmer que MiniLM demeure le défaut, faute de seuils E5 satisfaits; le test MCP confirme les 22 outils `full` et les 14 outils `minimal`, et les intégrations passent les suites consignées.
- [x] Confirmer un worktree propre puis créer des commits cohérents sans réécrire les 11 commits existants : trois lots runtime, benchmark et audit initial (`72f6560`, `43e49bc`, `c44cf4b`), suivis de commits documentaires de vérification et nettoyage. `main` reste strictement local; aucun push n’a été fait.

**Définition de terminé :** CI complète verte sur Linux/Windows/PostgreSQL, rapports réels validés et comparables, migrations compatibles, contrats d’intégration prouvés, documentation à jour, binaire reconstruit depuis la révision finale, aucun fichier local privé ajouté au dépôt. La publication, le push et le tag restent des décisions distinctes.

## Ordre et règle d’arrêt

Ordre obligatoire : **1 → 2 → 3 → 4 → 5 → 6 → 7 → 8**. La tâche 5 peut révéler des correctifs nécessaires aux tâches 2–4; après tout correctif, reprendre les tests ciblés concernés avant de poursuivre. Ne pas lancer les campagnes longues tant que loader, provenance, modèle verrouillé et chemin d’évaluation court ne sont pas validés. À tout échec de migration, corruption d’index, fuite de référence, perte de données, ou régression d’API/intégration, arrêter la phase, conserver l’état et diagnostiquer avant de continuer.
