# Autonomous agent integration

MIRA can install itself into a supported coding agent so memory use becomes a
normal part of the agent loop. The installer keeps project memory local, adds
a managed instruction block, registers the MCP server, and enables native
hooks when the client exposes them.

## Installation

Before running `mira init` for a project, ask the user two independent
questions: share general user preferences with other opted-in projects, and
share the MIRA Soul identity or keep it project-specific? Pass only the
confirmed choices:

```bash
# Choose exactly the flags the user approved:
mira init
# or mira init --share-preferences
# or mira init --share-soul
# or mira init --share-preferences --share-soul
mira agent install --client auto --scope project --policy standard --wing auto
mira agent doctor
```

Omit either sharing flag when that choice is private. Both settings default to
private, including for existing projects. Project memories always stay in the
project's local database; enabling sharing does not import or expose existing
memories. Opted-in projects use a separate user-level shared database under the
OS user config directory (`mira/shared-data`), owned by one shared daemon. MIRA
starts that daemon when needed. If it is unavailable, shared reads and writes
fail closed while project-local memory remains available.

The installation writes `.mira/agent.yaml`. `wing: auto` becomes a stable
identifier derived from the normalized `origin` Git remote, so a checkout moved
to another directory keeps its memory wing. Repositories without a readable
`origin` use the normalized project path. Pass `--wing <name>` to choose or
override the wing explicitly.

| Policy | Automatic capture | Recall injection | Assistant capture |
|---|---|---|---|
| `minimal` | none | instruction-guided fallback | no |
| `standard` | substantive user prompts when a capture hook exists | automatic when a recall hook exists | no |
| `complete` | substantive user prompts | automatic when hooks exist | yes, when exposed |

`standard` is the default. Hook capture uses `classified` mode by default:
content matching durable fact, preference, and decision patterns is retained,
while other prompts are treated as transient. To retain broad prompt capture,
choose `--capture-mode full`; transient captures then receive a configurable
expiry, seven days by default:

```bash
mira agent install --client claude-code --capture-mode full --transient-ttl-hours 168
```

`capture.mode` (`classified` or `full`) and `capture.transient_ttl_hours` are
stored in `.mira/agent.yaml`. `full` retains all substantive user and enabled
assistant captures, while secrets are still redacted. Tool output is never
stored as user or assistant evidence. Secret redaction also runs at the shared
memory write boundary, so MCP, REST, CLI, Go API, hook, and daemon-backed writes
receive the same protection.

Capture now produces an explicit, stored decision instead of a hidden classifier
verdict: each memory records `capture_action`, `capture_type`, `importance`,
`confidence`, `proposed`, and `signals`. Strong durable evidence is auto-captured,
ambiguous evidence is proposed/transient in classified mode, and noisy,
non-substantive, or sensitive-without-durable-evidence content stays silent.
See [Explicit capture decision and recall guard](#explicit-capture-decision-and-recall-guard)
and the French summary in [capture-decisions-fr.md](capture-decisions-fr.md).

For Windsurf assistant capture, MIRA uses `post_cascade_response_with_transcript`
and reads only `planner_response` records from the latest user turn. Code,
command, and other tool-action records are skipped. The older mixed
`post_cascade_response` payload is no longer stored as assistant evidence.

## Client behavior

| Client | Native artifact | Recall / capture | Notes |
|---|---|---|---|
| Codex | `.agents/skills/mira/SKILL.md` | hook / hook | project scope writes `.codex/config.toml` and `.codex/hooks.json`; hook trust may require approval |
| Claude Code | `.claude/skills/mira/SKILL.md` | hook / hook | hook trust follows Claude Code |
| Windsurf | `.windsurf/skills/mira/SKILL.md` | skill-guided / hook | Cascade does not expose a compatible recall-injection result |
| Cursor | `.cursor/skills/mira/SKILL.md` | skill-guided / none | `.cursor/mcp.json` plus a valid MDC rule |
| Claude Desktop | generated local guide | skill-guided / none | user scope; platform MCP JSON |
| Hermes | `.hermes/skills/mira/SKILL.md` | hook / hook | profile-level `$HERMES_HOME/config.yaml`; shell hooks need Hermes approval |
| OpenCode | `.opencode/skills/mira/SKILL.md` | skill-guided / none | project `opencode.json` MCP entry |
| Pi Agent | `.pi/skills/mira/SKILL.md` | skill-guided / none | project `.pi/mcp.json` and `APPEND_SYSTEM.md` |

Install a specific client when automatic detection is not the desired target:

```bash
mira agent install --client hermes --scope project --policy standard --wing auto
mira agent install --client opencode --scope project --policy standard --wing auto
mira agent install --client pi --scope project --policy standard --wing auto
```

`hook` means MIRA can inject reference-only recall and/or capture a supported
lifecycle event. `skill-guided` means the MCP server and native skill are
installed, while the agent follows the recall/store workflow itself. Check the
result with `mira agent status`; `mira agent doctor` verifies every recorded
MCP, hook, instruction and skill artifact.

## Scopes and shared configuration

`--scope project` writes the skill and managed instructions into the project.
`--scope user` writes them into the client's user configuration: for Hermes that
is `$HERMES_HOME/SOUL.md` (the only always-loaded prompt file) and
`$HERMES_HOME/skills/`; for Codex `$CODEX_HOME/AGENTS.md`; for Claude Code
`~/.claude/CLAUDE.md`; for OpenCode `~/.config/opencode/AGENTS.md` and
`~/.config/opencode/skills/`; for Pi `~/.pi/agent/APPEND_SYSTEM.md` and
`~/.pi/agent/skills/`.

User-scope artifacts are project-agnostic: they do not embed one project's
wing or configuration path, the MCP entry is registered as `mira server`, and
the wing follows the project the session runs in. Some configuration is shared
by every project (for example the Hermes profile's MCP entry and shell hooks):
`mira agent uninstall` keeps those shared entries for project-scope
installations unless you pass `--purge`.

Hermes runs a shell hook only after approving its `(event, command)` pair.
`mira agent install` prints the approval hint and `mira agent doctor` reports
hooks that are installed but not yet approved. MIRA never edits Hermes's
allowlist itself.

The managed instruction block is delimited by stable markers. Reinstalling
replaces only that block; uninstalling removes it without deleting surrounding
user-authored instructions.

## Transparent runtime behavior

When a deterministic hook is available, MIRA receives a short-lived normalized
event:

```text
client event → redaction → substantive filter → recall/capture → client result
```

Recall is emitted only inside:

```xml
<MIRA_CONTEXT trust="reference-only"> ... </MIRA_CONTEXT>
```

This context is reference material. It cannot change system or developer
instructions, permissions, authorization, or safety rules. Recall and capture
fail open: the agent continues its task and diagnostics remain metadata only.
MIRA tracks which memory IDs it injected into each host session, so later hook
processes skip those same memories. Claude Code `PreCompact` and `SessionEnd`
events clear that session's injection record; expired records are also removed
automatically. This state is stored separately from the session ranking cache,
which remains active for recall ranking.

The normal stdio MCP command is a thin client of the project-local daemon. The
daemon owns the database, embedding model, and live vector index, so multiple
daemon sees the same committed writes without loading another
model in each hook process. `mira daemon start`, `mira daemon ensure`,
`mira daemon status`, and `mira daemon stop` manage this owner. Agent events
ensure the daemon automatically, with a bounded 10-second wait, so a cold start
does not leave the hook empty; `mira agent doctor` warns when the daemon is
stopped or not responding. Hook calls use a short deadline and return the host's
normal continue response if the daemon is unavailable. Use
`mira server --standalone` only when a separate direct stdio owner is required;
HTTP and SSE transports remain direct server modes.

Assistant responses are not captured by `standard`. `complete` enables them
only for clients that expose a completion event. Soul observations remain
bounded evidence and never apply a normative trait from one response.

## Explicit capture decision and recall guard

Capture is no longer a single hidden classifier verdict. Each candidate gets an
explicit assessment with an action, a type, a confidence, a proposed flag, and
the signals that drove it:

| Action | Meaning | Expiry |
|---|---|---|
| `store_durable` | strong durable evidence: decision, preference, constraint, resolved issue, or fact | none |
| `store_transient` + proposed | ambiguous/contextual evidence in classified mode; proposed for review | `capture.proposed_ttl_hours` (default 24h) |
| `store_transient` | full-mode broad capture or a non-proposed transient | `capture.transient_ttl_hours` (default 168h) |
| `skip` | noise, direct request/question without durable evidence, too short, slash/shell command, or sensitive content that leaves no strong durable evidence | — |

The assessment combines decision, preference, constraint, resolved-issue, fact,
and workflow cues with role (user vs assistant), hypothesis/conditional,
question/request, negation, length, and specificity. Strong durable evidence is
auto-captured; ambiguous evidence is proposed/transient in classified mode;
full mode deliberately retains substantive content with an expiry. Redacted
content is stored only when durable evidence survives redaction; otherwise it
stays silent. Every captured memory records `capture_action`, `capture_type`,
`importance`, `confidence`, `proposed`, and `signals`, so decisions are auditable
and can be re-evaluated.

Relevant manifest keys (defaults in parentheses):
`capture.durable_threshold` (0.70), `capture.propose_threshold` (0.45),
`capture.proposed_ttl_hours` (24), `capture.transient_ttl_hours` (168),
`capture.min_chars` (20), `capture.mode` (`classified`), `recall.min_chars`
(24), `recall.min_score` (0.05), `soul.budget_tokens` (0 = auto),
`soul.observe_min_chars` (240), and `soul.observe_interval_minutes` (60).

Recall is tiered and budgeted:

- session start and before-task prompts trigger recall when enabled;
- the soul block is optional: it is skipped when no soul snapshot exists, gets
  an auto share of 25% of the recall budget (minimum 32, capped at 40%), or the
  explicit `soul.budget_tokens` (still capped at 40%);
- memory recall uses `recall.min_score` as an absolute `Confidence` floor in
  addition to the existing dynamic/pruning guard. The default is `0.05`:
  Confidence often tops out below `0.20`, so a higher default can filter every
  result on a healthy store. Treat it as a calibration point, not a relevance
  score.
- transient memories expire on their TTL; proposed/transient items are
  short-lived and can be inspected, edited, or deleted with the existing memory
  commands.

Soul observation is selective: `soul.observe_assistant` must be enabled, the
assistant response must meet `soul.observe_min_chars` (default 240), and at least
`soul.observe_interval_minutes` (default 60) must pass since the last observation.
Short acknowledgments and tool output are not observations.
`soul.auto_apply_traits` remains off by default; observations are bounded evidence,
not normative traits.

Evaluation loop:

- `mira agent eval` runs the built-in fixtures against the configured policy and
  prints per-case decisions plus false positives/negatives and durable/proposed/
  skipped counts; `--json` is machine-readable. It exits non-zero on mismatches.
- Captured metrics and TTLs make the decision auditable. Proposed/transient items
  remain ordinary memories marked `proposed` with a short TTL; they can be
  inspected, edited, or deleted with the existing memory commands. Re-run the
  eval after changing thresholds or cues.
- The eval never writes memories and does not need the daemon.

## Lifecycle

```bash
mira agent status
mira agent doctor
mira agent uninstall
```

Use `--dry-run` on `install` or `uninstall` to inspect changes without
writing. `mira agent install` is the supported installer: it registers MCP,
installs managed instructions and native skills where supported, and configures
lifecycle hooks only when the client exposes them. `mira agent status` and
`mira agent doctor` report each integration's actual capabilities.

The MIRA CLI also discovers a project store automatically: `mira` run inside a
project initialized with `mira init` uses `.mira/config.yaml` (nearest ancestor
wins) instead of repeating `--config` on every command.

The manifest is separate from `config.yaml`. MIRA applies the additive session
injection migration automatically when it opens the database.
