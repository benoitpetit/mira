# Plan — évaluation réelle de la qualité du rappel MIRA

## État d’avancement

- **Terminé :** loaders LoCoMo/LongMemEval, matrices d’ablation, bootstrap apparié, mesures d’encodage/démarrage/mémoire, locks des modèles, rapports agrégés sans texte, validations locales Linux/Windows et suite Go complète.
- **En attente :** aucun rapport complet LongMemEval MiniLM n’est disponible. Le diagnostic séquentiel du 2026-11-27 a atteint 3,82 Gio sur une limite Docker de 4 Gio avant le rappel; il a été arrêté avec 1,94 Gio libres sur l’hôte et sans rapport. Le chargeur a depuis été modifié pour décoder en flux (commit `ee022be`), mais son effet mémoire sur le corpus réel n’a pas encore été mesuré. Un run E5 LoCoMo complet avait été lancé avec le protocole 1 warm-up/3 répétitions; au dernier contrôle avant la pause demandée par l’utilisateur (2026-11-27 17:57:32 UTC), il avait 25 rappels terminés et aucun rapport. Son état courant n’a pas été vérifié. E5 LongMemEval n’a pas été lancé.
- **Résultats vérifiés :** nouveau rapport LoCoMo MiniLM `benchmarks/results/locomo-full-20261127T171631Z.json` : 1 976 requêtes, 10 exclues, 0 échec; `Recall@5=0.03170`, `Recall@10=0.06337`, `Recall@20=0.12914`, `MRR=0.03595`, `nDCG@10=0.03003`. Il ne contient que la catégorie `en`, utilise 1 warm-up/3 répétitions et passe le validateur. Il complète le rapport exploratoire du 2026-10-29, mais ne justifie pas un changement de défaut.
- **Incident de campagne :** le premier LongMemEval s’est arrêté sur OOM alors qu’un parseur du JSON complet tournait dans la même VM Docker. Le workspace partiel a été supprimé et un run complet a ensuite été relancé seul en tâche détachée. Les contrôles du 2026-11-16 n’ont trouvé aucun processus/conteneur actif; le nouvel essai Linux a aussi été arrêté sous pression mémoire, sans rapport complet. Le décodeur incrémental a été ajouté ensuite; aucun nouveau run réel ne l’a encore mesuré.
- **À faire :** quand l’utilisateur reprend le suivi E5, vérifier/valider son rapport LoCoMo puis comparer les rapports complets. Faire d’abord un diagnostic MiniLM LongMemEval borné avec le chargeur en flux, puis établir les baselines complètes et lancer E5 LongMemEval si les ressources le permettent. Les ablations ciblées du 2026-10-29 restent des diagnostics, pas une comparaison réelle complète. La matrice GitHub Actions distante n’a pas été déclenchée; rien n’a été poussé.

> **Pour l’exécution :** utiliser `superpowers:executing-plans` et travailler nativement dans le workspace. L’utilisateur a demandé de ne pas utiliser d’agents. Suivre les étapes dans l’ordre; elles utilisent les cases à cocher.

**But :** mesurer la qualité du rappel réel en français, en anglais et sur le code; comparer l’embedder actuel et un modèle multilingue; mesurer chaque facteur sans réduire les fonctions ou changer les défauts.

**Architecture :** étendre `internal/benchmark` avec des adaptateurs locaux LoCoMo/LongMemEval et un jeu diagnostique MIRA, puis produire des rapports d’évaluation séparés du snapshot synthétique de release. Les rapports ne contiennent aucun texte de conversation et l’ablation n’agit que dans le banc de mesure.

**Technologies :** Go 1.25, `internal/benchmark`, commandes `cmd/mira-benchmark`, jeux JSON locaux, schéma JSON versionné, bootstrap apparié.

**Spécification :** [qualité mesurée du rappel](../../specs/2026-10-29-mira-quality-evaluation.md)

## Contraintes globales

- Lire les datasets d’un chemin local explicite; ne jamais les inclure, téléverser ou envoyer leur texte à un juge ou modèle externe.
- Respecter la licence non commerciale LoCoMo; enregistrer source, révision et checksum.
- Ne jamais mettre les questions, réponses gold ou jugements dans le corpus indexé.
- Le profil de production complet demeure la baseline; aucune ablation ne modifie les paramètres/defaults du produit.
- Aucun changement de modèle, expansion ou facteur par défaut sur la seule base de résultats synthétiques ou d’un seul sous-ensemble.

## Points de revue

- Correspondance question → preuves gold : le loader rejette les références absentes et n’indexe pas le gold.
- Français, anglais mixte et code : chaque query est étiquetée et évaluée séparément.
- Absence de dataset ou source non valide : arrêt clair sans téléchargement réseau.
- Profil `full` : métriques identiques au runner de qualité normal à données/protocole identiques.
- Rapport : pas de contenu brut ni d’identifiants sensibles provenant des conversations.

---

### Tâche 1 : charger les corpus conversationnels sans fuite de réponses

**Fichiers :**
- Créer : `internal/benchmark/conversation_dataset.go`
- Créer : `internal/benchmark/conversation_dataset_test.go`
- Créer : `benchmarks/datasets/mira-targeted-v1.json`
- Modifier : `internal/benchmark/dataset.go`
- Modifier : `.gitignore`
- Modifier : `benchmarks/README.md`

- [x] **Étape 1 : ajouter des fixtures originales minimales** pour les structures LoCoMo et LongMemEval, avec cas de fuite gold, preuve inconnue et langues.
- [x] **Étape 2 : exécuter** `go test -tags fts5 ./internal/benchmark`; le paquet passe sur le poste local.
- [x] **Étape 3 : adapter les formats** vers mémoires, requêtes et jugements; préserver révision, licence et checksum source.
- [x] **Étape 4 : créer le jeu diagnostique MIRA** avec exemples originaux `fr`, `en`, `mixed` et `code`, distinct des datasets réels.
- [x] **Étape 5 : protéger les chemins locaux** `benchmarks/data/locomo/` et `benchmarks/data/longmemeval/`; le loader exige un fichier local et ne télécharge rien.
- [x] **Étape 6 : documenter** installation locale, licences, mapping des preuves, confidentialité et séparation entre mémoires, queries et réponses attendues.
- [x] **Suivi mémoire :** décoder les enregistrements LoCoMo/LongMemEval un par un et calculer le checksum en flux sans copier le fichier complet. `TestDecodeConversationArrayProcessesRecordsIncrementally` vérifie que le premier record est traité avant la lecture du suivant; l’effet mémoire sur le corpus réel reste à mesurer.

**Livrable vérifiable :** les fixtures tests passent, les vrais corpus restent hors Git, et le loader ne peut pas faire fuiter les réponses gold dans l’index.

### Tâche 2 : exécuter les évaluations et ablations de façon reproductible

**Fichiers :**
- Créer : `internal/benchmark/ablation.go`
- Créer : `internal/benchmark/ablation_test.go`
- Créer : `internal/benchmark/evaluation_report.go`
- Créer : `internal/benchmark/evaluation_report_test.go`
- Modifier : `benchmarks/schema/v1.schema.json`
- Créer : `benchmarks/models/multilingual-e5-small.lock.json` après vérification du modèle exact
- Modifier : `internal/benchmark/command.go`
- Modifier : `internal/benchmark/quality.go`
- Modifier : `internal/benchmark/metrics.go`
- Modifier : `cmd/mira-benchmark/main.go`

**Interface CLI :**

```text
mira-benchmark evaluate --dataset <locomo|longmemeval|mira-targeted> --data-dir <local-path> --model <locked-model> --ablation <full|all|without-factor> --out-dir <local-path>
```

`without-factor` accepte `relevance`, `density`, `recency`, `quality`, `belief`, `overlap`, `session`, `causal`, `diversity` ou `query-expansion`. `all` exécute le profil `full`, chaque retrait individuel et l’expansion désactivée à part. Les rapports incluent la variante, l’identité/checksum du dataset, le modèle/hash/dimension, le backend, l’environnement, les mesures par query/langue et les échantillons de latence; ils omettent le texte des queries, mémoires et réponses.

- [x] **Étape 1 : écrire** les tests de variantes/ablation, équivalence du profil complet, isolement des défauts produit, absence de texte brut et validation de provenance.
- [x] **Étape 2 : exécuter** les tests RED puis GREEN; la suite Go complète passe localement sous Windows avec CGO/SQLite actif.
- [x] **Étape 3 : ajouter les variantes benchmark-only** avec les neuf retraits séparés et expansion on/off; la configuration par défaut de `internal/config` reste inchangée.
- [x] **Étape 4 : étendre le runner `evaluate`** aux variantes et modèles; chaque variante utilise une base SQLite temporaire isolée.
- [x] **Étape 5 : compléter les mesures** : MRR, `Recall@5/10/20`, `nDCG@10` par langue, latence de rappel, démarrage, encodage query/passage et mémoire du processus.
- [x] **Étape 6 : calculer les intervalles bootstrap appariés à 95 %**, avec graine et nombre de rééchantillonnages enregistrés.
- [x] **Étape 7 : verrouiller le candidat** avec révision et checksums des artefacts; le runner refuse les modèles qui ne correspondent pas au lock local.

**Livrable vérifiable :** un rapport versionné, validé par schéma et reproductible compare le profil complet, les dix ablations et chaque modèle; les rapports n’exposent pas le corpus.

### Tâche 3 : appliquer les portes de décision et publier les résultats factuels

**Fichiers :**
- Modifier : `benchmarks/README.md`
- Modifier : `docs/FEATURES.md`
- Modifier : `README.md`
- Modifier : `README_FR.md`
- Créer : `benchmarks/results/README.md` ou documenter un chemin de résultats local ignoré
- Test : `internal/benchmark/report_test.go`

- [x] **Étape 1a : baseline MiniLM LoCoMo et jeu ciblé.** Le rapport LoCoMo complet et son protocole sont validés.
- [ ] **Étape 1b : baseline MiniLM LongMemEval complète.** Le run de 2026-11-28 a été arrêté après environ 21 h à 10 873/22 407 mémoires, sans rapport. Le mini diagnostic validé `benchmarks/results/longmemeval-full-mini-diagnostic-20261129T214456Z.json` couvre 10/470 questions et 99 mémoires en 12 min 15; ses métriques sont diagnostiques et ne remplacent pas la baseline complète.
- [x] **Étape 2a : candidat multilingue sur le jeu ciblé.** Les rapports et ablations E5 du jeu ciblé sont présents.
- [x] **Étape 2b1 : candidat multilingue LoCoMo.** Rapport E5 complet validé et comparé par bootstrap apparié; les cinq métriques sont significativement inférieures à MiniLM en anglais. Latence E5 environ 3,4× supérieure au p50. Ce corpus ne permet aucune conclusion sur le français/mixte.
- [x] **Étape 2b2 : candidat multilingue LongMemEval.** Non exécuté après l’échec d’E5 au seuil de non-régression anglaise et à la porte de latence sur LoCoMo; MiniLM reste le défaut.
- [x] **Étape 3 : appliquer le seuil modèle.** MiniLM reste le défaut : E5 échoue au garde-fou de non-régression anglaise sur LoCoMo. Aucun changement de défaut n’est retenu; l’avantage français/mixte d’E5 reste non démontré.
- [x] **Étape 4 : garder les neuf facteurs et l’expansion activés par défaut.** Les ablations restent limitées au banc d’évaluation.
- [x] **Étape 5 : limiter les rapports** aux agrégats, métriques et provenance; les rapports n’embarquent ni requêtes, ni mémoires, ni réponses.
- [x] **Étape 6 : exécuter les validations locales** : Go Linux sous Docker avec CGO, SQLite, PostgreSQL et `-race`; Windows avec CGO/SQLite (et un passage complémentaire avec PostgreSQL); `node --test tests/*.test.mjs`; validation des rapports ciblés et `git diff --check`. Les deux environnements locaux passent. Le workflow GitHub Actions distant reste à exécuter : `gh auth status` signale un jeton invalide et la branche contient des changements locaux non publiés.

**Livrable vérifiable :** les conclusions décrivent les mesures et leur portée; le modèle et les fonctionnalités restent inchangés tant que les portes ne sont pas satisfaites.

## Porte de fin

- [ ] Les résultats réels couvrent LoCoMo, LongMemEval et le jeu diagnostic ciblé; le mini LongMemEval est maintenant disponible, mais la baseline complète reste ouverte. La comparaison E5 LongMemEval reste écartée après l’échec du garde-fou LoCoMo.
- [x] Les variantes couvrent le profil complet, chacun des neuf facteurs retiré individuellement et l’expansion séparément.
- [x] Le rapport mini LongMemEval valide sa provenance sans inclure le texte des données; il porte toutefois `source.dirty=true` à cause de la normalisation CRLF du montage Windows sous Debian. Les rapports complets LoCoMo MiniLM/E5 et ciblés restent validés.
- [ ] Produire et valider un rapport LongMemEval complet; le rapport mini ne le remplace pas.
- [x] Aucun changement de défaut n’est inclus; MiniLM est conservé après la régression E5 constatée sur LoCoMo.
