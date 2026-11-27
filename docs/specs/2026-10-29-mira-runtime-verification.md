# Spécification — fiabilité runtime et validation intégrée

Référence : [suites de stabilisation MIRA](2026-10-29-mira-stabilization-followups.md).

État : implémentation locale en cours; la validation CI CGO/PostgreSQL reste à exécuter.

## Problème

Les correctifs de stockage partagé et de migration des embeddings sont présents dans `main` local, mais le poste de travail ne peut pas exécuter SQLite (CGO désactivé) et les tests complets ne couvrent pas encore le chemin réel Windows/PostgreSQL/multi-client. Une base dont les vecteurs ne correspondent plus au modèle actif doit aussi produire un état explicite et sûr.

## Comportement exigé

1. Les suites de CI s’exécutent avec CGO et les dépendances natives nécessaires. Les tests Windows respectent la sémantique de chemins de Windows et ne dépendent pas d’un chemin global tel que `C:\bin\sh`.
2. La CI exécute la suite SQLite sur Linux et Windows, ainsi que les tests de dépôt et de migration PostgreSQL contre une base jetable dont le nom finit par `_test`. Les intégrations ne peuvent pas être comptées comme réussies si elles sont ignorées faute de configuration.
3. Le démarrage de MIRA reste possible avec une base à migrer afin que `mira reembed` puisse réparer l’état. Tant que des embeddings persistés ne correspondent pas tous au hash et à la dimension configurés, les opérations qui encodent, classent ou rappellent des vecteurs échouent de façon fermée avec un diagnostic indiquant `mira reembed`.
4. Santé, export, diagnostics et migration restent disponibles dans cet état. Une migration interrompue ou échouée conserve les vecteurs faisant autorité; une migration réussie rend les opérations normales disponibles et remet l’index en cohérence.
5. Un test de bout en bout démarre un seul daemon et relie deux clients MCP stdio ainsi qu’un hook. Une mémoire écrite par un client est visible par les autres sans redémarrer le daemon; les écritures simultanées restent cohérentes. Couvrir SQLite et PostgreSQL.
6. Le daemon garde un propriétaire du modèle et de l’index par répertoire de données. Un client qui ne peut pas joindre ce daemon reste fail-open pour l’agent hôte, selon le contrat existant.

## Critères d’acceptation

- `go test -tags fts5 -race ./...` réussit sur Linux avec CGO; `go test -tags fts5 ./...` réussit sur Windows avec le compilateur CGO configuré.
- Les tests Node du dépôt réussissent dans la CI et les cas PostgreSQL s’exécutent réellement.
- Une incompatibilité de modèle ou de dimension ne renvoie jamais de résultat sémantique trompeur et ne mélange pas les modèles lors d’une écriture.
- Une migration complète restaure le service; une migration interrompue ne modifie pas les vecteurs avant le commit de promotion.
- Deux clients MCP et le hook observent les écritures validées dans le même runtime SQLite/PostgreSQL; aucun second propriétaire d’index n’est lancé.
- Les défauts et dérogations sont rapportés par système d’exploitation et backend; une compilation seule n’est pas une preuve d’intégration.

## Hors périmètre

Ne pas changer le modèle par défaut, remplacer HNSW, réduire les outils MCP, supprimer le fallback, ni rendre le daemon obligatoire pour les transports autonomes existants.
