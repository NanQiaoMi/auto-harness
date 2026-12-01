# Agent profiles and plugin manifests

An agent profile is the declarative environment layer between the
harness kernel and a particular way of working. It selects the model,
prompt, tool surface, plugins, MCP servers, skills, prompt templates,
context policy, run-guard thresholds, prompt-cache policy, model routing,
initial planning and
child-process environment without adding another code path to the agent loop.

A profile does not make code trusted. Every plugin and MCP process it
names still goes through the normal trust, permission and execution
paths.

## Selecting a profile

```bash
# A name in ~/.harness/profiles/coding.json
./bin/harness -profile coding

# An explicit file, regardless of the current project
./bin/harness -profile ./team/ci-profile.json

# The same default for embedding or CI
export HARNESS_PROFILE=coding
./bin/harness -rpc

# List names, scopes and paths without loading a model
./bin/harness -list-profiles
```

A domain pack can supply the profile and its supporting skills, prompts
and permission rules; see [packs.md](packs.md). With `-pack`, a selector
that names one of the pack's profiles is resolved there first, and a
missing selector uses the pack's default profile.

Selection order:

1. Explicit profile path.
2. A trusted project's `.harness/profiles/<name>.json`.
3. The user's `~/.harness/profiles/<name>.json`.

Project profiles use the project trust decision already saved in
`~/.harness/trust.json`, or `trust_project: true`. A first run that is
still waiting for the interactive trust prompt does not load a project
profile: model and session assembly happen before that prompt. Trust
the project in one run, then select its profile in the next. An
explicit profile path is always available because the user named it.
After the normal trust pass, the runtime rechecks the decision and
aborts if an extension vetoed the project. No project-selected plugin,
MCP server, skill or prompt is assembled in that case.

A project profile is configuration that can select code. Its
`plugin_dirs`, `skill_dirs` and `prompt_dirs` are resolved and validated
when the profile loads, and after trust they may point outside the
repository. Review those paths before trusting a project, exactly as
you would review its extension list.

## Profile schema

```json
{
  "schema_version": 1,
  "name": "coding",
  "description": "Repository work with shell and file tools",
  "provider": "anthropic",
  "model": "claude-sonnet-5-5",
  "base_url": "${HARNESS_GATEWAY_URL:-https://api.anthropic.com}",
  "system_prompt_file": "prompts/system.md",
  "max_turns": 40,
  "max_tokens": 8192,
  "tools": ["bash", "read", "write", "edit", "mcp__docs__search"],
  "plugins": ["pdf-tools", "git-tools"],
  "plugin_dirs": ["../team-plugins"],
  "mcp_servers": ["docs", "filesystem"],
  "skills": ["pdf-tools", "release-notes"],
  "skill_dirs": ["../shared-skills"],
  "prompts": ["review"],
  "prompt_dirs": ["../shared-prompts"],
  "context": {
    "compact_at": 0.7,
    "keep_recent_messages": 6,
    "artifact_threshold": 24000
  },
  "verification": {
    "commands": [
      {"name": "test", "command": "go test ./...", "timeout_seconds": 300}
    ],
    "max_attempts": 2
  },
  "guard": {
    "repeat_threshold": 3,
    "stall_turns": 4
  },
  "prompt_cache": {
    "ttl": "5m",
    "prompt_cache_key": "coding-profile"
  },
  "routing": {
    "fallbacks": ["gpt-5.2"],
    "utility_model": "claude-haiku-5-5",
    "max_usd_per_run": 2.0
  },
  "planning": {
    "enabled": false
  },
  "executor": {
    "backend": "docker",
    "image": "golang:1.26",
    "network": "none"
  },
  "web": {
    "fetch": {"timeout_seconds": 45},
    "search": {"provider": "tavily"}
  },
  "memory": {
    "recall": 10,
    "extract": false
  },
  "knowledge": {
    "chunk_tokens": 600,
    "search_tokens": 3000
  },
  "env": {
    "PDF_CACHE_DIR": "${HOME}/.cache/pdf-tools",
    "LOG_LEVEL": "info"
  }
}
```

Unknown fields, a wrong schema version, duplicate selections and bad
values fail at load time. A typo must not silently produce a weaker
environment.

### Selection fields

| Field | Effect |
|---|---|
| `provider`, `model`, `base_url` | Model routing. Missing provider is inferred from the model. |
| `system_prompt`, `system_prompt_file` | Mutually exclusive prompt override. |
| `max_turns`, `max_tokens` | Agent-loop and completion caps. |
| `tools` | Exact active-tool allowlist after every tool source has registered. |
| `plugins` | Process-plugin allowlist by manifest `name`, or executable basename for legacy plugins. |
| `plugin_dirs` | Additional plugin discovery roots. |
| `mcp_servers` | MCP server allowlist from the merged user/project/config catalog. |
| `skills`, `skill_dirs` | Skill selection and additional skill roots. |
| `prompts`, `prompt_dirs` | Prompt-template selection and additional roots. |
| `context` | Overlay on the effective context-governance settings. |
| `verification` | Post-change project checks; overrides the global `config.json` block. See [verification.md](verification.md). |
| `guard` | Run-guard thresholds; overrides the global `config.json` block. See [guard.md](guard.md). |
| `prompt_cache` | Stable-prefix caching; merges over the global block. See [prompt-cache.md](prompt-cache.md). |
| `routing` | Primary/fallback models, utility model and per-run cost cap; merges over the global block. See [routing.md](routing.md). |
| `planning` | Whether a utility-model call seeds the initial task plan; merges over the global block. See [structured-output.md](structured-output.md). |
| `executor` | Where bash and file tools run; merges over the global block. See [executor.md](executor.md). |
| `web` | Fetch limits, SSRF policy and search provider for `webfetch`/`websearch`; merges over the global block. See [web.md](web.md). |
| `memory` | Recall budget, half-life, store directory and extraction for durable notes; merges over the global block. See [memory.md](memory.md). |
| `knowledge` | Chunk size, overlap, file and document limits, store directory and search budget for the knowledge base; merges over the global block. See [knowledge.md](knowledge.md). |
| `env` | Variables passed only to plugin and MCP child processes. |

CLI flags win over the profile. The profile in turn wins over the
config file and environment defaults.

Provider-specific defaults are resolved against the final provider, not
the provider that happened to be active before the profile loaded. A
profile that switches to Anthropic therefore uses `ANTHROPIC_API_KEY`
and `ANTHROPIC_BASE_URL`; switching to an OpenAI-compatible endpoint
uses `OPENAI_API_KEY` and `OPENAI_BASE_URL`. Explicit `api_key` /
`base_url` values in the config file, an explicit profile `base_url`,
and the corresponding CLI flags remain authoritative.

### Empty is not missing

For `tools`, `plugins`, `mcp_servers`, `skills` and `prompts`:

- **field omitted or `null`** means normal discovery; use everything.
- **`[]`** means an explicit empty set; expose none.
- **`["name"]`** means exactly those entries.

This distinction is why an agent profile can describe a tool-free
narrator, a shell-only operator and a full coding environment without
special modes in the kernel.

## Verification

A profile's `verification` block replaces the global `config.json` block
rather than merging with it. `"enabled": false` turns verification off
for that profile even when the global block enables it. The commands are
trusted configuration: a model can never add or replace them. Modes,
auto-detection, feedback limits and events are documented in
[verification.md](verification.md).

`examples/agent-profiles/verified-coding.json` is a ready-to-copy
profile that enables auto-detected checks.

## Guard

A profile's `guard` block replaces the global `config.json` block rather
than merging with it, and the runtime distinguishes three cases:

- **field omitted** — the global block applies; with no global block,
  the run guard is on with the `3 / 4` defaults;
- **`{"enabled": false}`** — this profile turns the guard off even when
  the global block enables it;
- **a partial block** — the fields it names are validated and the rest
  take defaults.

The thresholds are `repeat_window` (8), `repeat_threshold` (3) and
`stall_turns` (4). Invalid combinations (a threshold below 2, a window
smaller than the threshold, a value above 50) fail at profile load time.
Detection semantics, stop reasons and events are documented in
[guard.md](guard.md).

## Prompt cache

A profile's `prompt_cache` block merges over the global `config.json` block
instead of replacing it: a profile can set only `"ttl": "1h"` and keep the
global `enabled` flag and `prompt_cache_key`. `"enabled": false` turns
explicit breakpoints off even when the global block enables them. The
runtime passes the resolved settings to delegated agents, so a child keeps
the parent's cache policy. Layout, provider behavior and metrics are in
[prompt-cache.md](prompt-cache.md).

## Model routing

A profile's `routing` block merges over the global one. Fields it leaves
empty keep the global value, so a profile can add a fallback list without
repeating the primary model, or tighten `max_usd_per_run`. An explicit
empty `"fallbacks": []` clears an inherited list, and
`"max_usd_per_run": 0` removes an inherited cap. The profile's own
`model` still wins over `routing.primary`; the routing block is the
declarative default for runs that do not name a model.

Delegated agents inherit the resolved fallbacks, the shared health
tracker and the USD cap. Trigger rules, circuit breaking and the judge
model precedence are in [routing.md](routing.md).

## Initial planning

`planning` controls the one structured-output call that seeds the todo
plan before a session's first user run. It merges over the global block
like `prompt_cache` does: `"enabled": false` keeps the todo tool but
skips the seed, and a profile without the block keeps the global
setting. The plan is generated on the utility model, is never written
over an existing plan, and a failed call only logs a warning. The
schema, trigger rules and repair semantics are in
[structured-output.md](structured-output.md).

## Executor

An `executor` block chooses where shell commands and the file tools run.
It merges over the global block, so a profile can switch only the image
or the network without repeating the backend. A profile that sets
`"backend": "docker"` needs an image; the container receives the
workspace as its only mount, and the tools see `/workspace` paths. The
OS shell sandbox and the Docker backend cannot be combined. Backend
behavior, security boundaries and the P2-1 limits (delegated agents and
verification still run on the host) are in [executor.md](executor.md).

## Web

A `web` block tunes `webfetch` and `websearch` for a profile. It merges
field by field over the global block: a profile can raise the fetch
timeout for slow documentation sites or select a different search
provider without repeating the rest. A profile that names a search
provider still needs its key in the environment; without one, the
`websearch` tool is not registered for that run. Private-address
blocking stays on unless `fetch.allow_private` is set. Configuration,
provider details and the untrusted-content wrapper are in
[web.md](web.md).

## Memory

A `memory` block tunes durable notes for a profile. It merges field by
field over the global block: a research profile can recall more notes
while a batch profile keeps extraction off to avoid the extra utility
model call. The store directory, scope layout and extraction rules are
in [memory.md](memory.md).

## Knowledge

A `knowledge` block tunes the document store for a profile. It merges
field by field over the global block: a research profile can use smaller
chunks and a larger search budget, while a coding profile can leave the
defaults. `enabled: false` removes the three knowledge tools for that
run. The store layout, incremental ingest and citation rules are in
[knowledge.md](knowledge.md).

## Environment expansion

`env` values and path fields support:

```text
${NAME}            required; missing is an error
${NAME:-fallback}  fallback when not set
$$                 a literal dollar sign
```

Bare `$NAME` stays literal, which avoids damaging prompts and shell
snippets. Profile `env` values are never printed by `/profile` or RPC;
only their keys are visible. Do not put raw credentials in a profile:
reference the existing environment variable instead.

The same syntax and strict missing-variable behavior applies to MCP
`command`, `args`, `cwd`, `env`, `url` and `headers`. Profile values
win over the harness process environment there as well.

Relative `system_prompt_file`, `plugin_dirs`, `skill_dirs` and
`prompt_dirs` paths resolve against the profile file's directory.

## Plugin manifest v1

A directory plugin contains `plugin.json` and its program:

```text
pdf-tools/
├── plugin.json
├── plugin.py
└── references/formats.md
```

```json
{
  "schema_version": 1,
  "name": "pdf-tools",
  "version": "0.1.0",
  "description": "PDF extraction and conversion tools",
  "command": ["python3", "plugin.py"],
  "cwd": "${pluginDir}",
  "env": {
    "PDF_CACHE_DIR": "${PROFILE_CACHE_DIR}"
  },
  "capabilities": ["tools", "hooks"],
  "supervisor": {
    "restart": "on_failure",
    "max_restarts": 3,
    "backoff_ms": 250,
    "max_backoff_ms": 30000
  }
}
```

The descriptor is a launch and identity contract. It is **not** a
second tool registry: after launch, the extension's runtime `manifest`
response remains the authority for tool names, JSON schemas and
consulted events.

Rules:

- exactly one JSON value, with unknown fields rejected;
- `schema_version: 1`, a stable `name`, and a non-empty `version`;
- `command` is a non-empty string array;
- `cwd` resolves inside the plugin directory, including after symlink
  resolution;
- a path-like executable also resolves inside the plugin directory;
  use a bare command such as `python3` for a PATH lookup;
- `capabilities` may contain `tools`, `commands`, `hooks` and `events`.
  If omitted, the plugin keeps the legacy unrestricted behavior. If
  present, it is an explicit grant: the runtime rejects undeclared tools
  or consult hooks, refuses a manifest that offers commands, and drops
  undeclared pushed events.
- `supervisor` is optional and controls process recovery. If it is
  omitted, the plugin keeps the historical one-process lifetime.
  `restart` must be `never`, `on_failure` or `always`;
  `max_restarts` must be between 0 and 100;
  `backoff_ms` and `max_backoff_ms` must be between 0 and 60000, and
  the initial backoff cannot exceed the maximum.

`capabilities` is not confinement. It decides which protocol surfaces
the extension may use inside the harness; it says nothing about what the
process can touch. A plugin granted only `tools` still runs as the same
user with the same file permissions, so it can read the SSH keys the
harness can read. For that, use the process sandbox below.

Available expansion names in a plugin manifest:

```text
${PLUGIN_DIR} or ${pluginDir}
${PLUGIN_NAME}
${PLUGIN_VERSION}
${PROFILE_ENV_NAME}
```

Profile `env` is available while the manifest is validated and is
merged into the child environment. Manifest `env` overrides profile
`env`. For manifest plugins the harness always sets `HARNESS_PLUGIN_DIR`,
`HARNESS_PLUGIN_NAME` and `HARNESS_PLUGIN_VERSION`; those reserved
values win last.

Legacy plugins remain supported. An executable directly in
`~/.harness/extensions`, `<project>/.harness/extensions`, a configured
`extension_dirs` entry, or directly inside a manifest-free subdirectory
is still launched as before. A manifest plugin is one candidate even
when its directory contains helper executables.

### Confining a plugin process

`sandbox_plugins` in `config.json` (or `-sandbox-plugins`) puts every
plugin child process inside the same operating-system sandbox the bash
tool can use — on macOS, Seatbelt through `sandbox-exec`. The kernel,
not the harness, is then what stops the child from reading a denied
path.

```json
{
  "sandbox_plugins": true,
  "sandbox_plugins_network": false,
  "sandbox_plugins_require": true
}
```

- The plugin's own directory is writable and the usual credential
  locations (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.config/gh`, `~/.kube`,
  `~/.docker`) are not readable. Everything else is readable, because a
  process cannot start when it may not read the system libraries.
- `sandbox_plugins_network` is separate from `sandbox_allow_network`
  on purpose: a plugin that fetches a URL and a shell command that
  curls are different risks, and the default is denial for both.
- `sandbox_plugins_require` turns "this platform has no sandbox" into a
  load error instead of a warning and an unconfined child. Without it
  the harness prints a warning and loads the plugin anyway; set it when
  the confinement is the reason the plugin is trusted.
- Only `darwin` has a sandbox today. On Linux the options are a warning
  or, with `sandbox_plugins_require`, a refusal — there is no
  "probably fine" middle ground, and running a plugin the user asked to
  confine without confining it would be the harness lying about what it
  did.
- `/plugins` shows the profile in effect for each sandboxed plugin.

This is confinement of the process, not a permission layer for what it
does inside the protocol: capabilities still decide that, and the
sandbox cannot tell a well-behaved plugin from a hostile one.

### Supervised process lifecycle

Supervision is process-level recovery, not task checkpointing. A
restart starts a fresh child: in-memory state, open work and unfinished
calls are not resumed. The value is keeping a stateless tool or policy
process available after a crash, not pretending that an interrupted
task survived it.

`restart` has three modes:

- `never` keeps the historical one-process lifetime;
- `on_failure` replaces a child that exits non-zero;
- `always` also replaces a clean exit.

If `max_restarts` is omitted it defaults to 3. The count is the number
of successful replacements over the lifetime of this loaded extension,
not a per-crash allowance. Explicit `0` means one crash is final. After
the budget is exhausted, or after 100 replacements, no further child is
started and the plugin becomes unhealthy. `/reload` creates a new
extension instance and resets the budget.

`backoff_ms` defaults to 250 and `max_backoff_ms` to 30000. A value of
`0` for either duration selects its default. The delay doubles after
each replacement until it reaches the maximum; nonzero values below
10 ms are raised to 10 ms and the process API clamps the maximum at
60 seconds.

Every replacement must pass the manifest handshake. Its runtime
manifest must be exactly equal to the manifest approved during the
initial setup. A plugin cannot add tools, drop consult authority or
otherwise change its declared capabilities by crashing. A changed
manifest, repeated handshake failure or exhausted restart budget
terminates supervision for this instance.

Tool registrations stay in the host registry across a restart and
route to the new child once it is running. While the child is down or
inside a restart backoff:

- tool calls return an error because there is no live process;
- consult gates such as `tool_call` and `user_bash` fail closed;
- `input` keeps its safe default, leaving the user's prompt unchanged;
- stopping or reloading the extension cancels the pending backoff and
  waits for the supervisor to exit.

Health is visible in `/plugins` and `get_plugins`. For a loaded plugin,
the state is `loaded`, `restarting` or `unhealthy`; the payload also reports
`restartMode`, `restartCount`, `maxRestarts`, `healthy`, `restarting`,
`lastExit` and `lastError`. These are point-in-time observations, so a
successful restart can change them between two reads.

Earlier discovery roots win duplicate names. That keeps the user's
plugin ahead of a project plugin trying to replace the same name.

Built-in Go extensions and `config.json`'s `extension_command` are base
runtime, not catalog plugins: the profile allowlist applies to plugins
found in the user, project and `plugin_dirs` discovery roots.

## Registry installation and lockfile

Managed plugins are installed below `~/.harness/plugins/<name>` and
discovered in the same user-trusted scope as `~/.harness/extensions`.
A profile still has to select a plugin by name; installation does not
activate it automatically.

```bash
# Local registry document
./bin/harness \
  -plugin-index ./registry.json \
  -plugin-install pdf-tools@^1.2.0

# HTTPS registry
./bin/harness \
  -plugin-index https://plugins.example.com/index.json \
  -plugin-install pdf-tools

./bin/harness -plugin-list
./bin/harness -plugin-verify
./bin/harness -plugin-remove pdf-tools
```

`HARNESS_PLUGIN_INDEX` supplies the default registry source. `@` takes
an exact version or one of these constraints:

```text
*
1.2.3
>=1.0.0 <2.0.0
^1.2.3       >=1.2.3 and <2.0.0
~1.2.3       >=1.2.3 and <1.3.0
```

Versions are stable `MAJOR.MINOR.PATCH` values. Dependency resolution
selects the highest satisfying release for the requested plugin and
all transitive dependencies, backtracking when two packages impose
different constraints.

The registry document is strict JSON. A signed registry adds a stable
publisher and an Ed25519 signature:

```json
{
  "schema_version": 1,
  "publisher": "acme",
  "plugins": {
    "pdf-tools": {
      "description": "PDF extraction and conversion",
      "versions": {
        "1.2.0": {
          "artifact": {
            "url": "artifacts/pdf-tools-1.2.0.tar.gz",
            "sha256": "0000000000000000000000000000000000000000000000000000000000000000"
          },
          "dependencies": {
            "shared-runtime": ">=1.0.0 <2.0.0"
          }
        }
      }
    }
  },
  "signature": {
    "algorithm": "ed25519",
    "key_id": "ed25519:<sha256-of-public-key>",
    "value": "<base64-signature>"
  }
}
```

The signature covers canonical JSON with the `signature` field removed,
prefixed by the fixed registry-signature protocol domain. Publisher,
plugin metadata, artifact URLs, artifact SHA-256 values and dependency
constraints are all authenticated as one document. `key_id` is the
lowercase SHA-256 fingerprint of the raw Ed25519 public key.

Create and trust a publisher key with the included signer. Key
generation refuses to overwrite existing files and writes the private
key with mode `0600`. The signer accepts a PKCS#8 PEM Ed25519 private
key; the trust command accepts a PKIX PEM public key or its raw base64
form.

```bash
go run ./cmd/plugin-registry-sign -generate-key \
  -private-key-out publisher.pem \
  -public-key-out publisher.pub
go run ./cmd/plugin-registry-sign \
  -index ./registry.json \
  -publisher acme \
  -key publisher.pem \
  -out ./registry.signed.json

./bin/harness -plugin-trust acme=publisher.pub
./bin/harness -plugin-trust-list
./bin/harness -plugin-untrust acme
```

OpenSSL 3 can generate the same key formats, but some LibreSSL versions
shipped with macOS do not support Ed25519.

The trust root defaults to `~/.harness/plugin_publishers.json`;
`HARNESS_PLUGIN_TRUST_FILE` overrides the path. It stores public keys
only. A remote HTTP(S) registry must be signed by a trusted publisher
unless the caller explicitly passes `-plugin-allow-unsigned`, which
prints a warning. Local registry files may remain unsigned for offline
development. A signed local or remote registry with an unknown
publisher, unknown key ID, altered payload or invalid signature is
rejected.

An artifact URL resolves relative to the registry document. Local
registry files may reference local artifacts; remote registries may
reference HTTPS artifacts. Plain HTTP is accepted only for loopback
development servers. Artifacts are `.tar.gz` archives with
`plugin.json` either at the archive root or inside one top-level
directory.

Installation is transactional and fail-closed:

1. Apply the registry trust policy and verify the signature before
   trusting any metadata.
2. Resolve the complete dependency set.
3. Download/read and SHA-256-check every artifact before extraction.
4. Reject absolute paths, traversal, duplicate paths, links, devices,
   oversized archives and oversized expanded trees.
5. Verify each manifest name/version matches the registry release.
6. Compute a deterministic digest of each complete plugin tree.
7. Stage every replacement before swapping managed directories.
8. Write the lockfile last; any commit failure restores the previous
   directories.

`~/.harness/plugins/plugins.lock.json` schema 2 records the version,
artifact digest, tree digest, registry source, publisher, signer key
ID and dependency constraints. Schema 1 lockfiles remain readable and
are upgraded on the next write. The lockfile is not itself signed, so
it is provenance metadata rather than tamper-evident history.
`-plugin-verify` recomputes every tree digest, checks locked dependency
versions and reports manifest directories not present in the lock.
`-plugin-remove` refuses to remove a plugin another managed plugin
still depends on.

SHA-256 proves that the downloaded artifact and installed tree match
the registry metadata. Ed25519 registry signatures additionally prove
which trusted publisher signed that metadata and its artifact digests.
They do **not** sandbox plugin code, revoke a compromised key, prove
that a fresh registry is newer than a previously seen one, or provide
automatic updates and rollback channels. Key revocation/expiry,
anti-rollback/freshness and registry-driven update policy remain
separate security and lifecycle work.

## Assembly order

The order is deliberate:

1. Load config and resolve the profile.
2. Apply profile, then CLI overrides.
3. Build the model registry and session.
4. Load trusted built-ins, legacy/config extensions and selected plugins.
5. Resolve project trust, then load trusted project resources.
6. Register built-in tools (`bash`, `read`, `write`, `edit`, `git`,
   `checkpoint`) and the permission guard.
7. Connect selected MCP servers and register their tools.
8. Load selected skills and prompt templates.
9. Apply the exact active-tool allowlist.
10. Build the agent and context manager.

Applying the tool allowlist last means it can include built-ins, plugin
tools and MCP tools in one list. An unknown tool is a startup error,
not a silent omission. A profile-selected MCP server that is missing or
fails to connect is a startup error for the same reason. Normal
best-effort discovery remains the default when the profile does not
name a server list.

Workspace checkpoints are a runtime safety mechanism, not part of the
profile. Even when a profile hides the `checkpoint` or `git` tool, a
mutating tool that remains active still gets an automatic checkpoint
before it runs (unless the process starts with `-no-git-checkpoints`).
The `checkpoint` tool is how the model can inspect or restore that
history; hiding it does not turn the rollback guarantee off.

## Visibility

```text
/profile    active profile, source, selections, active tools and warnings
/plugins    plugins, versions, paths, selection, load and supervision health
/mcp        selected and connected MCP servers
/skills     loaded skills and missing selections
/prompts    loaded prompt templates
```

RPC clients can use:

```json
{"id":"p","type":"get_profile"}
{"id":"q","type":"get_plugins"}
```

`get_profile` reports selection modes and environment **keys**, never
environment values or prompt text.

`/reload` performs profile discovery before replacing the live
extension set. If a profile-selected plugin disappeared, the old
environment stays active and the command reports the missing selection
instead of half-loading the new one.

## Deliberate boundaries

This layer now provides registry-based installation, Ed25519 publisher
authentication, dependency resolution, tree verification and an
optional operating-system sandbox for plugin processes. It does not yet
provide key revocation/expiry, registry anti-rollback or freshness
policy, automatic updates, rollback channels, a registry UI,
per-profile sandbox policy (the sandbox is per-run, not per-plugin),
multi-tenant quotas or task checkpoint/resume. The plugin sandbox is
macOS-only, and it is a process boundary, not a container: the child is
still the same user, and it can still reach anything the profile
declares readable. Workspace checkpoints restore Git state (worktree,
index, HEAD/refs and stash). The turn-level `/undo` (RPC
`restoreContext:true`) additionally restores the workspace to the
oldest snapshot of the current turn and moves the session branch to its
pre-turn anchor. A read-only turn moves the branch only and reports
that files were unchanged. It does not snapshot model memory, other
sessions, running tasks or external effects. Those need separate
security and lifecycle work.
The current contract remains inspectable composition with the existing
trust and permission model, plus bounded process recovery when a plugin
explicitly opts in and Git-backed workspace rollback inside a worktree.

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「Agent 环境 profile（[agentprofile/](../agentprofile/)、[docs/agent-profiles.md](agent-profiles.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### Agent 环境 profile（[agentprofile/](../agentprofile/)、[docs/agent-profiles.md](agent-profiles.md)）

profile 把「一个环境需要什么」变成一份可检查的 JSON，而不是散落在启动参数、配置文件和
代码分支里。它可以在一次装配中同时选择模型、系统提示词、工具白名单、进程插件、MCP
server、Skills、Prompt 模板和上下文压缩参数：

```json
{
  "schema_version": 1,
  "name": "coding",
  "model": "claude-sonnet-5-5",
  "max_turns": 40,
  "tools": ["bash", "read", "write", "edit"],
  "plugins": ["pdf-tools"],
  "mcp_servers": ["docs"],
  "skills": ["release-notes"],
  "context": {"compact_at": 0.7, "keep_recent_messages": 6},
  "env": {"PDF_CACHE_DIR": "${HOME}/.cache/pdf-tools"}
}
```

选择字段有一个重要区别：**字段省略/null = 正常发现全部；`[]` = 明确一个都不要；
`["x"]` = 只要这些**。所以同一个内核可以装配完整 coding agent、只有 shell 的运维
agent，或者完全不暴露工具的内容 agent。`tools` 在插件和 MCP 都注册完之后最后应用，
因此一个白名单可以同时引用内置工具、插件工具和 `mcp__server__tool`；引用不存在的工具
会启动失败，而不是静默少一个能力。

profile 不绕过信任和权限：项目 profile 只有在项目已被持久信任（或
`trust_project: true`）时才可读取；首次交互信任判定发生在模型装配之后，所以先信任项目、
下一次再选它的 profile；完整信任判定之后还会再次检查，扩展否决项目时就中止，不装配
项目选中的插件/MCP/Skill/Prompt。显式路径 `-profile ./x.json` 是用户自己的选择，不受此限制。
切换 provider 时，`OPENAI_*` / `ANTHROPIC_*` 的 key 和 base URL 按最终 provider 解析，
不会把 profile 应用前的旧 provider 凭据带过去；config 里显式写的值和 CLI 参数仍然优先。
`/profile` 查看当前装配，`/plugins` 查看插件来源、版本、加载和进程监督状态，RPC 提供
`get_profile` / `get_plugins`。完整 schema、插件清单和能力边界见
[docs/agent-profiles.md](agent-profiles.md)。


> 迁移自根 `README.md`「插件 registry、签名与托管安装（[plugins/](../plugins/)、[docs/agent-profiles.md](agent-profiles.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 插件 registry、签名与托管安装（[plugins/](../plugins/)、[docs/agent-profiles.md](agent-profiles.md)）

手工把目录放进 `~/.harness/extensions` 只是开发方式；可分发插件走 registry。registry
是严格 JSON，列出版本、`.tar.gz` artifact 的 SHA-256 和依赖约束。安装器用 semver
约束解析完整依赖图（必要时回溯），在替换任何目录之前完成下载、摘要校验、安全解包、
manifest 身份校验和整棵树摘要计算。`~/.harness/plugins/<name>` 是托管目录，
`plugins.lock.json` 记录版本、artifact/树摘要、来源、publisher、签名 key ID 和依赖。

发布者可给 registry 增加 `publisher` 和 Ed25519 `signature`。签名覆盖去掉
`signature` 后的规范化 JSON，并带固定协议域；插件元数据、artifact URL 和 artifact
SHA-256 都在签名范围内，所以信任一个 publisher 不会只保护一半分发链。公钥信任根
默认在 `~/.harness/plugin_publishers.json`，也可用 `HARNESS_PLUGIN_TRUST_FILE`
指定：

```bash
go run ./cmd/plugin-registry-sign -generate-key \
  -private-key-out publisher.pem \
  -public-key-out publisher.pub

go run ./cmd/plugin-registry-sign \
  -index ./registry.json \
  -publisher acme \
  -key publisher.pem \
  -out ./registry.signed.json

./bin/harness -plugin-trust acme=publisher.pub
./bin/harness -plugin-trust-list
./bin/harness -plugin-untrust acme

./bin/harness \
  -plugin-index https://plugins.example.com/index.json \
  -plugin-install pdf-tools@^1.2.0
./bin/harness -plugin-list
./bin/harness -plugin-verify
./bin/harness -plugin-remove pdf-tools
```

密钥生成不会覆盖已有文件，私钥权限为 `0600`。如果改用 OpenSSL，需要 OpenSSL 3；
macOS 自带的部分 LibreSSL 版本不支持 Ed25519。也可以把 `publisher.pub` 的 PEM
内容作为公钥输入，签名工具和信任命令都只接受 Ed25519。

`-plugin-verify` 会重算每个目录树的摘要、检查锁定的依赖版本，并报告 lockfile 之外的
手工托管插件目录。卸载会拒绝删除仍被其他托管插件依赖的包。归档拒绝绝对路径、`..`、
链接、设备文件、重复路径和超限内容；远程 registry 只接受 HTTPS，明文 HTTP 仅允许
loopback 开发服务器。远程 registry 默认必须带受信任的 publisher 签名；只有显式传
`-plugin-allow-unsigned` 才允许降级并打印警告。本地 registry 可以继续不签名，方便
离线开发；签名 registry 如果 key 不在信任根里仍会被拒绝。`-plugin-list` 显示
publisher，未签名安装显示 `unsigned`。

lockfile schema 2 会保存安装时的 `publisher` / `signer_key_id`；旧 schema 1 仍可
读取，并在下一次写入时升级。lockfile 本身没有签名，不是不可篡改的安装历史。Ed25519
签名认证的是 registry 元数据和 artifact 摘要，不是运行时沙箱；密钥吊销、过期、
anti-rollback/freshness、自动更新和回滚通道仍是后续工作。
