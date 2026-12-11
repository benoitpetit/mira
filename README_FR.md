<div align="center">
  <img src="./assets/mira-logo-readme.svg" alt="Logo du core mémoire MIRA" width="360">

  # MIRA

  ### Mémoire persistante pour agents de code IA.

  Donnez à Claude Code, Codex, Cursor, Hermes, OpenCode, Pi Agent et autres agents MCP
  une mémoire partagée par projet, avec stockage local par défaut.

  ✓ Local par défaut · ✓ Pas de clé API pour les composants locaux · ✓ MCP natif · ✓ Économe en tokens · ✓ Persistant entre modèles

  [![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat-square&logo=go)](https://golang.org/)
  [![License](https://img.shields.io/badge/License-PolyForm%20Noncommercial-blue?style=flat-square)](LICENSE)
  [![Version](https://img.shields.io/badge/Version-0.9.5-blue?style=flat-square)]()

  [Documentation](docs/INDEX.md) • [Benchmarks](https://mira.devbyben.fr/benchmarks) • [Référence API](docs/API_REFERENCES.md) • [Changelog](CHANGELOG.md) • [Skill](SKILL.md) • [English](README.md)

</div>

> **Licence :** le code source de MIRA est disponible sous licence [PolyForm
> Noncommercial 1.0.0](LICENSE). L'usage commercial, l'hébergement commercial,
> l'intégration payante et la redistribution commerciale nécessitent une
> licence écrite distincte de Benoît Petit. Le nom, le logo et l'identité
> visuelle sont séparés ; voir [NOTICE.md](NOTICE.md) et
> [docs/LICENSING.md](docs/LICENSING.md). MIRA n'est pas un logiciel open
> source au sens de l'OSI.

> **État du code et des releases :** le badge de version et l’installateur
> désignent la dernière release publiée du core, v0.9.5. Le code checkouté peut
> contenir des changements ultérieurs non publiés ; sauf mention contraire, la
> documentation du code décrit ce checkout. Ces changements ne constituent pas
> une release.

> **Financement :** les donations sont actuellement la seule source de revenus
> de la maintenance de MIRA. Le projet évolue au rythme des donations et des
> priorités du mainteneur. Une donation ne donne aucun droit commercial, support
> garanti ou SLA.

---

## Table des matières

- [Qu'est-ce que MIRA ?](#quest-ce-que-mira-)
- [Fonctionnement](#fonctionnement)
- [Architecture à 3 niveaux (T0/T1/T2)](#architecture-à-3-niveaux-t0t1t2)
- [L'algorithme CBA](#lalgorithme-cba)
- [Pipeline de recall amélioré](#pipeline-de-recall-amélioré)
- [Graphe causal](#graphe-causal)
- [Installation](#installation)
- [Démarrage rapide](#démarrage-rapide)
- [Configuration](#configuration)
- [Traitement des données](#traitement-des-données)
- [API MCP](#api-mcp)
- [API REST](#api-rest)
- [Performance](#performance)
- [Architecture technique](#architecture-technique)
- [Développement](#développement)
- [Licence](#licence)
- [Versions et historique](#versions-et-historique)

---

## Qu'est-ce que MIRA ?

**MIRA** donne à vos agents de code IA une mémoire persistante qui survit aux sessions, modèles et outils. Le stockage et les embeddings sont locaux par défaut ; les transports réseau et l’extraction Ollama sont configurés séparément.

Claude Code apprend l'architecture de votre projet le lundi. Codex connaît automatiquement vos décisions le mardi. Cursor se souvient de votre session de debug le mercredi. **Même mémoire.**

- ✓ Local par défaut — le stockage et les embeddings par défaut s’exécutent sur votre machine
- ✓ Pas de clé API requise pour la configuration locale par défaut
- ✓ MCP natif — fonctionne avec Claude Code, Codex, Cursor, Windsurf, Hermes, OpenCode, Pi Agent et plus
- ✓ Budget maîtrisé — le CBA sélectionne et rend les mémoires sous un budget borné de corps
- ✓ Persistant entre modèles — changez de LLM sans perdre le contexte

> **La persistance d'identité est intégrée.** MIRA expose les outils `soul_*` pour conserver la continuité, rappeler le contexte d'identité, détecter les dérives et gérer les changements de modèle. Ils sont activés automatiquement.

### Voyez la différence

**Sans MIRA :**

```
Utilisateur : "Continue la migration de base de données qu'on a discutée la semaine dernière."
Claude : "Je n'ai pas accès à cette conversation précédente..."
```

**Avec MIRA :**

```
Utilisateur : "Continue la migration de base de données qu'on a discutée la semaine dernière."
MIRA :
  Projet : Acme API
  Décision : Migrer MySQL → PostgreSQL
  Raison : JSONB + infrastructure PostgreSQL existante
  Statut : 72% terminé
  Dernière action : PR #381
  Prochaine étape : Migrer la table user_events
```

### Comment MIRA fonctionne

Au lieu d'une simple récupération par similarité, MIRA applique une heuristique gloutonne d'allocation pour classer les mémoires utiles sous un budget borné de corps rendus.

Chaque mémoire est stockée sous trois formes — texte complet (T0), faits structurés (T1) et embedding 384 dimensions (T2) — permettant un rendu adaptatif selon le budget disponible.

**Les approches traditionnelles sont insuffisantes :**

- Le RAG simple récupère par similarité et ignore la densité d'information
- La fenêtre glissante perd les informations critiques du début
- Le résumé statique ne s'adapte pas à la requête courante
- La Vector DB basique a une complexité O(n) sans gestion de budget

**MIRA apporte :**

- **Allocation de Budget Contextuel (CBA)** — combine huit signaux de scoring et un modificateur de diversité borné
- **Triple représentation (T0/T1/T2)** — rendu adaptatif du texte complet jusqu'à un résumé compact avec référence T0
- **Recherche hybride** — recherche vectorielle approximative HNSW + recherche lexicale native au backend, fusionnées avec Reciprocal Rank Fusion
- **Graphe causal** — détection automatique des relations cause-effet entre les mémoires
- **Clean architecture** — hexagonale, testée, extensible

---

## Fonctionnement

### Stockage

```
Texte input  →  Extraction T1/T2  →  SQLite (T0 + T1) + Index HNSW (T2)
```

À la sauvegarde d'une mémoire, l'extracteur natif produit :

- **T1** — un fingerprint JSON structuré (~15 % du coût estimé de T0)
- **T2** — un embedding 384 dimensions pour la recherche sémantique

Les deux sont dérivés atomiquement et stockés aux côtés du verbatim original (T0).

### Recall

```
Requête → Facettes d’intention → Expansion préservant l’intention → Recherche dense et lexicale → RRF → Clustering → Filtre de confiance → CBA adapté au besoin → Rendu adaptatif
```

Le sélecteur CBA choisit gloutonnement le candidat ayant le meilleur score courant par coût estimé, puis utilise sa représentation la plus riche qui tient dans le budget restant. Le coût repose sur une estimation locale, pas sur le tokenizer d'un modèle précis, et cette heuristique ne garantit pas une sélection optimale globale.

### Score composite CBA

**S(m | S) = ρ × δ × η × q × β × (1−σ(S)) × τ(S) × χ(S) × υ(S)**

| Symbole | Dimension | Formule |
|---------|-----------|---------|
| ρ | Pertinence sémantique | cos(embedding_m, requête) |
| δ | Densité informationnelle | sigmoïde(faits / √unités rendues) |
| η | Poids temporel | exp(−λ × âge) |
| q | Enveloppe de qualité | confiance d'extraction × fraîcheur de validation × cycle de vie actif |
| β | Calibration de croyance | calibration locale bornée dans [0,75 ; 1,2] |
| σ | Chevauchement max | similarité max avec mémoires déjà sélectionnées |
| τ | Boost session | Facteur configuré pour la session active ou précédente |
| χ | Facteur causal | conserve et pondère les voisins causaux fiables |
| υ | Modificateur de diversité | boost optionnel pour les nouveaux sujets couverts |

Les huit signaux centraux sont ρ, δ, η, q, β, σ, τ et χ. `υ` est un
modificateur optionnel. La pertinence contribue une fois au score. Le filtre
d'éligibilité adaptatif porte sur la confiance d'extraction, sans second seuil
cosinus. Les scores marginaux sont recalculés selon les mémoires déjà
sélectionnées et les lignes dont le cycle de vie n'est pas actif sont exclues.
Cette heuristique ne garantit pas un optimum global d'information par unité de
budget.

### Capture proactive et contrôlée

MIRA décide désormais explicitement de ce qu'il conserve, au lieu d'appliquer un
classifieur caché. Une preuve durable forte (décision, préférence, contrainte,
problème résolu, fait stable) est sauvegardée sans expiration. Une preuve
ambiguë en mode `classified` devient une mémoire transitoire courte et
proposée (24 h par défaut), pour revue. Le mode `full` conserve intentionnellement
les contenus substantiels, avec une expiration pour le transitoire (168 h par
défaut). Le bruit, les demandes/questions directes sans preuve durable, les
commandes slash/shell et les contenus sensibles sans preuve durable résiduelle
sont ignorés : MIRA se tait. Un secret retiré par redaction n'est sauvegardé
que si une preuve durable subsiste.

Le rappel est étagé et borné : démarrage de session et avant tâche, bloc soul
optionnel (sauté s'il n'existe pas de snapshot, part auto de 25 % du budget,
plafonnée à 40 %), et plancher absolu de pertinence `recall.min_score` (0,05
par défaut) en plus de la garde dynamique existante. L'observation du soul est
sélective : réponse d'au moins 240 caractères, au moins 60 minutes depuis la
dernière observation, acknowledgments et sorties d'outil exclues, traits
normatifs jamais appliqués automatiquement.

La boucle d'évaluation est mesurable : `mira agent eval` teste la politique sur
des cas fixes, affiche l'action attendue et réelle, les faux positifs/négatifs et
les compteurs durable/proposé/ignoré, avec `--json` pour la CI ; elle sort en
erreur sur un écart. Les métadonnées de capture et les TTL rendent chaque
décision auditable, et les items transitoires/proposés restent inspectables,
corrigibles ou supprimables avec les commandes mémoire existantes. Voir
[docs/capture-decisions-fr.md](docs/capture-decisions-fr.md) pour le détail et
[docs/agent-integration.md](docs/agent-integration.md) pour l'intgration clients.

---

## Architecture à 3 niveaux (T0/T1/T2)

Le cerveau humain n'enregistre pas tout avec la même fidélité. MIRA imite cette hiérarchie.

### T0 — Verbatim (Mémoire épisodique)

Le texte original complet, stocké en UTF-8 (max 64 Ko). Utilisé quand le budget permet un contexte riche.

- **Stockage :** texte UTF-8 complet
- **Coût :** ~200 tokens

### T1 — Fingerprint (Mémoire sémantique)

Un JSON canonique structuré avec les faits, entités, décisions et relations extraits.

```json
{
  "type": "decision",
  "decision": "Migration vers PostgreSQL",
  "rejected": ["MySQL", "MongoDB"],
  "reason": ["robustesse ACID", "expertise équipe"],
  "assignee": "Jean",
  "deadline": "Sprint 5",
  "validated_by": "Sophie (PO)"
}
```

- **Stockage :** JSON canonique
- **Coût :** ~30 tokens (15% de T0)

### T2 — Embedding (Index de recherche)

Un vecteur float32 de 384 dimensions utilisé exclusivement pour la recherche HNSW. Jamais rendu dans le contexte.

- **Stockage :** float32[384]
- **Coût :** 0 token (recherche uniquement)

### Types de mémoire et décroissance

| Type | λ (jour⁻¹) | Demi-vie | Archivage possible | Usage |
|------|-----------|----------|--------------------|-------|
| `decision` | 0.001 | ~693 jours | Non | Décisions architecturales |
| `fact` | 0.005 | ~139 jours | Non | Connaissances, faits |
| `preference` | 0.01 | ~69 jours | Non | Préférences utilisateur |
| `session_note` | 0.1 | ~7 jours | Archivage explicite après 30 jours par défaut | Notes de session |
| `debug_log` | 0.5 | ~1.4 jours | Archivage explicite après 7 jours par défaut | Logs de debug |

---

## L'algorithme CBA

### Algorithme glouton

```
ENTRÉE :  Requête q, Budget B (tokens estimés), Wing w, Room r
SORTIE :  Liste de mémoires avec mode de rendu

1. EMBEDDING
   e_q ← Embed(q)  — avec cache LRU (1000 entrées)

2. RECHERCHE VECTORIELLE
   C ← HNSW_Search(e_q, N=100, w, r)           // candidats approximatifs des plus proches voisins
   Si HNSW non prêt : C ← SQLite_Search(...)    // Fallback

3. FILTRE DE CONFIANCE
   C' ← candidats dont la confiance d'extraction atteint le seuil adaptatif
   Inclure les candidats moins fiables si l'option est explicitement activée

4. SCORING INITIAL
   Pour chaque c ∈ C' :
      c.score ← ρ(c) × δ_sigmoïde(c) × η_récence(c) × q(c) × β(c)

5. SÉLECTION GLOUTONNE avec scores marginaux à jour
   S ← ∅, utilisé ← 0, restant ← C'

   Tant que restant ≠ ∅ et utilisé < B :
      Recalculer le score de chaque candidat selon S :
        chevauchement ← cosinus max avec S
        causalité ← facteur des relations confirmées avec S
        session ← facteur de session active/précédente
        diversité ← facteur des sujets encore peu couverts
      Pour chaque c, choisir la représentation disponible la plus riche qui tient dans B − utilisé
      coût(c) ← coût budgétaire estimé du corps rendu
      c ← meilleur score courant / coût(c) (UUID pour départager)
      Si aucune représentation ne tient : retirer c de restant ; continuer
      Ajouter c et son corps à S ; utilisé ← utilisé + coût(c)
      Retirer c de restant

6. RETOURNER S dans l'ordre de sélection gloutonne
```

Chaque corps rendu coûte `ceil(max(1,3 × mots séparés par des espaces, caractères Unicode / 3,5))`.
Les requêtes de moins de cinq mots séparés par des espaces utilisent 80 % du
budget choisi. L'enveloppe de transport est exclue. C'est une estimation de
planification, pas un comptage exact du tokenizer de l'agent. L'heuristique
gloutonne ne garantit pas un optimum global et peut retourner zéro mémoire si
aucun candidat n'atteint le seuil de qualité configuré.

### Modes de rendu adaptatif

| Représentations disponibles | Règle de sélection | Contenu |
|-----------------------------|-------------------|---------|
| Verbatim, résumé compressé, fingerprint, header | Utiliser la représentation disponible la plus riche qui tient ; les candidats sont comparés par score/coût estimé | Texte complet ou contexte structuré plus court |
| Header | Inclut un court résumé si disponible, puis la référence T0 | Contexte bref avec accès à la source |

---

## Pipeline de recall amélioré

```
Requête → Expansion → Dense (HNSW) + Lexical (plein texte du backend) → Fusion RRF → Clustering → Boost Tags → Seuil Adaptatif → Sélection Gloutonne CBA
```

### 1. Expansion de requête

MIRA classe de manière déterministe des facettes indépendantes : négation,
cause, comparaison, obligation, décision, identité et temporalité. Elle génère
des variantes nettoyées et centrées sur les mots-clés, puis moyenne leurs
embeddings. Une requête négative conserve sa formulation ; les autres variantes
ne sont gardées que si elles préservent les facettes détectées. Le rappel entre
langues dépend du modèle d'embedding configuré et n'est pas garanti.

### 2. Recherche hybride (Dense + Lexicale)

- **Dense :** recherche approximative des plus proches voisins avec HNSW
- **Lexicale :** recherche plein texte native du backend — SQLite FTS5 ou PostgreSQL full-text
- **Fusion :** Reciprocal Rank Fusion (`k=60`) fusionne les deux classements

### 3. Clustering à la recherche

Les candidats sont regroupés par cosine similarity ≥ 0.88. Chaque groupe conserve jusqu'à deux représentants pour limiter les doublons tout en préservant les alternatives utiles.

### 4. Récupération par tags

La table `memory_tags` indexe les entités, sujets et mots-clés extraits. Les candidats correspondant aux tags de la requête reçoivent un petit boost de pertinence additif.

### 5. Seuil adaptatif de confiance d'extraction

La méthode configurée filtre sur la confiance d'extraction, pas sur la pertinence sémantique :

| Méthode | Description | Défaut |
|---------|-------------|--------|
| `iqr` | Premier quartile des valeurs de confiance d'extraction | Oui |
| `elbow` | Plus forte chute de dérivée | |
| `mean_stddev` | moyenne − écart-type | |

Le seuil est borné entre 0.15 (plancher) et 0.75 (plafond). Avec moins de trois
valeurs, il vaut 0.3. Si tous les candidats sont filtrés, le rappel peut ne rien
retourner ; `include_low_confidence` est une option exploratoire explicite.

### 6. Rappel adapté au besoin et causalité

Les facettes détectées orientent un ajustement de score borné à partir des
champs structurés des mémoires (par exemple les raisons pour une question
causale, les alternatives rejetées pour une comparaison, ou les dates de
validité pour une question temporelle). Ce signal classe les résultats sans
les filtrer à lui seul. Pour les questions causales, de décision ou
d’obligation, le rappel peut explorer jusqu’à trois niveaux du graphe, avec une
limite de 24 candidats supplémentaires. Les éléments contradictoires ou
contestés peuvent être rendus avec un contexte de conflit explicite ; les
mémoires archivées ou remplacées restent exclues du rappel ordinaire.

### 7. Reranker heuristique (optionnel)

Un reranker léger 100% Go combine signaux sémantiques et lexicaux :

- Chevauchement lexical de type Jaccard
- Bonus de présence de phrase exacte
- Préférence d'équilibre de longueur

Mélange : `0.7 × sémantique + 0.3 × rerank`

### 8. Vector Store de fallback

Si HNSW n'est pas encore prêt (ex. reconstruction depuis zéro), un wrapper transparent redirige la recherche vectorielle vers un parcours exhaustif du dépôt SQL configuré (SQLite ou PostgreSQL). Sous Windows, ce parcours exhaustif est utilisé car HNSW n'y est pas disponible. Il préserve le rappel, avec un coût qui augmente avec le nombre de souvenirs.

### 9. Compression contextuelle

Compression contextuelle à base de règles pour les verbatims `session_note`. Le texte résumé est stocké aux côtés de l'original et surfaced par le moteur de recall quand le budget de tokens est trop serré pour le verbatim complet.

- **Pas besoin de LLM** — déterministe, compression instantanée
- **Auto-compression** au moment du stockage (async, non-fatale) ou à la demande via `mira_compress`
- **Configurable** — définir le seuil `min_tokens` pour ignorer les notes courtes

```yaml
compression:
  auto_compress: false   # Auto-compresser au moment du stockage
  min_tokens: 100        # Seuil minimum de tokens pour se qualifier
```

---

## Graphe causal

### Relations supportées

| Relation | Signification | Déclenchée par |
|----------|--------------|----------------|
| `BECAUSE` | B explique pourquoi A | "because", "since", "due to" |
| `TRIGGERED` | B a déclenché A | "following", "after", "in response to" |
| `CONTRADICTS` | A et B sont incompatibles | "contradicts", "however" |
| `UPDATES` | B remplace A | "updates", "replaces" |
| `RESOLVES` | B résout le problème A | "resolves", "solves", "fixes" |

### Détection automatique

```go
causalPatterns := map[RelationType]*regexp.Regexp{
    RelTriggered:   regexp.MustCompile(`(?i)(?:following|after|in response to)`),
    RelBecause:     regexp.MustCompile(`(?i)(?:because|since|due to|in reason of)`),
    RelContradicts: regexp.MustCompile(`(?i)(?:contradicts|in contradiction|however)`),
    RelUpdates:     regexp.MustCompile(`(?i)(?:updates|replaces)`),
    RelResolves:    regexp.MustCompile(`(?i)(?:resolves|solves|fixes)`),
}
```

### Demandez à MIRA "Pourquoi ?"

Le graphe causal n'est pas seulement une optimisation interne — c'est une feature utilisable directement. Demandez à MIRA pourquoi quelque chose a été décidé, et il retrace toute la chaîne de raisonnement.

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "Pourquoi utilisons-nous PostgreSQL ?",
    "wing": "backend-team"
  }
}
```

**Réponse :**

```
=== MIRA CONTEXT ===

PostgreSQL
   ↓
Décision #421
   ↓
Choisi car :
   ├─ Support JSONB
   ├─ Infrastructure existante
   └─ Migration de MySQL terminée

Décision prise : 2026-02-13

Relié à :
   PR #182
   ADR-004
```

Vous pouvez aussi tracer la chaîne causale complète :

```json
{
  "tool": "mira_causal_chain",
  "arguments": {
    "id": "T0:uuid-de-la-decision",
    "max_depth": 3,
    "include_consequences": true
  }
}
```

Cela révèle non seulement **ce qui** a été décidé, mais **pourquoi** — et vers quoi cela a **conduit**.

---

## Installation

### Prérequis

- Go 1.25+ (si compilation depuis les sources)
- Chaîne de compilation CGO et en-têtes de développement OpenSSL (`libssl-dev` sur Debian/Ubuntu)
- SQLite est embarqué via SQLCipher ; aucun paquet SQLite système n’est requis
- ~100 Mo d'espace disque pour le modèle d'embedding

### Depuis les sources

```bash
git clone https://github.com/benoitpetit/mira.git
cd mira
go build -tags fts5 -o mira ./cmd/mira
./mira --version
```

### Via Go Install

```bash
go install github.com/benoitpetit/mira/cmd/mira@latest
```

### Installation rapide

```bash
# Linux/macOS
curl -fsSL https://mira.devbyben.fr/install | bash

# Windows PowerShell
irm https://mira.devbyben.fr/install.ps1 | iex
```

### Releases binaires

Téléchargez les binaires pré-compilés depuis la page [Releases](https://github.com/benoitpetit/mira/releases) :

Déjà utilisateur de MIRA ? À partir de la v0.9.2, lancez `mira update` ; avec une version antérieure, utilisez l’[installateur Linux/macOS](https://mira.devbyben.fr/install) ou [Windows](https://mira.devbyben.fr/install.ps1).

```bash
# Linux/macOS
tar -xzf mira-linux-amd64.tar.gz
sudo mv mira /usr/local/bin/
mira --version

# Windows
unzip mira-windows-amd64.exe.zip
.\mira.exe --version
```

---

## Démarrage rapide

### 1. Initialisation

```bash
# Choisissez uniquement les options approuvées ; sans option, rien n'est partagé.
./mira init
# Ajoutez --share-preferences, --share-soul ou les deux après accord explicite.

# Vérifie la base locale, les embeddings et la configuration effective
./mira --config .mira/config.yaml doctor

# Installation recommandée : branche MIRA automatiquement sur l'agent détecté.
# Cela configure MCP, les instructions gérées, le recall et la capture prudente.
./mira agent install --client auto --scope project --policy standard --wing auto
./mira agent doctor

# Ou choisissez explicitement un agent. `agent status` indique si le rappel
# et la capture sont gérés par hook, guidés par skill ou indisponibles.
./mira agent install --client opencode --scope project --policy standard --wing auto
./mira agent install --client pi --scope project --policy standard --wing auto
./mira agent install --client hermes --scope project --policy standard --wing auto

# La configuration bas niveau reste disponible pour compatibilité :
./mira setup --client codex
./mira setup --client claude-code --scope local
./mira setup --client codex --automatic-memory --memory-wing api
./mira setup --client claude-code --automatic-memory --memory-wing api
./mira setup --client windsurf --automatic-memory --memory-wing api
# Capturer aussi les réponses terminées quand le client le permet (opt-in explicite)
./mira setup --client codex --automatic-memory --include-assistant --memory-wing api
./mira setup --client claude-code --automatic-memory --include-assistant --memory-wing api
./mira setup --client windsurf --automatic-memory --include-assistant --memory-wing api
./mira setup --client cursor
./mira setup --client windsurf
./mira setup --client claude-desktop
```

Les souvenirs de travail restent toujours dans la base locale du projet. Le
partage des préférences générales et celui de l'identité MIRA Soul sont deux
choix indépendants, privés par défaut. Ils utilisent un stockage distinct au
niveau de l'utilisateur et ne migrent aucun souvenir existant. Voir
[l'intégration agent](docs/agent-integration.md#installation).

### 2. Démarrer le serveur MCP

```bash
# Mode stdio — pour Claude Desktop, Cursor, etc.
./mira --config .mira/config.yaml start

# Avec un fichier de config personnalisé
./mira --config ./config.yaml server

# Avec un chemin de stockage personnalisé (aussi : MIRA_DATA_PATH)
./mira --storage-path /data/mira server

# Transports MCP réseau : SSE ou HTTP JSON-RPC stateless
./mira server --transport sse --mcp-addr localhost:3001
./mira server --transport http --mcp-addr localhost:3001 # requêtes POST sur /mcp

# Activer l'API REST optionnelle
./mira server --with-api --api-addr :8080 --api-token mon-secret

# Métriques Prometheus (défaut : :9090)
./mira server --prometheus-addr 127.0.0.1:9091

# Désactiver les métriques Prometheus
./mira server --no-metrics

# Extraction via Ollama (nécessite une instance Ollama en cours)
./mira server --with-llm --llm-endpoint http://localhost:11434
```

### 3. Commandes utilitaires

```bash
# Migrations de base de données
./mira migrate

# Santé du système (lisible ou JSON)
./mira doctor
./mira doctor --json

# Statut système (pour scripting/monitoring)
./mira status
./mira status --json

# Requête one-shot depuis le CLI
./mira query --query "Pourquoi avons-nous choisi PostgreSQL ?" --wing backend-team
./mira query -q "décisions API" --json

# Stocker une mémoire depuis le CLI
./mira store --content "PostgreSQL choisi pour la DB primaire" --wing backend-team --type decision

# Conserver un fait historique sans le rappeler après la fin de sa validité
./mira store --content "MySQL était la DB primaire" --wing backend-team --type fact --valid-until 2026-04-14T23:59:59Z

# Supprimer une mémoire par UUID
./mira delete 5a159ddf-bc11-46a6-8a0d-f39f25853cb4

# Exporter les mémoires en JSON (réimportable avec mira import)
./mira export --wing backend-team --output memories.json

# Exporter un instantané Markdown lisible (également importable)
./mira export --wing backend-team --format markdown --output memories.md

# Exporter une enveloppe JSON compatible avec une liste Mem0 V3
./mira export --wing backend-team --format mem0 --output memories.mem0.json

# Importer des mémoires depuis JSON ou Markdown MIRA (valider d'abord avec --dry-run)
./mira import --file memories.json
./mira import --file memories.md
./mira import --file memories.json --dry-run

# Optimiser un fichier d'historique de chat pour tenir dans un budget de tokens (sans LLM)
./mira optimize --file history.json --budget 2000
./mira optimize --file history.json --stats-only

# Mettre à jour MIRA vers la dernière release GitHub (vérifie SHA256SUMS, redémarre le daemon)
./mira update
./mira update --check
./mira update --version 0.9.2

# Mesurer la couverture des éléments attendus après compression (tableau JSON de chaînes)
./mira optimize --file history.json --assertions expected-evidence.json --stats-only

# Extraire les mémoires d'une conversation JSON exportée (prévisualiser d'abord)
./mira ingest --file conversation.json --wing api --dry-run
./mira ingest --file conversation.json --wing api --include-assistant

# Recevoir les événements JSON Lines d'un hook/exporteur local
conversation-hook --jsonl | ./mira ingest --stream --wing api

# Consommer les événements structurés du CLI Cursor (réponse assistant sur opt-in)
cursor-agent --output-format stream-json "Résume la décision de base de données" | \
  ./mira ingest --stream --wing api --include-assistant

# Validation et inspection de la configuration
./mira config validate
./mira config show
./mira config show --json
```

### 4. Export & Import

JSON, Markdown et Mem0 transfèrent le contenu des mémoires et certaines métadonnées ; ils ne constituent pas une sauvegarde complète de la base. Pour une restauration intégrale (état SQL, vecteurs et modèles), utilisez les scripts de sauvegarde cohérente et de restauration ci-dessous.

#### Export

```bash
# Exporter toutes les mémoires
./mira export --output memories.json

# Exporter un wing spécifique uniquement
./mira export --wing backend-team --output backend-memories.json

# Limiter la taille de l'export
./mira export --wing backend-team --limit 500 --output recent-memories.json

# Exporter un instantané portable et lisible
./mira export --wing backend-team --format markdown --output backend-memories.md
```

#### Import

```bash
# Importer avec validation (dry-run d'abord)
./mira import --file memories.json --dry-run

# Importer pour de bon
./mira import --file memories.json

# Restaurer un instantané Markdown exporté par MIRA
./mira import --file backend-memories.md --format markdown

# Importer une réponse de liste Mem0 V3 ou un tableau d'enregistrements Mem0
./mira import --file memories.mem0.json --format mem0

# Importer avec remapping de wing
./mira import --file old-project.json --wing new-project
```

#### Sauvegarde & Restauration

```bash
# Sauvegarde locale cohérente (SQLite + vecteurs + modèles)
bash scripts/backup-mira.sh .mira .mira.backup.$(date +%Y%m%d-%H%M%S)

# Restauration (le remplacement nécessite --force)
bash scripts/restore-mira.sh .mira.backup.20260901 .mira --force

# Reconstruire l’index HNSW depuis les embeddings SQLite
mira reindex

# Migrer atomiquement tous les embeddings vers le modèle configuré (sauvegarder d’abord)
mira reembed --yes
```

Si un daemon local fonctionne, il doit avoir chargé le même modèle configuré,
hash et dimension que la CLI. Après toute modification du modèle, redémarrer le
daemon puis lancer `mira reembed --yes`.

Changer le modèle configuré ne modifie pas les vecteurs en base avant la réussite
du ré-encodage transactionnel. En cas d'échec avant la promotion, rétablir la
configuration précédente et redémarrer MIRA avant tout rappel; les anciens
vecteurs restent la référence.

MiniLM reste le modèle local par défaut. Pour choisir un autre modèle Cybertron
local, modifier `embeddings.current_model`. Pour utiliser un service local ou
externe compatible avec l’API d’embeddings OpenAI, définir
`embeddings.provider: openai-compatible`, configurer `embeddings.endpoint` et
`embeddings.current_model`, puis définir la variable d’environnement indiquée
par `embeddings.api_key_env` si le service exige une authentification. Régler
`embeddings.dimension` sur la taille des vecteurs renvoyés. Pour
`text-embedding-3-*`, MIRA demande cette dimension au service. Avec ce choix,
les souvenirs et les requêtes de recherche sont envoyés à l’endpoint configuré.
Changer de modèle ou de fournisseur nécessite `mira reembed --yes`. Un endpoint
externe n’est pas forcément plus rapide : la latence dépend de son matériel et
du réseau, et son utilisation peut être facturée.

Exemple avec un service compatible OpenAI :

```yaml
embeddings:
  provider: "openai-compatible"
  current_model: "text-embedding-3-small"
  endpoint: "https://api.openai.com/v1"
  api_key_env: "OPENAI_API_KEY"
  dimension: 384
```

> **Votre mémoire IA vous appartient.** Pas de lock-in, pas de dépendance cloud. Exportez, sauvegardez ou migrez à tout moment.

### 4. Utiliser les outils MCP

#### Stocker une mémoire

```json
{
  "tool": "mira_store",
  "arguments": {
    "content": "Nous avons décidé de migrer vers PostgreSQL pour la v2. Rejeté : MySQL (pas ACID), MongoDB (pas relationnel). Raison : ACID et expertise équipe. Validé par le CTO. Assigné à Jean.",
    "wing": "backend-team",
    "room": "database-migration"
  }
}
```

#### Récupérer du contexte

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "Pourquoi avons-nous choisi PostgreSQL ?",
    "budget": 2000,
    "wing": "backend-team"
  }
}
```

**Réponse :**

```
=== MIRA CONTEXT ===
Requête : Pourquoi avons-nous choisi PostgreSQL ? | Budget : 2000
Wing : backend-team

--- [1] FINGERPRINT (45 tokens estimés) ---
Décision : Migration vers PostgreSQL
Rejeté : MySQL, MongoDB
Raison : ACID, expertise équipe
Validé par : CTO
Assigné : Jean

--- [2] VERBATIM (120 tokens estimés) ---
Nous avons décidé de migrer vers PostgreSQL pour la v2...

=== Total : 165/2000 tokens estimés (8.3%) ===
```

#### Chaîne causale

```json
{
  "tool": "mira_causal_chain",
  "arguments": {
    "id": "uuid-de-la-decision",
    "max_depth": 3,
    "include_consequences": true
  }
}
```

---

## Configuration

### config.yaml

```yaml
# system.version est défini à l'exécution selon la version du core.

storage:
  path: ".mira"
  sqlite:
    journal_mode: WAL
    synchronous: NORMAL
    cache_size: -64000
    mmap_size: 268435456
    temp_store: MEMORY
    encryption_key: "" # Préférer MIRA_SQLITE_KEY ; ne jamais committer une vraie clé

embeddings:
  provider: "cybertron" # cybertron (local) ou openai-compatible (API HTTP locale/distante)
  current_model: "sentence-transformers/all-MiniLM-L6-v2"
  model_hash: "e9e2c8815f70dad4"
  dimension: 384
  batch_size: 32
  cache_size: 1000
  # Paramètres facultatifs du fournisseur OpenAI-compatible ; garder les clés dans l'environnement.
  # endpoint: "https://api.openai.com/v1"
  # api_key_env: "OPENAI_API_KEY"
  # timeout_seconds: 30

hnsw:
  M: 32
  Ml: 0.25
  seed: 42
  ef_construction: 0   # inactif — non supporté par la librairie sous-jacente
  ef_search: 100
  encryption_key: ""  # Facultatif ; sans clé, vectors.bin n'est pas chiffré

allocator:
  default_budget: 4000
  max_candidates: 100
  early_pruning_threshold: 0.6 # Champ de compatibilité obsolète ; le recall utilise la confiance d'extraction
  session_window_seconds: 7200
  session_boost_beta: 0.2
  session_boost_max: 1.2
  causal_penalty_alpha: 0.15
  density_sigmoid:
    k: 2.0
    mu: 0.3

decay_rates:
  decision: 0.001
  fact: 0.005
  preference: 0.01
  session_note: 0.1
  debug_log: 0.5

archive_thresholds:
  session_note: 30
  debug_log: 7

overlap_cache:
  ttl_days: 30
  max_entries: 1000000

extraction:
  min_entity_length: 2
  causal_lookback: 50
  causal_max_days: 30

recall:
  adaptive_threshold_method: "iqr"
  adaptive_threshold_floor: 0.15
  adaptive_threshold_ceiling: 0.75
  enable_fts5: true
  fts5_limit: 200
  rrf_k: 60
  query_expansion:
    enabled: true
    num_variants: 3
    temperature: 0.3
  search_time_clustering:
    enabled: true
    similarity_threshold: 0.88
  reranker:
    enabled: false
    top_k: 30

# Mémoire intégrée de l'agent (activée automatiquement)
agent_memory:
  enabled: true

mcp:
  name: "mira"
  # mcp.version est défini à l'exécution selon la version du core.
  transport: "stdio"   # "stdio", "sse", ou "http" stateless sur /mcp
  tool_profile: "full" # "full" annonce mira_* + soul_* ; "minimal" annonce seulement mira_*
  address: "localhost:3001"
  auth_token: ""         # requis pour HTTP si l'adresse n'est pas locale
  timeout_seconds: 30

# API REST HTTP optionnelle
api:
  enabled: false
  address: ":8080"
  auth_token: ""
  read_timeout_seconds: 30
  write_timeout_seconds: 30

# Métriques Prometheus
metrics:
  enabled: true
  prometheus_addr: "127.0.0.1:9090"
  report_interval_seconds: 60

# Notifications webhook
webhooks:
  enabled: false
  workers: 3
  queue_size: 1000
  timeout_seconds: 30
  endpoints: []
```

Définissez `MIRA_SQLITE_KEY` pour chiffrer la base SQLite avec SQLCipher. La
clé est appliquée avant l’activation de WAL : une nouvelle base est donc chiffrée
dès sa première page. Définissez `MIRA_HNSW_KEY` ou `hnsw.encryption_key` pour
chiffrer l'index HNSW séparé. Le chiffrement est facultatif : sans ces clés, la
base et l'index ne sont pas chiffrés. Gardez les clés hors du fichier de
configuration.

---

## Traitement des données

MIRA stocke les mémoires localement par défaut et utilise un modèle d’embedding local par défaut. Les transports MCP réseau et l’extraction Ollama facultative envoient des requêtes vers les points de terminaison configurés. Vérifiez ces points de terminaison et votre déploiement avant d’y stocker des données sensibles. MIRA n’applique pas actuellement les paramètres `privacy.local_only`, `memory.allowed`/`forbidden` ni les durées de rétention par type montrés dans d’anciens exemples.

### Traitement des données

Les embeddings et l’extraction native par défaut s’exécutent localement. Si
l’extraction Ollama ou un transport MCP réseau est activé, les requêtes utilisent
le point de terminaison configuré. Le cas d’usage partagé de stockage masque
les motifs de secrets reconnus pour les écritures hooks, MCP, REST et CLI. Ce
masquage repose sur des motifs et ne constitue pas un détecteur exhaustif ;
vérifiez les contenus sensibles avant leur stockage.

`mira_archive` archive explicitement les notes de session et journaux de debug
éligibles selon les seuils d’âge configurés. Ce n’est pas un traitement périodique
automatique : les enregistrements archivés restent stockés et visibles dans la
chronologie, mais sont exclus du recall actif. Utilisez `mira_clear_memory` pour
les supprimer définitivement.

`mira gc` affiche les lignes éligibles sans modification par défaut. L'option
`--apply` les archive ; elles restent stockées et peuvent être restaurées.

Les seuils ci-dessus indiquent l’éligibilité à l’archivage explicite via `mira_archive` ; ils ne déclenchent pas de tâche périodique automatique.

### Quand utiliser chaque type

Choisissez le bon type de mémoire en fonction de ce que vous stockez :

| Type | Utiliser quand | Exemple |
|------|----------------|---------|
| `decision` | Vous avez fait un choix qui affecte le projet | "Nous avons choisi PostgreSQL plutôt que MySQL pour le support ACID" |
| `fact` | Vous avez découvert une information objective | "La limite de débit API est de 1000 req/min" |
| `preference` | L'utilisateur a exprimé un choix subjectif | "L'utilisateur préfère l'indentation par 4 espaces" |
| `session_note` | Résumer le travail fait dans une session | "Refactorisé le middleware auth, mis à jour les tests" |
| `debug_log` | Vous avez corrigé un bug ou trouvé une cause racine | "Race condition dans le webhook manager, mutex ajouté" |

> **Astuce :** Si vous hésitez, omettez le `type` — MIRA le détecte automatiquement depuis le contenu.

---

## API MCP

### Outils disponibles

| Outil | Description |
|-------|-------------|
| `mira_store` | Stocker une mémoire avec extraction T0/T1/T2 |
| `mira_ingest` | Extraire des mémoires d'historique depuis des messages de conversation structurés |
| `mira_recall` | Récupérer un contexte sélectionné par heuristique sous un budget borné du corps rendu |
| `mira_load` | Charger le verbatim complet par UUID |
| `mira_causal_chain` | Remonter la chaîne causale depuis une mémoire |
| `mira_status` | Statistiques système et santé |
| `mira_health` | Health check rapide (JSON) |
| `mira_timeline` | Reconstruction chronologique des mémoires |
| `mira_archive` | Archiver explicitement les anciennes mémoires éligibles ; elles restent stockées |
| `mira_clear_memory` | Suppression permanente (globale ou par room) |
| `mira_compress` | Compression contextuelle à base de règles pour les session_notes |
| `mira_update` | Modifier une mémoire et régénérer ses données dérivées |
| `mira_search` | Recherche sémantique sans allocation CBA |
| `mira_consolidate` | Fusionner des session_notes redondantes |

### Outils d’identité intégrés

L’identité et la continuité de l’agent font partie du cœur MCP de MIRA. Ces
outils partagent la base MIRA, son pipeline de recall et son budget de tokens.
Ils sont disponibles automatiquement avec le préfixe `soul_*`.

Par défaut, `mcp.tool_profile: full` annonce les 14 outils `mira_*` et les
8 outils `soul_*`. `minimal` n'annonce que les 14 outils `mira_*` ; le service
d'identité intégré reste disponible dans le serveur.

| Outil | Description | Arguments principaux |
|-------|-------------|---------------------|
| `soul_capture` | Capturer et versionner l’identité depuis une conversation | `agent_id`, `conversation`, `model_id`, `session_id`, `behavioral_metrics` |
| `soul_recall` | Composer le contexte d’identité et les mémoires MIRA dans un budget borné | `agent_id`, `context`, `budget` |
| `soul_drift` | Mesurer les changements entre versions immuables | `agent_id`, `window` |
| `soul_swap` | Enregistrer un changement de modèle et préserver la continuité | `agent_id`, `from_model`, `to_model` |
| `soul_status` | Retourner le snapshot d’identité courant | `agent_id` |
| `soul_history` | Lister les versions immuables de l’identité | `agent_id`, `limit` |
| `soul_update` | Appliquer une directive d’identité en langage naturel | `agent_id`, `directive`, `reason` |
| `soul_patch` | Modifier des champs d’identité bornés explicitement | `agent_id`, champs d’identité, `reason` |

Exemple de changement de modèle :

```json
{
  "tool": "soul_swap",
  "arguments": {
    "agent_id": "coding-agent",
    "from_model": "model-a",
    "to_model": "model-b"
  }
}
```

### Wings de secours (Fallback Wings)

Quand un recall dans un wing principal ne retourne rien, `mira_recall` supporte des wings de secours séparés par des virgules :

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "stratégie de migration base de données",
    "budget": 2000,
    "wing": "backend-team",
    "fallback_wings": "platform-team,dba-team"
  }
}
```

### Mémoire projet et globale

Utilisez le nom du projet comme `wing` pour les mémoires propres au projet. Les
préférences et conventions partagées vont dans le wing réservé `general`. Quand
`kind` est omis, le recall recherche aussi dans ce wing les mémoires `user` et
`identity` et leur réserve 20 % du budget estimé effectif. La part inutilisée reste
disponible pour les autres résultats. Les autres mémoires `general` restent
soumises au comportement de fallback `include_global` :

```bash
# Stocker une préférence partagée
./mira store --content "L'utilisateur préfère le français" --global --type preference

# Chercher d'abord dans le projet, puis dans le wing général partagé
./mira query -q "langue préférée" --wing api --include-global
```

Les requêtes MCP et REST `mira_recall` acceptent aussi `include_global: true`.

### Catégories de mémoire

Le `type` est la classification technique inférée par MIRA (`fact`,
`decision`, `preference`, …). Le `kind` est le rôle métier de la mémoire :
`identity`, `user`, `project`, `task`, `knowledge` ou `history`. Il permet de
ne rappeler que le rôle utile à l'étape de l'agent :

```bash
./mira store --content "L'utilisateur préfère des réponses françaises concises" --global --type preference --kind user
./mira query -q "style de réponse" --wing api --include-global --kind user
```

Sans valeur explicite, MIRA déduit une catégorie cohérente du type détecté. Le
champ `kind` est aussi disponible dans `mira_store`, `mira_recall`, la recherche
et le recall REST, ainsi que les formats JSON, Markdown et Mem0 d'export/import.

### Recherche multilingue

`mira_recall` peut rapprocher des paraphrases grâce aux embeddings et à la recherche lexicale. Les résultats entre langues dépendent du modèle configuré et ne sont pas garantis ; l’assouplissement des seuils ne traduit pas la requête.

```json
{
  "tool": "mira_recall",
  "arguments": {
    "query": "règles de langue français anglais",
    "budget": 2000,
    "wing": "general"
  }
}
```

Voir [API_REFERENCES.md](docs/API_REFERENCES.md) pour la référence complète.

### Endpoints de health check

Quand les métriques sont activées, MIRA expose des endpoints de santé :

```bash
curl http://localhost:9090/health        # Vérification complète (DB, Vector Store, Embedder)
curl http://localhost:9090/health/live   # Liveness probe (Kubernetes)
curl http://localhost:9090/health/ready  # Readiness probe (Kubernetes)
curl http://localhost:9090/metrics       # Métriques Prometheus
```

---

## API REST

MIRA embarque une API REST HTTP optionnelle pour les scripts, tableaux de bord ou intégrations non-MCP. Désactivée par défaut.

### Explorateur de mémoire local

Ouvrez [http://127.0.0.1:8080/](http://127.0.0.1:8080/) pour consulter les statistiques, la recherche sémantique, la timeline et le contexte causal avec **Why this memory?**.

```bash
./mira server --transport sse --with-api --api-addr 127.0.0.1:8080
```

Si l’authentification Bearer REST est activée, saisissez le même jeton dans le champ **API token** de l’explorateur. Il reste dans le stockage de session du navigateur et n’est joint qu’aux requêtes API.

### Activation

```bash
# Via flag CLI
./mira server --with-api --api-addr :8080 --api-token mon-secret

# Via config.yaml
api:
  enabled: true
  address: ":8080"
  auth_token: "mon-secret"
```

### Authentification

Quand `auth_token` est défini, les requêtes vers les endpoints de données `/api/v1` doivent porter :

```
Authorization: Bearer mon-secret
```

L’endpoint `/openapi.json` et les fichiers statiques du dashboard restent publics ; tous les endpoints de données `/api/v1` sont protégés par le jeton Bearer partagé configuré. Il s’agit d’une authentification de l’endpoint, sans autorisation par utilisateur ni par wing.

### Endpoints

| Méthode | Chemin | Description |
|---------|--------|-------------|
| `POST` | `/api/v1/memories` | Stocker une mémoire |
| `POST` | `/api/v1/memories/ingest` | Extraire des mémoires d'historique d'une conversation structurée |
| `GET` | `/api/v1/memories/{id}` | Charger le verbatim complet par UUID |
| `PUT` | `/api/v1/memories/{id}` | Mettre à jour le contenu |
| `DELETE` | `/api/v1/memories/{id}` | Supprimer une mémoire |
| `POST` | `/api/v1/memories/recall` | Recall de contexte (pipeline CBA complet) |
| `POST` | `/api/v1/memories/search` | Recherche sémantique vectorielle |
| `POST` | `/api/v1/memories/consolidate` | Consolider les mémoires redondantes |
| `POST` | `/api/v1/memories/revoke-consolidation` | Revenir d'une synthèse à ses mémoires sources |
| `DELETE` | `/api/v1/memories` | Effacer les mémoires (global ou scopé) |
| `GET` | `/api/v1/timeline` | Timeline chronologique |
| `POST` | `/api/v1/archive` | Archiver les vieilles mémoires |
| `GET` | `/api/v1/causal/{id}` | Chaîne causale d'une mémoire |
| `GET` | `/api/v1/status` | Statut système (JSON) |
| `GET` | `/openapi.json` | Spécification OpenAPI 3.1 |

### Exemples rapides

```bash
# Stocker une mémoire
curl -s -X POST http://localhost:8080/api/v1/memories \
  -H "Authorization: Bearer mon-secret" \
  -H "Content-Type: application/json" \
  -d '{"content":"Nous avons choisi PostgreSQL pour v2","wing":"backend","type":"decision"}'

# Recall de contexte
curl -s -X POST http://localhost:8080/api/v1/memories/recall \
  -H "Authorization: Bearer mon-secret" \
  -H "Content-Type: application/json" \
  -d '{"query":"Pourquoi PostgreSQL ?","budget":2000,"wing":"backend"}'

# Importer des messages de conversation (utiliser dry_run pour prévisualiser)
curl -s -X POST http://localhost:8080/api/v1/memories/ingest \
  -H "Authorization: Bearer mon-secret" \
  -H "Content-Type: application/json" \
  -d '{"wing":"backend","messages":[{"role":"user","content":"Nous avons choisi PostgreSQL pour la v2 grâce au support JSONB."}]}'

# Obtenir la spec OpenAPI (sans auth)
curl -s http://localhost:8080/openapi.json | jq .info
```

Voir [docs/API_REFERENCES.md](docs/API_REFERENCES.md) pour la référence complète avec tous les schémas.

---

## Performance

### Complexité algorithmique

| Opération | Complexité | Notes |
|-----------|------------|-------|
| Stockage T0, T1, T2 | O(1) | Insertion atomique |
| Recherche vectorielle | Recherche approximative des plus proches voisins | HNSW ANN ; latence selon l'index, les données et l'hôte |
| Allocation CBA | Heuristique gloutonne score/coût estimé | Aucune borne asymptotique ni garantie d'optimum global n'est revendiquée |
| BFS graphe causal | O(V+E) | V = nœuds, E = arêtes |

### Benchmarks

Le rapport LoCoMo de MIRA 0.9.1 mesure un rappel@10 de 29,9 % (0.298752037)
sur 1 976 requêtes, avec 0 échauffement et 1 répétition. Il s'agit du rappel
des éléments pertinents, pas de la qualité des réponses. Consultez le
[rapport versionné](https://mira.devbyben.fr/benchmarks/locomo#core-0.9.1).
Les autres rapports officiels v0.9.1 sont publiés sur la
[page benchmarks de MIRA](https://mira.devbyben.fr/benchmarks). Les résultats
SQLite et PostgreSQL pgvector sont séparés et décrivent un run sur une machine ;
ils ne prédisent pas toutes les charges. `make bench-locomo` reste un
microbenchmark local du sélecteur CBA ; malgré son nom, il ne lance pas le jeu
LoCoMo et ne mesure pas le rappel complet.

Le protocole reproductible sépare la qualité du rappel des latences de
composants et de l'application. Il conserve les échantillons bruts et la
provenance de l'hôte, du modèle, du backend, du jeu et de la source. Le jeu
synthétique sert à vérifier le comportement et les régressions ; il ne mesure
pas la qualité générale des réponses d'un agent. Les observations uniques de
préparation ne sont pas des estimations de percentiles. Voir
[`benchmarks/README.md`](benchmarks/README.md) pour les prérequis, commandes et
critères de publication.

### Optimisations en v0.3.3

- **Expansion de requête** — moyenne les embeddings de variantes nettoyées et centrées sur les mots-clés ; les résultats entre langues dépendent du modèle configuré
- **Recherche lexicale FTS5** — recherche full-text SQLite avec triggers auto et backfill
- **Fusion hybride RRF** — Reciprocal Rank Fusion (`k=60`) combinant HNSW et la recherche plein texte du backend
- **Clustering à la recherche** — déduplication en temps réel à cosine similarity ≥ 0.88
- **Récupération par tags** — table `memory_tags` avec boost automatique dans le scoring CBA
- **Reranker heuristique** — reranker lexical léger optionnel
- **Méthodes de seuil adaptatif** — élagage dynamique avec `iqr`, `elbow`, `mean_stddev`
- **Vector Store de fallback** — fallback transparent HNSW → parcours SQL exhaustif (SQLite ou PostgreSQL) quand l'index n'est pas prêt ; parcours utilisé par défaut sous Windows
- **Outil Clear Memory** — `mira_clear_memory` pour suppression globale ou par room
- **Résolution T0 chaîne causale** — `mira_causal_chain` résout les références `T0:` en IDs fingerprint
- **Visibilité des IDs** — `mira_recall` et `mira_timeline` incluent les IDs mémoire pour chaîner les outils

### Optimisations en v0.3.1

- **Lazy Evaluation** — calcul d'overlap uniquement pour les candidats prometteurs
- **Cache LRU** — 1000 entrées pour les embeddings de requête
- **Persistance HNSW** — rechargement rapide de l'index au redémarrage
- **SQLite WAL Mode** — performance lecture/écriture concurrente
- **Seuil adaptatif** — filtre les candidats dont la confiance d'extraction est faible ; ce n'est pas un seuil de pertinence pour petits corpus
- **Mapping room par défaut** — assignation automatique des rooms standards selon le type

---

## Architecture technique

### Architecture hexagonale (Clean Architecture)

**Domain** — règles enterprise, aucune dépendance externe
- `entities` : Verbatim, Fingerprint, Embedding, Candidate
- `valueobjects` : MemoryType, RenderMode, RelationType

**Use Cases** — règles applicatives, dépend uniquement du Domain
- StoreMemory, RecallMemory (CBA), LoadMemory
- GetTimeline, GetStatus, GetCausalChain, Archive
- `ports` : interfaces Repository et services

**Interface Adapters** — implémente les ports
- `storage` : SQLiteRepository
- `vector` : HNSWStore, SQLiteVectorStore, overlap cache
- `extraction` : NativeExtractor, CybertronEmbedder
- `webhook`, `metrics`

**Frameworks & Drivers** — détails techniques extérieurs
- SQLite3, HNSW lib, Cybertron, MCP Server

### Structure du projet

```
mira/
├── cmd/mira/              # Point d'entrée (CLI cobra)
│   └── main.go            # Sous-commandes : server, migrate, doctor, query, export, import
├── internal/
│   ├── domain/
│   │   ├── entities/      # Entités métier
│   │   └── valueobjects/  # Objets valeur
│   ├── usecases/
│   │   ├── ports/         # Interfaces (Repository, Services)
│   │   └── interactors/   # Implémentations use cases
│   ├── adapters/
│   │   ├── storage/       # SQLite repository
│   │   ├── vector/        # HNSW, SQLite vector store, overlap cache
│   │   ├── extraction/    # NLP, embeddings
│   │   ├── logging/       # Logging structuré
│   │   ├── webhook/       # Notifications HTTP
│   │   └── metrics/       # Métriques Prometheus
│   ├── interfaces/
│   │   ├── mcp/           # Contrôleur MCP (stdio / SSE / HTTP)
│   │   └── rest/          # API REST HTTP optionnelle (:8080)
│   ├── config/
│   └── app/               # Racine de composition (injection de dépendances)
├── docs/
│   ├── INDEX.md
│   ├── ARCHITECTURE.md
│   ├── FEATURES.md
│   ├── API_REFERENCES.md
│   └── MARKET_REFERENCES.md
├── SKILL.md
├── config.example.yaml
└── README_FR.md
```

---

## Développement

### Tests

```bash
go test -tags fts5 -v ./...                       # Tests unitaires
go test -tags fts5 -race ./...                    # Avec détection de race
go test -tags fts5 -bench=. -benchmem ./...      # Benchmarks
go test -tags fts5 -cover ./...                   # Couverture
```

### Commandes Make

```bash
make build        # Compiler
make test         # Tests (avec race detector)
make test-short   # Tests rapides
make bench        # Benchmarks
make bench-full   # Benchmarks complets
make bench-locomo # Microbenchmark historique du sélecteur CBA (pas LoCoMo)
make bench-public # Rapport local qualité et performance versionné
make bench-public-validate # Valider le rapport local
make bench-release VERSION=x.y.z # Valider, joindre et exporter le benchmark d'une release taguée
make run          # Compiler et lancer avec config.yaml
make clean        # Nettoyer les artefacts et données
make lint         # Linters
make fmt          # Formater le code
make install      # Installer dans GOPATH/bin
make prepublish VERSION=x.y.z  # Préparer une release
```

## Licence

Depuis v0.8.0, MIRA est disponible sous licence PolyForm Noncommercial 1.0.0.
L'usage commercial nécessite une licence écrite distincte. Les versions
historiques restent sous MIT et une licence future peut changer sans retirer
les droits déjà accordés. Consultez [docs/LICENSING.md](docs/LICENSING.md)
pour la politique du projet et [LICENSE](LICENSE) pour le texte contractuel.

## Versions et historique

Les notes de release sont centralisées dans [CHANGELOG.md](CHANGELOG.md).
Consultez aussi l’[historique des versions et l’état des benchmarks](https://mira.devbyben.fr/versions)
ou les [binaires publiés sur GitHub](https://github.com/benoitpetit/mira/releases).

---

## Références

### Bibliothèques clés

- estimation locale du coût en tokens — partagée par le recall MIRA et la mémoire intégrée, sans dépendance de tokenizer
- Implémentation Go native — NLP/NER à base de règles
- [cybertron](https://github.com/nlpodyssey/cybertron) — embeddings Transformer
- [hnsw](https://github.com/coder/hnsw) — graphes HNSW
- [mcp-go](https://github.com/mark3labs/mcp-go) — protocole MCP

### Modèle d'embedding

- **Modèle :** sentence-transformers/all-MiniLM-L6-v2
- **Dimensions :** 384
- **Taille :** ~80 Mo
- **Performance :** non publiée ; dépend de l'hôte, du runtime modèle et de la taille des lots

Le MiniLM par défaut est orienté anglais. MIRA accepte aussi le modèle
[`intfloat/multilingual-e5-small`](https://huggingface.co/intfloat/multilingual-e5-small)
avec ses préfixes requis `query:` / `passage:` et une migration `mira reembed`
transactionnelle. La qualité du rappel en français ou sur du code n'a pas encore
été mesurée ; le modèle par défaut reste donc inchangé jusqu'à une évaluation
représentative.

---

<div align="center">

**MIRA** — _Memory with Information-theoretic Relevance Allocation_

_« La mémoire est la sève de l'intelligence artificielle. »_

[Référence API](docs/API_REFERENCES.md) • [Changelog](CHANGELOG.md)

</div>

### Authentification HTTP locale

MCP HTTP, SSE, les données REST, les métriques et les endpoints de santé exigent un jeton bearer. Pour une écoute locale sans jeton configuré, MIRA crée un jeton aléatoire partagé dans `<storage.path>/local-auth-token`, protégé pour l'utilisateur courant. Lisez ce fichier localement pour configurer les clients ; ne le publiez pas. Les jetons configurés restent utilisables. Une écoute hors loopback exige des identifiants explicites. Host et Origin doivent correspondre à l'adresse d'écoute. Le tableau de bord et le document OpenAPI restent accessibles sur l'hôte configuré ; le tableau de bord demande le jeton avant d'accéder aux données.

Sur une écoute toutes interfaces, les clients API authentifiés peuvent utiliser un nom DNS ; le tableau de bord public accepte uniquement les adresses IP et `localhost`. Une écoute loopback accepte `localhost` et les adresses IP loopback. L'en-tête Origin, lorsqu'il est présent, doit correspondre à l'hôte et au port demandés.
