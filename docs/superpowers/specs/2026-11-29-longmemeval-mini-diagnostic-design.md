# Conception : mini corpus diagnostic LongMemEval

**Statut :** conception approuvée, profil mini implémenté et premier run
diagnostique terminé sous Debian. Le rapport local est valide; ses métriques
restent limitées à dix questions et ne constituent pas une baseline complète.

## Intention

Permettre des itérations qualité LongMemEval de l’ordre de quelques minutes,
plutôt que d’indexer les 22 407 souvenirs du corpus complet. Le mini corpus doit
tester plusieurs questions tout en gardant, pour chacune, tous les souvenirs qui
justifient la réponse.

## État actuel

Le profil `smoke` échantillonne des questions déterministes et conserve le
haystack complet de chacune. Le smoke validé à une question a indexé 48
souvenirs en 5 min 02; l’ancien échantillon de cinq questions en a indexé 226
en 25 min 38. Le run complet a été interrompu après environ 21 h, à 10 873 sur
22 407 souvenirs, sans rapport.

## Approches considérées

1. **Échantillonner des questions avec leur haystack complet.** Les résultats
   sont fidèles pour les questions retenues, mais leur coût augmente vite avec
   les haystacks et le petit échantillon reste incertain.
2. **Réduire chaque haystack en gardant les preuves et des distracteurs.** Cette
   option garde les preuves de chaque question et diminue fortement l’index à
   construire. Son score est un diagnostic favorable, pas une mesure comparable
   au corpus complet. **Option retenue** pour démarrer, car le besoin premier
   est d’obtenir rapidement un signal sur plusieurs questions.
3. **Accélérer l’indexation du corpus complet.** Cela préserve le benchmark
   intégral, mais exige un chemin d’ingestion par lots et un diagnostic de débit;
   le gain n’est pas encore mesuré. À envisager si un score complet reste
   nécessaire.

## Comportement implémenté

- Ajouter un profil explicite `--profile mini`; les profils `smoke` et `full`
  gardent leur comportement actuel.
- Par défaut, sélectionner 10 questions admissibles, de manière déterministe
  et répartie selon la taille de leur haystack (petit, moyen, grand).
- Pour chaque question, garder toutes les sessions citées par les jugements,
  puis tirer jusqu’à 8 autres sessions de son propre haystack avec la graine
  fixe 42. Garder le contenu intégral de chaque session retenue.
- Utiliser 0 warm-up, 1 rappel par question, sans ablation. Autoriser
  `--sample-queries N` et `--distractors-per-query N` pour ajuster le profil.
- Produire un rapport sans texte des conversations. Son échantillonnage indique
  la méthode, la graine, les nombres de questions/souvenirs de la population et
  de l’échantillon, ainsi que le nombre de distracteurs demandé. Le nom de
  variante comporte `mini-diagnostic` afin de distinguer ce résultat d’une
  baseline complète. Le même échantillon doit être reproductible entre modèles.
- Viser environ 15 minutes ou moins sur l’environnement de référence; mesurer
  le premier run, puis ajuster le nombre de questions ou de distracteurs si
  nécessaire. Le score ne sera jamais présenté comme un résultat LongMemEval
  complet.

## Premier lancement et mesures

Le lancement natif Windows a sélectionné 10 questions sur 470, avec 19
sessions de preuve et 80 distracteurs, soit 99 mémoires sur 22 407. Il s'est
arrêté avant la mesure: Cybertron ouvre le dépôt Badger en lecture seule et
Badger v3 renvoie `Read-only mode is not supported on Windows`.
La résolution locale copie désormais le dépôt Badger MiniLM dans un répertoire
temporaire en mode inscriptible sous Windows, puis ferme le dépôt et supprime
la copie à l’arrêt. Un encode natif a renvoyé 384 dimensions sans modifier le
modèle épinglé. Le benchmark complet reste différé; le mini d’une requête n’a
pas atteint SQLite dans cet environnement, compilé avec `CGO_ENABLED=0`.

Le run borné sous Debian (4 CPU, limite mémoire 6 Gio, MiniLM verrouillé) a
indexé les 99 mémoires en **12 min 15 s** et exécuté les dix rappels sans
échec. Il a utilisé zéro warm-up et une répétition. Résultats diagnostiques:

- Recall@5 : 0,76; Recall@10 : 0,9167; MRR : 0,55; nDCG@10 : 0,6069.
- Démarrage application : 7,88 s; encodage passage : 9,44 s; encodage question
  : 30,75 ms. Chaque valeur ne comporte qu'une mesure.
- Mémoire résidente échantillonnée après le run : 3,95 Gio; ce n'est pas une
  mesure du pic mémoire.
- Le rapport local
  `benchmarks/results/longmemeval-full-mini-diagnostic-20261129T214456Z.json`
  a passé `mira-benchmark validate` (`Report is valid`). Il décrit 10/470
  questions, 19 preuves et 80 distracteurs, avec la graine 42.

Le rapport enregistre `source.dirty=true`, alors que le checkout Windows était
propre au commit `1d51ecb`. Vérification: Git dans Debian, avec
`core.autocrlf` non configuré, marque les fichiers du checkout monté comme
modifiés; le statut devient propre avec `core.autocrlf=true`. Ce marqueur est
un effet de normalisation des fins de ligne entre hôte et conteneur. Le rapport
est gardé comme diagnostic local, pas comme résultat officiel ou baseline
complète.

## Hors périmètre et garde-fous

- Aucun changement au corpus source, au profil complet, au modèle produit ou
  aux défauts de Mira.
- Ne retirer aucune session portant un jugement positif pour une question
  sélectionnée; ne tronquer aucune session retenue.
- Ne pas présenter la qualité du mini corpus comme représentative du score
  LongMemEval complet : il contient moins de distracteurs et peut avantager le
  rappel.
- Ne pas lancer de campagne complète dans le cadre de cette modification.
