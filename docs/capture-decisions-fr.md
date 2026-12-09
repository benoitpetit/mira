# Décisions de capture, rappel étagé et mémoire optionnelle

Ce document résume le comportement de MIRA dans les clients agents (hooks,
MCP et skills). L'objectif est répondre à « proactif mais pas abusif » : MIRA
agit seul quand le signal est fort, propose ou stocke transitoirement quand il
est ambigu, et se tait quand c'est du bruit ou du sensible.

## 1. Décision de capture explicite et mesurée

Chaque candidat reçoit une décision explicite, pas un verdict caché :

| Action | Sens | Expiration |
|---|---|---|
| `store_durable` | preuve durable forte : décision, préférence, contrainte, problème résolu, fait | aucune |
| `store_transient` + `proposed` | preuve ambiguë ou contextuelle en mode `classified` ; proposée à revue | `capture.proposed_ttl_hours` (24 h par défaut) |
| `store_transient` | capture large en mode `full`, ou transitoire non proposé | `capture.transient_ttl_hours` (168 h par défaut) |
| `skip` | bruit, demande/question directe sans preuve durable, trop court, commande slash/shell, ou contenu sensible sans preuve durable résiduelle | — |

La décision combine plusieurs signaux : décision, préférence, contrainte,
problème résolu, fait, workflow ; rôle utilisateur/assistant ; hypothèse /
conditionnel ; question / demande ; négation ; longueur ; spécificité (chemins,
URL, chiffres, identifiants). Les signaux sont conservés dans les métadonnées
de la mémoire (`capture_action`, `capture_type`, `importance`, `confidence`,
`proposed`, `signals`), ainsi que l'action retenue. On peut donc auditer et
réévaluer chaque décision.

Règles pratiques :

- preuve durable forte → capture auto, sans expiration ;
- preuve ambiguë en mode `classified` → capture transitoire proposée (24 h par
  défaut), pour revue ;
- mode `full` → capture large intentionnelle des contenus substantiels, avec
  expiration pour le transitoire (168 h par défaut) ;
- bruit, « ok », demande directe de type « résume ce fichier… » sans preuve
  durable, commande slash/shell, ou contenu sensible dont la rédaction laisse
  sans preuve durable → silence ;
- contenu redacté (secret retiré) → stockage uniquement si une preuve durable
  subsiste ; sinon silence. Un secret seul n'est jamais sauvegardé ;
- formulation incertaine (« je pense que nous avons décidé… ») → proposition,
  pas preuve durable ; négation explicite dans une contrainte ou une préférence
  renforce légèrement la confiance (+0,03).

Réglages dans `.mira/agent.yaml` (valeurs par défaut) :

```yaml
capture:
  mode: classified          # ou full
  min_chars: 20
  durable_threshold: 0.70
  propose_threshold: 0.45
  proposed_ttl_hours: 24
  transient_ttl_hours: 168
recall:
  enabled: true
  min_chars: 24
  min_score: 0.05           # garde absolu de pertinence (Confidence)
soul:
  enabled: true
  observe_assistant: false
  budget_tokens: 0          # 0 = auto
  observe_min_chars: 240
  observe_interval_minutes: 60
```

## 2. Rappel étagé avec garde de pertinence

Le rappel se déclenche aux moments utiles (démarrage de session et avant tâche)
et reste borné par un budget de tokens :

- le bloc « soul » est optionnel : il est sauté quand aucun snapshot de soul
  n'existe, sans gaspiller d'appel ;
- part auto du soul : 25 % du budget rappel (minimum 32, plafond 40 %) ;
  un `soul.budget_tokens` explicite est plafonné au même 40 % ;
- la mémoire utilise `recall.min_score` comme plancher absolu de `Confidence`,
  en plus de la garde dynamique/déjà existante (IQR, etc.) ; la valeur par
  défaut est `0.05` (calibration, pas un score de pertinence) ;
- `recall.min_chars` est transmis au backend comme garde de taille ; quand
  `min_score` et `min_chars` sont tous deux à zéro, le pont utilise le rappel
  non filtré ;
- les mémoires transitoires expirent selon leur TTL ; les items proposés/
  transitoires sont courts et restent inspectables, éditable ou supprimable
  avec les commandes mémoire existantes.

Cela évite d'injecter du bruit ou du contenu peu pertinent à chaque tour, tout
en gardant un rappel volumineux mais filtré quand c'est pertinent.

## 3. Soul optionnel et sélectif

Le soul n'est pas capturé par défaut pour les réponses assistant
(`observe_assistant: false`). Quand il est activé :

- la réponse doit faire au moins `soul.observe_min_chars` (240 par défaut) ;
- au moins `soul.observe_interval_minutes` (60 par défaut) doit s'écouler
  depuis la dernière observation ;
- les acknowledgments courts et les sorties d'outil ne sont pas observés ;
- les observations restent des preuves bornées ; aucun trait normatif n'est
  appliqué automatiquement (`auto_apply_traits: false` par défaut).

Le soul est donc un ajout sélectif, pas un double enregistrement de toute la
conversation. Son budget de rappel est aussi plafonné, comme indiqué ci-dessus.

## 4. Boucle d'évaluation et de correction

- L'ensemble comporte 16 cas, dont une décision incertaine (« je pense que nous
  avons décidé… ») ; `--json` sort le résultat complet et le code de sortie est
  non nul dès qu'un cas ne correspond pas.
- `mira agent eval` évalue la politique sur des jeux d'exemples fixes et affiche,
  pour chaque cas, l'action attendue et l'action réelle, avec confiance et TTL.
  Il affiche aussi les faux positifs/faux négatifs et les compteurs durable/
  proposé/ignoré. `--json` donne une sortie machine-readable. La commande
  renvoie un code non nul en cas d'écart, utile en CI.
- `mira agent eval --manifest .mira/agent.yaml` utilise la politique installée ;
  sans manifeste, elle utilise les valeurs par défaut. La commande est
  read-only : elle n'écrit pas de mémoire et n'a pas besoin du daemon.
- Les métadonnées de capture et les TTL rendent la décision vérifiable. Les
  items transitoires/proposés ont une durée courte ; ils peuvent être inspectés,
  corrigés (mise à jour) ou supprimés avec les commandes mémoire existantes.
  Après un changement de seuils ou de signaux, on relance l'évaluation pour
  mesurer l'effet avant de conserver le réglage.

L'évaluation ne remplace pas la validation métier : elle mesure la cohérence de
la politique avec des cas connus. Elle ne décide pas à la place de l'utilisateur
pour un contenu sensible ; la sécurité (redaction, silence) reste prioritaire.