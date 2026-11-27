# Spécification — mesure réelle de la qualité du rappel

Référence : [suites de stabilisation MIRA](2026-10-29-mira-stabilization-followups.md).

État au 2026-11-27 : loaders, matrice d’ablation, bootstrap apparié, mesures de performance et comparaison locale sont implémentés et couverts par la suite Go. Un rapport LoCoMo MiniLM complet est validé (anglais uniquement); la campagne MiniLM LongMemEval n’a pas dépassé le diagnostic mémoire et aucun rapport E5 LoCoMo n’était encore disponible au dernier contrôle. Les résultats ne satisfont donc pas les critères de comparaison des modèles et MiniLM reste le défaut.

## Problème

Les benchmarks synthétiques actuels mesurent la mécanique de sélection, mais ne disent pas si les mémoires pertinentes sont retrouvées dans de vraies conversations, ni si `multilingual-e5-small` améliore le français sans dégrader l’anglais, le code, la latence ou la mémoire.

## Comportement exigé

1. Ajouter une commande d’évaluation locale qui adapte LoCoMo et LongMemEval au format existant de `internal/benchmark`. Les versions, checksums, règles d’association des preuves et licences des sources sont enregistrés.
2. Ajouter un petit jeu diagnostique étiqueté français, anglais mixte et code, créé pour MIRA. Il est clairement séparé des résultats LoCoMo/LongMemEval et n’est pas présenté comme un corpus public réel.
3. Indexer uniquement les conversations/mémoires de contexte. Ne jamais indexer les questions de test, réponses de référence ou jugements. Les rapports n’incluent pas le texte brut du corpus.
4. Mesurer `Recall@5/10/20`, `MRR`, `nDCG@10`, par langue et jeu; mesurer aussi le temps d’encodage, le démarrage, la latence de rappel p50/p95 et la mémoire du processus sur une configuration décrite.
5. Comparer le profil complet aux ablations individuelles de `ρ`, `δ`, `η`, `q`, `β`, `σ`, `τ`, `χ`, `υ`; comparer l’expansion de requête séparément. Une ablation ne modifie que l’exécuteur de benchmark.
6. Comparer le modèle actuellement par défaut au modèle candidat avec données, paramètres, backend, matériel et questions appariés. Publier l’incertitude par bootstrap apparié à 95 % avec une graine et un nombre de rééchantillonnages enregistrés.
7. Garder MiniLM par défaut tant que la borne basse de l’intervalle apparié à 95 % du gain n’est pas supérieure à zéro en français/mixte, et au moins égale à zéro en anglais/code, avec les budgets de latence/mémoire convenus avant le lancement respectés. En l’absence de preuve suffisante, publier les mesures comme exploratoires et conserver tous les défauts actuels.
8. Lire les datasets depuis un chemin local explicite. Ne pas les inclure au dépôt, les téléverser, ou les transmettre à un modèle/judge externe. Respecter en particulier la licence non commerciale LoCoMo.

## Critères d’acceptation

- Des fixtures originales et petites vérifient les deux adaptateurs sans redistribuer les datasets sources.
- Un run local produit des rapports reproductibles validés par schéma, avec identités de modèle/dataset, protocole, environnement, résultats agrégés, variante d’ablation et données de répétition nécessaires à la comparaison.
- La suite complète compare profil complet, neuf facteurs individuels et expansion activée/désactivée; le profil complet correspond exactement au comportement normal du produit.
- Les résultats sont séparés par langue et distinguent qualité de rappel et latence. Aucun score d’exactitude de réponse générée n’est revendiqué.
- Aucune valeur par défaut du produit ne change dans ce chantier. Une éventuelle promotion du modèle nécessite le respect des critères 7 et une décision de changement distincte.
