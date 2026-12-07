# MIRA v0.9.1 — plan de remédiation

> **For agentic workers:** Use `subagent-driven-development` and run each regression test before and after the fix.

**But :** corriger les défauts de l’audit et obtenir un candidat local vérifié, sans toucher à la base utilisateur ni à `main`.
**Architecture :** SQL reste la source de vérité ; HNSW reste reconstructible. Les entrées CLI, MCP et REST conservent leurs formats et partagent les mêmes règles métier.
**Stack :** Go 1.25+, CGO, SQLite/FTS5, PostgreSQL 16/pgvector, MiniLM/Cybertron/Spago, Node.
**Référence :** `v0.9.1` (`fdc45cf`), constats et reproductions de l’audit du 4 décembre 2026.

## Contraintes communes

- Tester sur des bases et configurations temporaires ; utiliser `CC=clang` pour le Go local tant que GCC 16 n’est pas validé.
- Préserver les données existantes, les noms d’outils et les formats de réponse. Toute migration doit fonctionner pour une base nouvellement créée et mise à jour.
- Chaque lot fournit la reproduction RED, le passage GREEN et le diff. Les tests intégrés et la revue sont indépendants.
- Aucun push, tag, déploiement, remplacement de binaire ou réencodage de la mémoire utilisateur. « Déployer les sous-agents » lance les travailleurs, pas une release.

## Vérifications transversales

Enregistrement portant le même texte et des dates différentes ; mémoire inexistante supprimée ; synthèse de notes futures et concurrence entre synthèses ; index rechargé avec UUID identiques mais vecteurs modifiés ; tests qui valident les octets stdout du vrai processus ; MiniLM réel sous `-race` avec corpus assez important pour détecter les courses internes.

### Task 1: MiniLM et course de données (P0)

**Fichiers :** `internal/adapters/extraction/{cybertron_embedder,bert_text_encoding}.go`, tests associés ; `internal/benchmark` et CI si nécessaire.
- [ ] Reproduire sur la voie MiniLM réelle sous `CC=clang ... go test -tags fts5 -race` avec `MIRA_BENCH_MODEL_DIR` pointant sur le modèle verrouillé. Réduire la fixture si cela conserve la reproduction.
- [ ] Établir la correction de la durée de vie du graphe et des matrices : attendre tous les accès avant libération, garder une copie indépendante du vecteur et conserver chargement à froid, tokenizer réel et nettoyage. Examiner l’adaptateur BERT existant ; ne pas supposer que la synchronisation du seul pool suffit. Pas de désactivation du détecteur ni de substitution d’un mock.
- [ ] Vérifier forme, finitude et compatibilité numérique des embeddings MiniLM, chargement, fermeture et encodage par lots. Si la représentation change, faire respecter explicitement la migration de modèle.
- [ ] Relancer les deux tests d’intégration MiniLM (`TestRunPerformanceTrackPinnedModel|TestRunQualityTrack`) sous `-race`. Prévoir un test CI court avec modèle verrouillé si reproductible et maîtrisé.

### Task 2: Protocole stdio et CLI JSON (P0)

**Fichiers :** `internal/adapters/logging/simple_logger.go`, tests logger et processus `cmd/mira`.
- [ ] Faire échouer un test qui vérifie que `mira query --json` produit exactement un objet et que `mira_recall` en MCP stdio ne produit que des objets JSON-RPC, en gardant les diagnostics observables.
- [ ] Diriger les logs structurés vers stderr ; conserver niveau, composant et message.
- [ ] Tester le logger et la CLI/MCP (`go test -tags fts5 ./internal/adapters/logging ./cmd/mira`).

### Task 3: Suppression et déduplication (P1)

**Fichiers :** `internal/usecases/interactors/{delete_memory,store_memory}.go`, `internal/adapters/storage/{sqlite_repository,postgres_repository}.go`, tests associés.
- [ ] Tester suppression par UUID de verbatim et d’empreinte : plus de rappel, SQL/index synchronisés ; UUID inconnu donne une erreur explicite de type not found.
- [ ] Canonicaliser l’ID dans le cas d’usage, maintenir le contrat REST/CLI, et vérifier les lignes affectées dans les deux dépôts sans modifier le comportement particulier des chemins internes d’update.
- [ ] Tester le texte identique avec période, type, kind ou room effectifs différents : crée une nouvelle mémoire. Une nouvelle tentative exacte avec les mêmes métadonnées métier conserve l’ID. Les captures à provenance explicite conservent le comportement existant.
- [ ] Remplacer l’égalité après une présélection lexicale bornée par une recherche déterministe côté dépôt ; résoudre les valeurs effectives comme pour l’insertion. Éviter la déduplication entre `NULL` et room non vide. Tester les deux backends.

### Task 4: Consolidation et révocation (P1/P2)

**Fichiers :** `internal/adapters/storage/lifecycle_candidates.go`, `internal/usecases/interactors/{consolidate_memories,revoke_consolidation}.go`, intégration applicative/MCP/REST si nécessaire.
- [ ] Tester des notes futures, expirées et actuelles. Ne consolider que des sources actives valides au même instant de référence. Calculer `valid_from=max` des débuts explicites et `valid_until=min` des fins explicites ; ne jamais élargir, même sur une relance.
- [ ] Retester l’éligibilité en transaction avant de superséder les sources et préserver les identifiants/relations utiles. Un échec ne doit pas laisser une synthèse active partielle.
- [ ] Exposer la révocation via un point d’entrée cohérent avec `mira_consolidate` ; accepter un ID de verbatim ou résoudre un ID d’empreinte, refuser les sources qui ne pointent plus vers cette synthèse et vérifier le retour des sources au rappel. Documenter le comportement en cas d’échec de reconstruction après commit.
- [ ] Tester la transition aller-retour et sa relance, ainsi que l’absence de synthèse fantôme entre deux opérations concurrentes.

### Task 5: Reprise HNSW (P1)

**Fichiers :** `internal/adapters/vector/hnsw_store_unix.go`, tests de persistance.
- [ ] Persister un graphe, changer le vecteur SQL du même UUID, relire et vérifier que l’ancien graphe n’est pas prêt ; le fallback doit encore fonctionner.
- [ ] Valider la révision ou les coordonnées autoritatives dans le passage qui lit déjà les embeddings. Préserver les index valides de la v0.9.1, le checksum, le chiffrement et la reconstruction des anciens formats.
- [ ] Tester UUID identique/vecteur différent, index cohérent, index incomplet et chemin de secours.

Un `BuildFromStore` en échec remet le graphe à zéro et marque l'index non-prêt : les recherches
basculent alors sur SQL via le fallback jusqu'à un `mira reindex` ou un redémarrage réussi (pas de
retry automatique). Un fichier d'index périmé sur disque est rejeté par la validation au chargement.

### Task 6: Contrats CLI et documentation (P2)

**Fichiers :** `cmd/mira/main.go`, tests CLI, `README*.md`, `CHANGELOG.md`.
- [ ] `import --dry-run` valide comme l’import réel sans écrire ; un import réel avec échecs conserve le bilan et renvoie un statut non nul. Type invalide explicite et kind invalide sont des erreurs.
- [ ] Documenter export/import comme transfert de contenu ; décrire la sauvegarde SQL comme voie de restauration intégrale. Garder les formes JSON, Markdown et Mem0 compatibles.
- [ ] Aligner Recall@10 à `0.299` et nDCG@10 à `0.172` sur le rapport final ; corriger top-100 et représentant unique lorsque les défauts sont 200 et jusqu’à deux représentants. Tester les formats et la cohérence documentaire.

### Task 7: Webhooks, identité et chaîne de compilation (P2)

- [ ] Webhooks : vérifier l’absence de producteur, puis câbler un événement de stockage seulement après commit et tester livraison, échec et déduplication ; ne pas transmettre le verbatim ou des secrets. Si aucun contrat stable n’existe, documenter explicitement l’état plutôt que d’inventer une API générale.
- [ ] Identité : éviter de redécoder les snapshots déjà compactés, préserver premier snapshot, jalons, parents et historique public. Tester captures successives après compaction et stabilité du nombre de lignes lues.
- [ ] GCC 16 : reproduire le défaut sur module épinglé, évaluer un correctif upstream SQLCipher avec tests ouverture/chiffrement/FTS5, ou documenter une voie Clang vérifiée si le remplacement n’est pas validable. Ne pas changer le format de stockage par défaut.

### Task 8: Intégration et décision de livraison

- [ ] Revoir les diffs et exécuter `CC=clang MIRA_REQUIRE_SQLITE=1 MIRA_REQUIRE_POSTGRES=1 MIRA_POSTGRES_URL=<base jetable> go test -p 1 -tags fts5 -race -count=1 ./...`, `go vet -tags fts5 ./...`, `node --test tests/*.test.mjs` et un build CLI.
- [ ] Relancer le test MiniLM réel et `mira-targeted` avec le verrou de modèle ; vérifier CLI JSON, MCP stdio, REST et migration depuis une base de test 0.8.6. Documenter chaque étape bloquée plutôt que déclarer réussie une vérification non exécutée.
- [ ] Après les invariants, prévoir une évaluation des réponses agent avec/sans MIRA, à budget égal, score et latences p50/p95. Vérifier la provenance du benchmark ; un run LoCoMo complet est une validation élargie, pas un substitut à la suite métier.

Pour reproduire la vérification MiniLM avec des fichiers correspondant à
`benchmarks/models/all-MiniLM-L6-v2.lock.json` :

```sh
export MIRA_BENCH_MODEL_DIR=/path/to/all-MiniLM-L6-v2
CC=clang go test -tags fts5 -race -count=1 ./internal/adapters/extraction \
  -run '^TestMiniLM(ConcurrentInference|RealLongTextChunks)$'
CC=clang go test -tags fts5 -race -count=1 ./internal/benchmark \
  -run '^(TestRunPerformanceTrackPinnedModel|TestRunQualityTrack)$'
```
