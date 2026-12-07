# Second cerveau MIRA — cohérence, robustesse et rappel par besoin

> 5 décembre 2026 · main `7d368c9` · synthèse de trois audits indépendants en lecture seule :
> logique du rappel, cycle de vie mémoire, et preuves benchmark. Les faits sont sourcés
> fichier:ligne ; les pistes non mesurées sont explicitement marquées comme telles.

## 1. Verdict global

MIRA a une **base solide** (transactions, migrations, états de cycle devie, révocation, reindex,
instrumentation locale), mais trois écarts structurels l'empêchent d'être le « second cerveau »
décrit :

1. **Le rappel est similarity-driven.** Le besoin n'a aucune représentation dans le pipeline : la
   question est réduite à une moyenne d'embeddings de variantes lexicales et à une requête FTS5 en
   `OR`. Cause, temps, négation, comparaison, décision ne changent ni le pool, ni le score, ni
   l'allocation.
2. **Des défauts de robustesse confirmés existent sur le chemin le plus utilisé** (MCP/agent),
   notamment une dédup désactivée par la provenance et une révocation qui peut devenir impossible.
3. **Les benchmarks ne mesurent pas l'utilité** : jugements uniformes, pas de réponse générée, pas
   d'intention, budget/wing différents de la production. Les gains mesurés (Lot B) sont réels sur
   MRR/nDCG, mais ne prouvent pas un rappel « par besoin ».

## 2. Défauts confirmés — à corriger avant tout travail d'algorithme

| ID | Gravit | Défaut | Preuve |
|---|---|---|---|
| **B1** | 🔴 | Tout `mira_store` (MCP) et toute capture agent injectent `Provenance`, ce qui **saute le mutex et `FindDuplicate`** : un retry du même texte crée deux verbatims, deux embeddings, deux supports de croyance. REST/CLI dédupliquent, MCP non → comportement dépendant du transport. | `controller.go:830-840`, `agentbridge/mira_backend.go:145-152`, `store_memory.go:235-244` |
| **B2** | 🔴 | Aucune contrainte `UNIQUE` en base sur l'identité métier : dédup = `SELECT` puis `INSERT` séparés, mutex local à l'instance. Deux processus PostgreSQL peuvent créer des doublons actifs. | `migrations/001_initial.up.sql:10-39`, `postgres_repository.go:1585-1608`, `store_memory.go:111-113` |
| **B3** | 🔴 | Une synthèse `contested` par une contradiction légitime est **révoquée à jamais impossible** : le marker `consolidation_revoked` manquant fait échouer la révocation, et aucun chemin ne lève le `contested`. | `lifecycle.go:258-264`, `causal_lifecycle.go:94-103`, `revoke_consolidation.go:80-103` |
| **B4** | 🔴 | Une seule source modifiée après consolidation (ex. `UPDATES`/`CONTRADICTS`) fait échouer **toute** la révocation par rollback, y compris pour les sources intactes. | `lifecycle.go:186-205`, `causal_lifecycle.go:88-92`, `revoke_consolidation.go:90-95` |
| **G1** | 🟠 | Retirer la clé de chiffrement d'un index existant provoque un rebuild SQL puis un `Save()` **en clair**, silencieusement. | `main.go:462-466,468-492,774-784`, `hnsw_store_unix.go:578-586` |
| **G2** | 🟠 | `GetAllEmbeddings` SQLite ignore les erreurs de `Scan` et remplit les vecteurs tronqués de zéros → vecteur nul accepté par `BuildFromStore` ; PostgreSQL propage l'erreur. Parité cassée. | `sqlite_repository.go:1968-1993`, `postgres_repository.go:1387-1393`, `hnsw_store_unix.go:442-446` |
| **G3** | 🟠 | `CalibrationForSource` joint les sources de croyances **sans filtre `status`** : une croyance rétractée continue d'influencer le score. | `belief_repository.go:368-374,386-400,463-478` vs `ARCHITECTURE.md:412-414` |
| **G4** | 🟠 | Consolidation/révocation commitent puis échouent sur la réparation d'index : output `nil`, clusters restants non traités, aucun bilan partiel. `mira reindex` est documenté mais l'appelant ne sait pas ce qui a été appliqué. | `consolidate_memories.go:267-276`, `revoke_consolidation.go:97-103` |
| **G5** | 🟠 | Le lock du daemon est relâché juste avant de lancer l'enfant : deux `mira start` simultanés peuvent lancer deux proses ; le second échoue alors qu'un daemon tourne. | `cmd/mira/daemon.go:229-248` |
| **G6** | 🟠 | En budget serré, le rendu dégrade `Verbatim → Compressed → Fingerprint → Header` alors que le `header` est plus informatif que le `fingerprint` ; l'agent peut recevoir `[|unknown] → T0:uuid`. | `fingerprint_renderer.go:19-31,60-88`, `recall_memory.go:1656-1662` |
| **M1** | 🟡 | `budget=1` → `int(1×0,8)=0` → rappel vide, seeds inclus. | `recall_memory.go:399-402,1451-1453` |
| **M2** | 🟡 | `Drift` lit un historique qui exclut les snapshots compactés → faux signal de capture. | `agentmemory/runtime.go:488-495,1046-1060` |
| **M3** | 🟡 | Synthèse sans LLM = `strings.Join` tronqué à 500 caractères, sans pointeur vers le texte intégral. | `consolidate_memories.go:184-190` |
| **M4/M5/M6/M7** | 🟡 | Troncature à la seconde des bornes temporelles ; erreurs de projection de tags/causalité seulement loggées ; import duplique (même provenance que B1) ; migrations `.down.sql` jamais exécutées. | `temporal.go:8-13`, `memory_derived_index.go:20-36`, `main.go:1913`, `migrations.go:49-58` |

**Incohérences doc↔code** : `FEATURES.md:137` (« exact deduplication » faux pour MCP),
`CHANGELOG.md:24` (« retry conserve l'ID » faux pour MCP/agent/import), `ARCHITECTURE.md:396`
(health-check ne distingue pas manquants/orphelins — un delta agrégé peut s'annuler),
`config.go:23` (`CurrentVersion=0.9.1` alors que le CHANGELOG a des `Unreleased`).

## 3. Pourquoi le rappel n'est pas need-driven

La chaîne réelle (`recall_memory.go:377-869`) : expansion lexicale → embedding moyen → HNSW + FTS5 →
RRF par rangs → filtres durs → scoring CBA multiplicatif → clustering → élagage IQR → greedy
`Score/coût` → tri par `Confidence`.

| Mécanisme | Ce qui se passe | Pourquoi ce n'est pas le besoin |
|---|---|---|
| Expansion | 4 variantes lexicales moyennées (`query_expander.go:44-99`) | `why/when/compare/not` sont des tokens, pas des opérateurs ; `Temperature` configuré mais jamais lu |
| FTS5 | tous les termes en `OR` (`util/fts5.go:11-24`) | « arrêté d'utiliser Redis » accepte un souvenir qui mentionne seulement « Redis » |
| RRF | `1/(k+rang)`, k=60 (`recall_fusion.go:24-43`) | le score BM25 est perdu ; `Candidate` ne stocke que des rangs |
| CBA | cosinus × densité × recency × confidence × freshness × lifecycle × belief × overlap × causal × session × diversity (`recall_memory.go:1018-1165`) | la similarité domine ; densité/confiance sont des qualités intrinsèques, pas une réponse à la question ; l'âge est compté deux fois (`:1089`, `:1047`) |
| Causalité | ≤ +15 %, paires **non orientées**, seulement entre candidats déjà dans le pool (`recall_memory.go:1105-1117,1481-1521`) | `GetParents`/`GetChildren`, `Weight`, `Evidence`, `Detector` jamais utilisés au rappel ; la direction cause→effet est perdue |
| Contradiction | facteur 1 avec commentaire « keep both » (`:1112-1113`) | une contradiction confirmée rend l'ancien `contested` → filtré → le conflit n'est **jamais** montré |
| Temps | `filterCandidatesValidAt(time.Now())` (`:503`) et `CreatedAt`-recency | une question sur le passé exclut le fait historique ; `at` n'existe pas dans `RecallMemoryInput` |
| Allocateur | `Score / coût`, réserves 15 % seeds et 20 % identité inconditionnelles (`:595-623,743-747,1609-1617`) | le budget est économique, pas fonction du besoin ; seeds = `CausalPenalty=1` et `diversityBoost=1` forcés (`:769-816`) |
| Reranker | post-clustering, post-élagage, désactivé (`:590-593`, `config.go:472`) | même activé, il ne peut pas récupérer une preuve éjectée |

**Conséquences attendues (déduites du code, pas hypothétiques)** :
- « Quand avons-nous migré ? » → le fait historique `ValidUntil` dépassé est exclu, un souvenir
  récent mentionnant Postgres est favorisé par recency.
- « Pourquoi avons-nous abandonné Redis ? » → aucun parcours causal, boost ≤15 %, un souvenir
  « Redis » à densité élevée peut gagner.
- « Compare A et B » → clustering 0,88 et `1−maxOverlap` pénalisent précisément la co-présence.
- « Nous n'utilisons plus Redis » → `Data.Negated` augmente la confidence de +0,05 mais n'affecte
  ni le score ni le rendu (`extraction_quality.go:45-46`).
- « X est faux, c'était vrai avant » → conflit invisible dans les deux cas (contested filtré, ou
  facteur 1).

## 4. Ce que les benchmarks prouvent — et ne prouvent pas

**Prouvé** (protocole identique, bootstrap apparié) : Lot B améliore MRR +0,0128
[+0,0044 ; +0,0214] et nDCG@10 +0,0127 [+0,0040 ; +0,0208] ; Lot A (pools/beam élargis) régresse
de −0,036 recall@5 ; le dump prouve que 46,2 % des preuves sont éjectées par l'**allocator**, 6,2 %
par le pool, 0 % par le clustering et l'élagage ; deux correctifs d'allocator (seeds par Relevance,
coût `/4.0`) n'ont montré aucun gain.

**Non prouvé** : recall@5 significativement meilleur (IC inclut 0), comparabilité du 21,46 % local
avec le 20,49 % publié (1/3 vs 0/1 répétitions, ~30 commits d'écart), et surtout **aucune mesure du
besoin** : les 2 800 jugements LoCoMo sont de grade 2 uniforme (une mémoire = un tour), sans
réponse générée, sans type d'intention, sans conflit temporel annoté.

**Effet « agrafe »** : 42,7 % des top-5 occupés par des mémoires génériques présentes dans ≥1 % des
requêtes (34,1 % avec Lot B) ; P@5 réel = 5,16 % ; 56,3 % de recouvrement des top-5 entre baseline
et Lot B. Le prior de ressemblance domine. Le Lot B progresse sur temporel/single-hop mais
**régresse sur image et open-domain** — l'agrégat masque l'arbitrage.

**Non transposable à un agent** : budget benchmark 1024 vs 2000–4000 en prod, wing unique par
conversation, pas de session, d'identité, de consolidation ni de génération. Les rapports locaux ne
stockent **pas le hash du binaire** (3 variantes différentes affichaient le même commit source) —
à corriger pour la reproductibilité.

## 5. Remédiation priorisée

### Vague 0 — Correction des invariants (bloquante, avant algorithmique)
1. **Découpler identité et provenance** : dédup dans la persistance avec contrainte d'unicité
   transactionnelle (`ON CONFLICT DO NOTHING RETURNING` côté PostgreSQL), table de provenance
   séparée, une seule règle pour MCP / agent / REST / CLI / import → B1, B2, M6, et les deux
   incohérences doc.
2. **Machine à états typée unique** : `Transition(from,to,cause)`, `state_reason`, `revoked_marker`,
   révocation idempotente par cause et partielle avec rapport → B3, B4, G4.
3. **Index atomique et vérifiable** : `BuildFromStore`+`Save` factorisés, clé appliquée au candidat,
   refus de suppression de clé sans migration explicite, erreurs `Scan` propagées, health-check par
   ensembles d'UUID → G1, G2, incohérence health.
4. **Projections de croyances** : filtre `status='active'`, rafraîchissement transactionnel sur
   rétractation, test d'invariant → G3.
5. **Petits corrects sûrs** : `header` avant `fingerprint`, budget effectif plancher 32, test
   `budget=1` → G6, M1.

### Vague 1 — Rendre le rappel need-driven (expérimental, mesuré après la vague 0)
1. **Parser d'intention déterministe** avant embedding : vecteur `{time, cause, negation,
   comparison, obligation, decision, identity}` dérivé de la question ; utilisé pour pondérer les
   pools, exiger le budget verbatim sur les preuves, et choisir le mode de rendu.
2. **`NeedMatch` dans le score et l'allocateur** : `gain = Score × NeedMatch / coût`, construit
   depuis les champs déjà extraits (`Decision`, `Reason`, `Deadline`, `ValidFrom/Until`, `Negated`,
   type d'arête, statut de croyance) ; corriger seeds (diversité/causalité) en même temps.
3. **Causalité directionnelle au rappel** : `GetParents`/`GetChildren`, expansion du pool par
   l'autre extrémité, et présentation explicite des conflits (les deux côtés + statut) au lieu du
   silent drop.
4. **Temps de requête explicite** : champ `at` dans `RecallMemoryInput`, `filterCandidatesValidAt(at)`,
   séparer `CreatedAt`/recency de la vérité historique (`Date`/`ValidFrom`).
5. **Conserver l'intensité des pools** (cosinus + BM25 dans `Candidate`) ; ne déplacer le reranker
   avant clustering/élagage **que si** on le réactive avec un vrai modèle de second stade.

### Vague 2 — Évaluation capable de trancher
- Hash du binaire dans chaque rapport + ≥5 runs indépendants par variante.
- 5 cas contrefactuels locaux (mêmes mots/intention différente ; paraphrase vs piège lexical ;
  conflit temporel ; multi-hop avec supersession ; décision vs bruit « agrafe ») avec vérification
  attendue : top-1 différent, Jaccard@5 faible, complétude multi-hop, conflit visible.
- Jeu étiqueté par type de besoin + juge de réponse local ; métriques P@5, complétude multi-hop,
  coût par hit utile, taux d'« agrafe », taux de preuve rendue en `HEADER`.

**Ne pas refaire** (déjà mesuré et rejeté) : pools 500/ef_search 300, seeds par Relevance, coût
`runes/4.0`, swap e5-small non téléchargé, élargissement aveugle du pool.

## 6. Décision requise

La vague 0 corrige des défauts **confirmés** et doit passer en premier — en particulier B1/B3/B4 qui
affectent la fiabilité même du « second cerveau ». La vague 1 change la nature du rappel et doit être
implémentée comme expérimentation mesurée avec le protocole de la vague 2, pas livrée sur la foi
d'une similarité améliorée. Aucune de ces vagues n'est implémentée dans ce document.
