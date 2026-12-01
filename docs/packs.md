# Domain packs

A pack is a declarative bundle for one kind of work: an agent profile,
skills, prompt templates, permission rules, plugin and MCP selections,
required tools, and an eval suite. A pack is data. Loading one changes
what the harness assembles for the run; it does not add a code path to
the agent loop, and it never installs a plugin or starts an MCP server
on its own.

The first-party packs live under [packs/](../packs/):

| Pack | Focus | Profile highlights |
| --- | --- | --- |
| `coding` | Repository work | Search, patch, git, automatic verification |
| `research` | Source-driven briefs | Local notes, web fetch/search, knowledge |
| `ops` | Service diagnosis | Shell, logs, background processes, read-only allow rules |
| `data` | Local datasets | Shell, files, rerunnable summaries |
| `docs` | Documentation | Sources, PDF/Office extraction, web, editing |

## Layout

```text
my-pack/
  pack.json
  profiles/<name>.json      # one file per profile named in pack.json
  skills/<name>/SKILL.md    # or any layout skills.LoadFromDirs accepts
  prompts/<name>.md         # frontmatter: description, argument-hint
  permissions.json          # optional
  evals/<task>/task.json    # optional
```

`harness pack init -name my-pack ./my-pack` scaffolds this layout. The
`-name` flag must come before the directory.

## `pack.json`

```json
{
  "schema_version": 1,
  "name": "research",
  "version": "0.1.0",
  "domain": "research",
  "description": "Read local sources and the public web, then write a sourced brief.",
  "profiles": ["research"],
  "plugins": [],
  "mcp_servers": [],
  "skills": ["research"],
  "prompts": ["research"],
  "permissions": "permissions.json",
  "evals": "evals",
  "requires": {
    "binaries": ["rg"],
    "env": ["BRAVE_API_KEY"]
  }
}
```

| Field | Meaning |
| --- | --- |
| `schema_version` | Must be `1`. |
| `name` | Lowercase pack name; also the install directory name. |
| `version` | Semver, the same parser the plugin registry uses. |
| `domain` | Lowercase domain label. |
| `profiles` | Profile files under `profiles/`; at least one. |
| `plugins` | Process-plugin allowlist by manifest name. Nothing is installed. |
| `mcp_servers` | MCP server allowlist. They must already be configured. |
| `skills` | Skill names available in this pack. |
| `prompts` | Prompt-template names available in this pack. |
| `permissions` | Optional permission file, relative to the pack root. |
| `evals` | Optional eval suite directory, relative to the pack root. |
| `requires` | Binaries and environment variables the pack expects. |

Validation is strict: unknown fields, absolute or escaping paths,
duplicate names, a profile whose file name and `name` disagree, and a
missing skill, prompt, permission file or eval task are all errors.
`harness pack validate ./my-pack` reports the first one.

## Commands

```bash
# Scaffold and check a pack
harness pack init -name my-pack ./my-pack
harness pack validate ./my-pack

# Install a local directory into ~/.harness/packs/<name>
harness pack install ./packs/coding
harness pack list
harness pack remove coding

# Install from a signed registry (same index format and publisher keys
# as managed plugins)
harness pack install -index https://plugins.example.com/index.json coding@^0.1.0
harness pack install -index ./dev-index.json -allow-unsigned coding
```

Flags must precede the positional argument, as with the rest of the
CLI. A selector that contains a path separator, starts with `.` or `~`,
or ends in `pack.json` is treated as a directory; a bare name is looked
up in the installed root.

Installs are managed: the pack is copied into
`~/.harness/packs/<name>/`, the old tree is backed up until the new one
is in place, and `packs.lock.json` records the version, tree digest,
source and, for remote installs, the publisher key and artifact hash. A
pack cannot declare dependencies: the registry resolver must return
exactly the requested artifact, so an index entry with dependencies is
rejected instead of partially installed. Remote archives use the plugin
registry signature and publisher trust store.

## Activation

```bash
harness -pack coding                 # installed by name
harness -pack ./packs/coding         # a pack under development
HARNESS_PACK=research harness -rpc   # default for embedding or CI
```

The pack supplies the profile:

- `-profile` (or `HARNESS_PROFILE`) naming one of the pack's profiles
  wins.
- Without `-profile`, the pack profile with the same name as the pack
  is used, or its only profile. A pack with several unrelated profiles
  requires an explicit choice.
- A selector that is not a pack profile falls through to the normal
  user/project profile lookup, so `-pack` does not block using another
  environment.

Once the profile is resolved, the pack layers its manifest on top:

- `skills` and `prompts` are unioned with the profile's selections, and
  the pack's `skills/` and `prompts/` directories are appended to the
  discovery paths.
- `plugins` and `mcp_servers` are unioned the same way.
- A `nil` selection means "use discovery"; an explicit empty list means
  "none", and a pack does not turn an explicit empty list back into a
  selection.
- Pack permission rules are inserted after the user's and the project's
  rules but before the built-in defaults. They are marked as session
  state and are never written back to a permission file.

Plugin manifests and MCP servers named by a pack still go through the
normal discovery, trust, sandbox and launch paths. Activation does not
loosen permissions or install anything.

Missing requirements are a warning at run time:

```text
[warn] pack research: missing environment: BRAVE_API_KEY
```

## Health and evals

`harness doctor` checks every installed pack against its lockfile:
missing directories, manifest changes, version mismatches and tree
digest drift fail; an unrecorded directory and a missing environment
variable warn; a missing required binary fails.

A pack can ship a suite that runs with the pack active:

```bash
harness pack eval ./packs/coding
harness pack eval -report /tmp/coding.json -filter smoke coding
```

Each child run receives `-pack <absolute pack dir>`. The eval harness
still isolates configuration by default, and permission calls that need
confirmation are denied without an interactive user, so smoke tasks
should be answerable with allow rules only. Use `-verify` to enable
auto-detected project checks in the child.

## Writing a pack

1. Start from `harness pack init`; keep the name lowercase and stable.
2. Put the environment in `profiles/<name>.json`, the same schema as a
   normal [agent profile](agent-profiles.md).
3. Add only the skills and prompts this domain needs. A skill's
   `description` is the trigger; the model decides when to read it.
4. Add permission rules only for what the domain genuinely needs, and
   prefer `allow` for read-only commands. Anything that writes should
   stay `ask`.
5. Declare real requirements, then run `harness pack validate` and
   `harness pack eval`.

No core code changes are needed to add a pack. That is the acceptance
test for this layer: a new domain is a directory plus a suite.

## Boundaries

Not implemented in v1:

- A marketplace UI or automatic discovery of remote packs.
- Cross-pack dependencies or several installed versions side by side.
- Bundled MCP server definitions; a pack references servers that must
  already exist in the user or project MCP configuration.
- Automatic plugin installs, or automatic permission loosening.
- A pack-specific signature format; packs reuse the plugin registry's.

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「领域 Pack：一个目录装好一套工作环境（[packs/](../packs/)、[docs/packs.md](packs.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 领域 Pack：一个目录装好一套工作环境（[packs/](../packs/)、[docs/packs.md](packs.md)）

领域 Pack 把「某一类工作需要的 profile、skills、prompt 模板、权限规则、
插件/MCP 选择和评测套件」收进一个目录。换领域不用改代码，也不用每次重复
`-profile`、`-skill` 之类的参数：

```bash
harness pack install ./packs/coding   # 复制到 ~/.harness/packs/coding，写 lockfile
harness -pack coding                  # 加载 pack 的 profile、skills、prompts 和权限
harness pack eval coding              # 用 pack 自己的 smoke eval 验证环境
harness doctor                        # 检查已安装 pack 的锁、摘要、版本和依赖
```

- **只叠加、不夺权**：pack 的选择与 profile 取并集，`nil` 仍是“自动发现”，
  显式空列表仍是“全不要”；pack 的权限规则插在用户/项目规则之后、内置默认
  之前，且不会写回权限文件。插件与 MCP 仍走原来的信任和启动路径。
- **安装有完整性校验**：本地安装是校验后复制，远程安装复用插件的签名 registry
  和发布者密钥；`packs.lock.json` 记录版本与目录树摘要，手动改动会被 doctor
  和 `pack list` 发现。
- **评测跟着 pack 走**：`pack eval` 给每个子运行加 `-pack <目录>`，因此在隔离
  配置下跑的也是这份 pack，而不是当前 shell 里临时拼的环境。
- **首批五个包**：`coding`、`research`、`ops`、`data`、`docs`，每个都带 profile、
  一个 skill、一个 prompt、真实依赖声明和一个 smoke 任务。

pack 与 profile 的分工见 [docs/packs.md](packs.md)；profile 字段本身见
[docs/agent-profiles.md](agent-profiles.md)。
