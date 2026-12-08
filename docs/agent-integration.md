# Autonomous agent integration

MIRA can install itself into a supported coding agent so memory use becomes a
normal part of the agent loop. The installer keeps project memory local, adds
a managed instruction block, registers the MCP server, and enables native
hooks when the client exposes them.

## Installation

From an initialized project:

```bash
mira init
mira agent install --client auto --scope project --policy standard --wing auto
mira agent doctor
```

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
MCP clients and hooks see the same committed writes without loading another
model in each hook process. `mira daemon start`, `mira daemon status`, and
`mira daemon stop` manage this owner. Hook calls use a short deadline and return
the host's normal continue response if the daemon is unavailable. Use
`mira server --standalone` only when a separate direct stdio owner is required;
HTTP and SSE transports remain direct server modes.

Assistant responses are not captured by `standard`. `complete` enables them
only for clients that expose a completion event. Soul observations remain
bounded evidence and never apply a normative trait from one response.

## Lifecycle

```bash
mira agent status
mira agent doctor
mira agent uninstall
```

Use `--dry-run` on `install` or `uninstall` to inspect changes without
writing. `mira setup` is the legacy client setup command and remains available
for compatibility alongside the hidden hook commands; prefer
`mira agent install`.

The MIRA CLI also discovers a project store automatically: `mira` run inside a
project initialized with `mira init` uses `.mira/config.yaml` (nearest ancestor
wins) instead of repeating `--config` on every command.

The manifest is separate from `config.yaml`. MIRA applies the additive session
injection migration automatically when it opens the database.
