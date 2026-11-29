# Conception : mini corpus diagnostic LongMemEval

**Statut :** conception approuvée et profil mini implémenté. Le premier
lancement natif Windows a sélectionné l'échantillon, puis a échoué avant le
calcul des embeddings (limitation Windows de Badger); aucun rapport de
performance ou de qualité n'a été produit.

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

## Premier lancement

Le lancement natif Windows a sélectionné 10 questions sur 470, avec 19
sessions de preuve et 80 distracteurs, soit 99 mémoires sur 22 407. Il s'est
arrêté avant la première mesure d'encodage: Cybertron ouvre le dépôt Badger en
lecture seule et Badger v3 renvoie `Read-only mode is not supported on
Windows`. Aucun temps d'indexation, score ou rapport n'est disponible. Un
lancement Linux reste nécessaire pour mesurer le temps réel du profil.

## Hors périmètre et garde-fous

- Aucun changement au corpus source, au profil complet, au modèle produit ou
  aux défauts de Mira.
- Ne retirer aucune session portant un jugement positif pour une question
  sélectionnée; ne tronquer aucune session retenue.
- Ne pas présenter la qualité du mini corpus comme représentative du score
  LongMemEval complet : il contient moins de distracteurs et peut avantager le
  rappel.
- Ne pas lancer de campagne complète dans le cadre de cette modification.
