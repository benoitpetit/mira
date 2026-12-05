# Précision du rappel MIRA — analyse et plan d'amélioration

> 4 décembre 2026 · main 42fadb6 · analyse post-remédiation v0.9.1, basée sur deux revues
> indépendantes du code (pipeline de rappel) et des données (rapports LoCoMo réels).

## 1. État mesuré (corpus LoCoMo, retrieval-only)

| Métrique | v0.9.1 publié (92f38a3) | main (42fadb6, run du jour) | Écart |
|---|---|---|---|
| Recall@5 | 20,49 % | **21,46 %** | +0,010 (~1 SE, n=1976) |
| Recall@10 | 29,88 % | 30,93 % | +0,010 |
| Recall@20 | 38,17 % | 39,08 % | +0,009 |
| MRR | 15,04 % | 15,58 % | +0,005 |
| nDCG@10 | 17,21 % | 17,80 % | +0,006 |

Protocole quasi identique (dataset 3eb6f2c5, MiniLM c21050a7, budget 1024, code benchmark
octet-pour-octet identique). Différences : 1 warmup / 3 répétitions contre 0/1, deux commits
vectoriels (8c36f87, 39d88ef) entre les deux, hôte non publié côté référence.

## 2. Ce que les données disent (1 976 requêtes, 2 800 jugements reconstruits)

1. **52,7 % des requêtes (1 041) n'ont AUCUNE mémoire pertinente sélectionnée** — le goulot est
   en amont du classement final (pool ou sélection), pas le fine-ranking.
2. Quand un hit existe : 485 en rangs 1-5, **218 en rangs 6-10, 182 en rangs 11-20** — 23 % des
   requêtes avec hit sont confinées au-delà du top-5 (ré-ranking / sélection).
3. **14,4 % des appels du pool dense reçoivent moins de 200 candidats** (min 20) alors que
   chaque wing a au moins 369 mémoires : la traversée HNSW globale (beam efSearch=100, M=32)
   converge avant de couvrir le wing. Déterministe par requête (0 variance inter-répétitions).
4. **Multi-preuves = point faible** : 21 % de la population, recall@5 **0,107** contre
   **0,244** pour les single-preuves. Le LoCoMo multi-hop est là où MIRA perd le plus.
5. Écart smoke (0,272 à 30 requêtes) contre full (0,215) : biais d'échantillon (z=+1,60, non
   significatif à n=30) + corpus différent (le smoke re-contraste le corpus ; désormais il
   annonce memories=X/population=Y).

## 3. Architecture du rappel — constantes et kill-zones (fichier:ligne)

Pipeline : expansion (0.6 original / 0.4 divisé entre variantes, 4 au plus) → HNSW global
top-400 (searchK = limite × 2, efSearch=100) post-filtré par wing → FTS5 top-200 → RRF k=60
égalitaire → scoring CBA **multiplicatif** (relevance × density sigmoïde K=2, μ=0.3 × recency
λ=0.001…0.5 × extraction_confidence heuristique 0.35–0.95 × validation_freshness × lifecycle ×
belief_calibration [0.75 ; 1.2] × (1−maxOverlap) × causal α=0.15 × sessionBoost 1.2 ×
diversity +0.1) × tag boost 0.05 → clustering cosinus 0.88, keep=2 → élagage adaptatif IQR sur
l'extraction confidence (plafond 0.75) → reranker heuristique **désactivé** (top-30, blend
0.7/0.3) → allocator greedy Score/coût (réserves 15 % verbatims + 20 % identité) → ordre final
Confidence desc, tie-break UUID.

Kill-zones principales :
- **K1** — extraction_confidence heuristique dans [0.35 ; 0.95] et density multiplient le
  cosinus : un turn de preuve pauvre en entités est pénalisé ×2.6 contre un turn bruité riche
  (recall_memory.go:1018-1032, extraction_quality.go:28-52).
- **K2** — Élagage IQR : environ 25 % du pool éjecté par construction sur la confidence
  (recall_memory.go:1192-1213).
- **K3** — efSearch=100 inférieur à k (jusqu'à 400/1600/6400) : les rangs ANN au-delà de 100
  sont du bruit ; le pool top-200 peut manquer de vrais top-5 (hnsw_store_unix.go:230,
  config.go:432).
- **K4** — Clustering 0.88 + keep=2 : les multi-hop du même épisode s'éjectent mutuellement
  (search_time_clusterer.go:33-71).
- **K5** — Coût tokens surestimé (mots ×1.3 ou runes ÷ 3.5) : budget 1024 → sélection moins
  profonde ; le greedy favorise les turns courts (token_budget.go:12-22).
- **K6** — Reranker lexical pur, post-clustering, top-30, blendé dans Relevance (donc
  ré-avalé par les multiplicateurs) et désactivé par défaut (config.go:472).
- Innocents : filtre de validité (muet sur LoCoMo), recency (muet en benchmark, mais
  λ=0.1 session_note est un kill latent en production), filtre wing appliqué à l'hydratation.

## 4. Incohérences constatées (doc ↔ code, code ↔ code)

1. README pseudo-code HNSW_Search(e_q, N=100) contre défaut 200 ; exemple config
   max_candidates 100 / fts5_limit 100 contre 200 (README.md:220, 803, 838).
2. « eight core signals » (README/INDEX) contre 11 facteurs réels et 9 ablations.
3. Reranker documenté « precision boost » mais désactivé par défaut (INDEX.md:55).
4. L'ordre du pipeline dans le README place le tag boost après le clustering ; il est dans le
   scoring avant (README.md:269).
5. earlyPruningThreshold : champ mort, jamais lu (main.go:595 ; struct :143/:296).
6. Density = 1.0 quand FactCount=0 — meilleur que la plupart des densités réelles (sigmoïde
   au plus ~0.73) ; inversion documentée en commentaire mais discutable (:976-983).
7. Les seeds échappent au facteur causal alors que la doc annonce un effet global (:714).
8. Les non-seeds gardent leur score capturé contre une sélection partielle (mélange de deux
   instants de scoring :1489 contre :663-728).
9. sqlite_vector_store.Search plafonné aux 600 plus récents — latent (non câblé en prod).
10. Protocole smoke : corpus re-contrasté après échantillonnage, sans disclosure — **corrigé**
    (42fadb6 : memories=X/population=Y + dataset.sample.population_memory_count).

## 5. Plan d'amélioration priorisé

**Phase 0 — instrumenter (sans toucher au rappel)**
- Dump de debug par requête (mode local uniquement) : IDs des jugements, présence et rang de
  chaque preuve dans le pool dense, lexical et fusionné, oracle@pool — pour séparer « pool
  miss » de « pool hit mais non sélectionné » pour les 52,7 % sans hit. Raisons d'exclusion
  par requête (4 sans évidence, 3 tokens non mappés, 2 malformés, 1 duplicata).

**Phase 1 — paramètres et corrections ciblées (fort impact, faible risque)**
1. hnsw.ef_search 100 → 300-400 et pools max_candidates 200 → 500, fts5_limit aligné (K3).
   **Mesuré puis annulé** — voir §7 : l'élargissement dégrade le recall@5 et double la latence.
2. Recalibrer le scoring : corriger l'inversion FactCount=0 → Density=1.0 ; passer density et
   extraction_confidence du produit à des poids sommables ou des bornes plus douces (K1) ;
   lever ou adoucir l'élagage IQR sur les corpus conversationnels (K2).
3. Chunking LoCoMo par session (aligné LongMemEval, conversation_dataset.go:279-305) : réduit
   le bruit de quasi-duplicatas, co-présente les preuves multi-turn, rend les clusters moins
   agressifs (K4). Changement d'adaptateur → nouveau run de référence.
4. Corriger les incohérences de doc (§4.1-3 et 5) et supprimer le champ mort.

**Phase 2 — algorithme (impact fort, travail réel)**
5. Reranking sémantique appliqué au pool **avant** clustering/élagage, blendé dans le score
   final (cross-encoder local ou BM25 dans Relevance) — attaque directement le top-5.
6. Fusion pondérée dense/lexical (RRF 0.6-0.7 / 0.3-0.4) + injection du score BM25.
7. Re-scoring uniforme post-sélection (éliminer le mélange de deux instants de scoring).

**Phase 3 — modèle et protocole**
8. Swap d'embedding multilingual-e5-small (support déjà implémenté, lock existant) —
   mesurable sans code, à coupler avec la calibration des λ recency pour la production.
9. Re-publier un run LoCoMo depuis main (0 warmup / 1 répétition pour une comparabilité
   stricte) puis mettre à jour la page LoCoMo du site ; le site documente déjà la chaîne de
   provenance complète.
10. Étendre les ablations : ef_search, tailles de pools, keep du clustering (micro-changes
    dans newBenchmarkApplicationVariant).

## 6. Mesurable immédiatement sans nouveau code

- Ablations ×10 avec bootstrap apparié (10 000 réplications, seed 42) : quantifie K1 (sans
  density / quality / belief), l'expansion, etc.
- mira-benchmark compare entre deux runs full à protocole identique.
- Re-calcul offline des rangs par strate (jugements reconstructibles depuis locomo10.json).
- Swap e5-small (--model multilingual-e5-small --model-dir … --model-lock …).

## 7. Validation expérimentale du 5 décembre (important)

Deux lots ont été implémentés, revus et mesurés sur un sous-ensemble LoCoMo apparié de
**500 questions** (même seed, même corpus, même modèle) :

| Variante | Recall@5 | Recall@10 | MRR | Verdict |
|---|---|---|---|---|
| base (avant lots) | 0,2093 | 0,2763 | 0,1559 | référence |
| Lot A : pools 500/500 + ef_search 300 | 0,1718 | 0,2685 | 0,1210 | **rejeté, −0,0375** |
| Lot B : densité neutre + confidence bornée + garde IQR | **0,2231** | **0,3118** | **0,1593** | **conservé, +0,0138** |
| A+B | 0,1718 | 0,2717 | 0,1212 | A domine |

Un run complet (1 976 questions) avec A+B avait aussi confirmé une régression significative :
recall@5 0,2146 → 0,1786 (Δ −0,0359, bootstrap apparié 2 000 échantillons, IC95
[−0,0488 ; −0,0227]), latence p50 ~310 → ~570 ms. Le **Lot A a été annulé** (commit de revert),
le **Lot B est conservé**. Interprétation : élargir le pool dense/lexical de 200 à 500 introduit
plus de candidats bruités dans la fusion RRF et le clustering, et l'élargissement du beam ANN
rend les rangs profonds plus bruités — la profondeur du pool n'était donc pas le goulot principal
(la cause est davantage la sélection et le scoring, §2.1-2).

Un run complet (1 976 questions, 0 échec) avec le Lot B seul, même protocole que la référence,
confirme la direction : recall@5 0,2214 (+0,0069), recall@10 0,3193 (+0,0100), **MRR 0,1685
(+0,0128, bootstrap apparié IC95 [+0,0044 ; +0,0214], significatif)** et **nDCG@10 0,1907
(+0,0127, IC95 [+0,0040 ; +0,0208], significatif)**. Recall@5/@10 sont en hausse mais leur IC
inclut zéro sur un run : la preuve solide porte sur la qualité de classement, pas encore sur le
nombre de hits dans le top-5. Latence p50 366 → 380 ms (+3,7 %, negligible). Décision : conserver
le Lot B. Piste suivante : instrumenter le pool pour localiser les 52,7 % de requêtes sans hit,
plutôt que d'élargir aveuglément le pool.

## 8. Instrumentation du pool — diagnostic définitif (5 décembre)

Un dump local par requête (optionnel, `MIRA_BENCH_POOL_DUMP`, jamais publié) a été ajouté en Phase 0
(commit `9165f5d`, affiné `3e0d5e3`). Sur **500 questions LoCoMo appariées**, avec le scoring Lot B
en place :

| Catégorie | Nombre / 500 | Part |
|---|---|---|
| Preuve jamais dans la fusion (`pool_miss_fused`) | 31 | 6,2 % |
| Perdue au scoring/clustering (`fused_not_scored`) | **0** | 0 % |
| Perdue à l'élagage IQR (`pruned_ejected`) | **0** | 0 % |
| Perdue à l'**allocator** (`allocator_ejected`) | **231** | **46,2 %** |
| Preuve sélectionnée (`selected_hit`) | 238 | 47,6 % |

Deux correctifs ciblés de l'allocator ont été implémentés, revus et mesurés appariément sur 500
questions : (S) réserve 15 % triée par Relevance au lieu du Score final, (C) estimateur de coût
runes/4.0 au lieu de /3.5. Résultats : S recall@5 −0,0045 / MRR −0,0024 / nDCG −0,0075 ;
C recall@5 −0,0125 / MRR −0,0151 / nDCG −0,0137 (IC95 incluant zéro à n=500, mais aucun signe
d'amélioration de la précision ; léger gain @20 = plus de souvenirs, moins bien classés).
**Les deux variantes sont rejetées** : la variante C avait en outre un contrat documentaire bloquant
(description de l'outil MCP et 6 docs encore à /3.5) et un risque de sous-estimation du budget réel.

Parmi les 238 sélectionnées, 125 sont dans le top-5 final, 113 au-delà. Le rang de la première
preuve dans la fusion est >20 pour 248 requêtes — mais l'allocator en récupère une partie.

**Conclusion** : la recherche (dense + lexical + RRF), le clustering et l'élagage ne sont pas les
goulots. **Le greedy `Score / coût` de l'allocator éjecte près de la moitié des preuves disponibles.**
Le reranking sémantique n'est donc pas le premier geste utile : il faut d'abord corriger la
sélection. Deux variantes ciblées sont mesurées appariément : (S) réserve de 15 % triée par
`Relevance` au lieu du `Score` final, (C) estimateur de coût `runes/4.0` au lieu de `/3.5`.
