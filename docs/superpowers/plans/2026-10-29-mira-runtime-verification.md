# Plan — fiabilité runtime et validation intégrée MIRA

> **Pour l’exécution :** utiliser `superpowers:executing-plans` et travailler nativement dans le workspace. L’utilisateur a demandé de ne pas utiliser d’agents. Suivre les étapes dans l’ordre; elles utilisent les cases à cocher.

**But :** rendre les correctifs de stabilisation vérifiables sur les deux systèmes et bases supportés, bloquer proprement le rappel avec des embeddings incompatibles et prouver le partage réel du daemon entre clients.

**Architecture :** la CI fournit les compilateurs CGO et bases nécessaires; l’application démarre en mode diagnostic/migration quand les vecteurs sont incompatibles, mais bloque les opérations sémantiques jusqu’à `mira reembed`. Des tests de processus exercent un seul daemon SQLite/PostgreSQL à travers deux clients MCP et un hook.

**Technologies :** Go 1.25, `go-sqlcipher` avec FTS5/CGO, GitHub Actions, SQLite, PostgreSQL avec pgvector, MCP stdio, daemon HTTP local.

**Spécification :** [fiabilité runtime](../../specs/2026-10-29-mira-runtime-verification.md)

## Contraintes globales

- Préserver les 22 outils MCP par défaut, HNSW, le fallback, les hooks, le mode autonome et les API existantes.
- Ne pas changer le modèle d’embedding par défaut ni masquer une erreur de compatibilité derrière un résultat vide.
- Une migration de vecteurs est atomique; `mira reembed` reste disponible dans l’état incompatible.
- Les tests PostgreSQL utilisent une base jetable au nom suffixé par `_test`.
- Les hooks continuent d’échouer sans bloquer l’agent si le daemon est indisponible.

## Points de revue

- Hash de modèle différent avec même dimension : le rappel et les nouvelles écritures sémantiques doivent s’arrêter avant toute utilisation de vecteur.
- Dimension différente ou vecteurs de plusieurs modèles : diagnostic aussi clair que pour un hash différent.
- Échec au milieu du ré-encodage : les anciennes lignes restent intactes et le rappel reste bloqué.
- Deux clients qui écrivent au même instant : aucun second runtime/index propriétaire et toutes les écritures validées deviennent visibles.
- Tests Windows : les fixtures ne dépendent ni d’un chemin global ni de permissions administrateur.

---

### Tâche 1 : rendre les suites natives exécutables dans la CI

**Fichiers :**
- Modifier : `.github/workflows/ci.yml`
- Modifier : `cmd/mira/agent_test.go`
- Modifier : `internal/config/config_test.go`
- Modifier : `internal/adapters/storage/postgres_repository_integration_test.go`
- Test : `internal/config/local_auth_windows_test.go`

- [x] **Étape 1 : rendre les tests de chemin portables** `TestResolveConfigPath_EnvVar`, `TestFallbackConfigDir_HomeSet` et `TestFallbackConfigDir_HomeEmpty` dans `internal/config/config_test.go`: construire les chemins attendus avec `filepath` et fixer/nettoyer `USERPROFILE` pour couvrir le fallback voulu sans dépendre du profil réel de la machine.
- [x] **Étape 2 : corriger la fixture Windows** `TestAgentInstallDoctorMatrixUsesProjectOwnedArtifacts` pour qu’elle crée son exécutable factice sous `t.TempDir()` et le fournisse à l’installation; supprimer la dépendance au chemin global `C:\bin\sh`.
- [x] **Étape 3 : ajouter une matrice Windows de tests** qui configure MSYS2/CGO comme le job de build, puis exécute `go test -tags fts5 ./...`.
- [x] **Étape 4 : ajouter un service PostgreSQL/pgvector jetable** au job Linux, définir `MIRA_POSTGRES_URL` vers une base terminant par `_test`, et utiliser `MIRA_REQUIRE_POSTGRES=1` pour faire échouer le job si le test d’intégration est ignoré.
- [x] **Étape 5 : exécuter la suite Linux** avec CGO/FTS5/race, SQLite et PostgreSQL requis, puis `node --test tests/*.test.mjs`; les suites locales passent.
- [x] **Étape 6a : exécuter la suite Windows native** avec MSYS2 UCRT64, CGO/FTS5 et SQLite requis; la suite locale passe le 2026-11-16.
- [x] **Étape 6b : exécuter le test PostgreSQL** avec le service pgvector jetable dans la validation Linux locale; l’intégration requise passe.
- [ ] **Étape 6c : exécuter la matrice complète dans GitHub Actions.** Le workflow est configuré, mais la CI distante n’a pas été déclenchée.

**Livrable vérifiable :** la CI montre les résultats complets Linux, Windows et PostgreSQL; aucun test requis n’est ignoré et la compilation seule ne marque pas la suite comme réussie.

### Tâche 2 : bloquer les opérations avec des vecteurs incompatibles

**Fichiers :**
- Créer : `internal/app/embedding_compatibility.go`
- Créer : `internal/app/embedding_compatibility_test.go`
- Modifier : `internal/app/main.go`
- Modifier : `internal/app/health.go`
- Modifier : `internal/app/embedding_migration_test.go`
- Test : `cmd/mira/main_test.go`
- Test : `internal/app/embedding_migration_integration_test.go`

**Contrat :** l’application expose un état de compatibilité calculé sur les embeddings persistés. Si hash, dimension ou couverture des vecteurs ne correspond pas au modèle actif, les cas d’usage qui encodent ou rappellent refusent avec une erreur identifiable et une instruction `mira reembed`. Diagnostics, export et migration restent accessibles. `ReembedAll` utilise le modèle configuré sans passer par le garde des opérations normales; après promotion et indexation réussies, l’état est recalculé.

- [x] **Étape 1 : ajouter les tests** de refus sûr, statut/doctor, requêtes E5, couverture manquante et migration interrompue/réussie.
- [x] **Étape 2 : exécuter les tests ciblés** `go test -tags fts5 ./internal/app ./cmd/mira`; les chemins SQLite sont ignorés localement avec un message explicite quand CGO manque et exigés par la CI.
- [x] **Étape 3 : implémenter l’inspection de compatibilité** à partir des lignes faisant autorité et du hash/dimension de configuration; distinguer base vide, base compatible et migration requise.
- [x] **Étape 4 : appliquer le garde** à tous les chemins normaux de recall, recherche sémantique, stockage et mise à jour; préserver les opérations non vectorielles et le chemin `ReembedAll`.
- [x] **Étape 5 : mettre à jour l’état et l’index après promotion** uniquement une fois le commit confirmé; sur erreur, garder le diagnostic migration requise et les anciens vecteurs.
- [x] **Étape 6 : ajouter un test d’intégration SQLite et PostgreSQL** qui change hash/dimension, vérifie le refus, exécute une migration avec embedder de test, puis vérifie le rappel et l’index restaurés.
- [x] **Étape 7 : lancer les tests ciblés puis préparer la matrice complète de la tâche 1.** Les tests ciblés passent; les suites Linux et Windows natives ainsi que PostgreSQL ont ensuite passé localement. La CI distante reste à exécuter.

**Livrable vérifiable :** aucun rappel n’utilise silencieusement un vecteur produit par un modèle différent; l’utilisateur peut réparer l’état sans supprimer ses mémoires.

### Tâche 3 : vérifier le partage daemon–clients de bout en bout

**Fichiers :**
- Créer : `cmd/mira/daemon_integration_test.go`
- Modifier : `cmd/mira/daemon.go` uniquement si les tests révèlent un défaut de protocole ou de cycle de vie
- Modifier : `.github/workflows/ci.yml` pour exécuter le scénario dans les jobs SQLite et PostgreSQL

- [x] **Étape 1 : ajouter les scénarios** de partage MCP/hook, propriétaire unique, écritures concurrentes, mises à jour et suppressions.
- [x] **Étape 2 : démarrer un seul daemon** par base temporaire; attacher deux processus clients MCP stdio et transmettre un événement hook authentifié au même runtime.
- [x] **Étape 3 : vérifier le cycle complet** : client A stocke, client B rappelle; le hook rappelle; mises à jour/suppressions visibles; seconde tentative de propriétaire refusée.
- [x] **Étape 4 : couvrir SQLite et PostgreSQL** dans les scénarios sans téléchargement de modèle; les deux variantes sont activées par la configuration CI.
- [x] **Étape 5 : exécuter les tests ciblés**; les scénarios SQLite/PostgreSQL passent localement. La vérification CI distante complète reste à faire.

**Livrable vérifiable :** les deux backends passent les scénarios multi-processus avec un propriétaire unique du modèle/index et une visibilité immédiate des écritures validées.

## Porte de fin

- [ ] La CI GitHub Actions distante n’a pas encore tourné; les suites Linux, Windows et PostgreSQL ont passé localement.
- [x] `git diff --check` et `git diff --cached --check` sortent avec le code 0; Git n’émet que les avertissements de conversion LF/CRLF. Les tests ciblés et suites locales requises passent.
- [x] Le journal conserve l’environnement initial (Windows, Go 1.27, `CGO_ENABLED=0`) et ajoute la validation Windows native du 2026-11-16 (Go 1.27, CGO/FTS5/SQLite); les résultats CI distants restent à recueillir.
