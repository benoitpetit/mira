# Spécification — suites de stabilisation MIRA

Date : 2026-10-29

État : prêt pour revue

Périmètre de référence : `main` local au commit `b6515a7`, au-dessus de `origin/main` `907af179` (v0.8.6). Revalider les deux références avant l’exécution.

## Objectif

Fermer les risques qui restent après le premier plan de stabilisation : vérifier les intégrations dans des environnements natifs, empêcher le rappel avec des vecteurs incompatibles, prouver le partage d’un runtime entre clients, puis mesurer la qualité réelle du rappel avant toute modification de modèle ou de classement.

Ce travail ne retire aucun outil, transport, intégration, facteur de classement ni mode de recherche. Il ne change pas le modèle par défaut sans résultats comparatifs reproductibles.

## État restant vérifié

- Le binaire local `bin/mira.exe` a été compilé avec `CGO_ENABLED=0`. Le rappel MIRA et le stockage mémoire ne peuvent donc pas consulter `.mira` dans cette session; les tests SQLite complets ne sont pas exécutables dans cet environnement.
- Le dernier journal de suite complète contient des échecs SQLite dus à cette compilation sans CGO, et des tests d’installation Windows qui attendent `C:\bin\sh`. Le journal ne constitue donc pas un verdict sur les correctifs.
- La CI actuelle exécute la suite Go sur Ubuntu; les builds Windows existent, mais la suite complète Windows et une suite PostgreSQL dédiée restent à établir.
- `internal/app` possède déjà une migration d’embeddings validée avant promotion transactionnelle. En revanche, l’usage normal peut démarrer avec des embeddings dont le hash ou la dimension ne correspond pas à la configuration active. Aucun contrat de refus explicite du rappel/écriture dans cet état n’est validé.
- Le daemon partagé et le routage des hooks existent. Les tests actuels couvrent leurs composants, mais pas un scénario de bout en bout avec plusieurs clients qui écrivent et relisent dans le même runtime et le même index.
- Le protocole benchmark courant mesure surtout un corpus synthétique. Aucun résultat MIRA sur LoCoMo ou LongMemEval, ni ablation mesurée des neuf facteurs et de l’expansion de requête, n’est disponible.
- À la vérification `gh repo view benoitpetit/mira` du 2026-10-29, la fiche distante affirme encore « approximation guarantees », « deterministic » et « O(n log n) », et contient le topic `opensource`, incompatible avec la licence PolyForm Noncommercial.

## Découpage

1. **Fiabilité runtime et validation intégrée** — [spécification](2026-10-29-mira-runtime-verification.md) · [plan](../superpowers/plans/2026-10-29-mira-runtime-verification.md)
2. **Qualité mesurée du rappel** — [spécification](2026-10-29-mira-quality-evaluation.md) · [plan](../superpowers/plans/2026-10-29-mira-quality-evaluation.md)
3. **Fiche GitHub** — après validation du contenu, appliquer la description et les sujets proposés ci-dessous avec `gh`. Cette modification publique est hors du changement local des deux plans; elle attend une autorisation explicite.

## Contraintes communes

- Garder les 22 outils MCP par défaut, le profil minimal opt-in, HNSW, le fallback, les intégrations et les modes existants.
- Ne supprimer ni les modèles configurables ni la capacité de recherche existante. Ne pas sélectionner un nouveau modèle par défaut sur la base d’une seule langue, d’un seul jeu ou d’un microbenchmark.
- Tout changement de vecteurs reste transactionnel; une migration échouée ne doit pas rendre rappelables des vecteurs mélangés ou incompatibles.
- Les corpus réels sont fournis localement, ne sont ni inclus dans le dépôt ni envoyés à un service externe. Les réponses de référence restent hors de l’index.
- L’ablation est un outil de mesure seulement; elle ne désactive aucun facteur dans les valeurs par défaut du produit.
- Le travail et sa revue se font nativement dans le workspace, sans agents, conformément à la consigne de l’utilisateur.

## Fiche GitHub proposée

Description :

> Local-first long-term memory for AI agents with MCP, REST, CLI, hybrid recall, causal links, and budget-aware context.

Sujets : `llm`, `mcp`, `memory`, `context`, `ai-agents`. Retirer `opensource` tant que la licence reste PolyForm Noncommercial. Reconsulter l’état distant juste avant l’application; ne pas recopier d’affirmations de performance non mesurées.

## Fin de programme

Le travail restant est clos lorsque les deux plans liés passent leurs critères d’acceptation, qu’un rapport réel documente qualité et coûts sans fuite de corpus, et que la fiche GitHub n’est mise à jour qu’après revue et autorisation de son contenu.
