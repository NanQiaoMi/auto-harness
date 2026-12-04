# 自编写与自验证：模型自己造工具，并且自己证明它能用

一个没有对应工具的能力，模型只能退回 `bash` 拼命令行：参数要自己转义、退出码要自己
解释、输出要自己截断，每次都要重来一遍。声明式工具（[declarative-tools.md](declarative-tools.md)）
把这件事降到一个 JSON 文件——但「文件写了」不等于「工具能用」。

`tool_forge` 给模型的是三段闭环，第三段有一个硬条件：

```text
new（写清单） → test（跑 cases） → install（原子换入，失败回滚）
                    ↑                    │
                    └── 不过就重写 ←──────┘
```

**没有通过 cases 的清单装不上。** 这条约束是 M3 的全部意义：把「完成」从模型的声明
变成可复现的证据。

## 模型看到的工具

```json
{"action": "new", "name": "json_keys", "description": "List the top-level keys of a JSON file.",
 "command": ["jq", "-r", "keys_unsorted[]", "{path}"],
 "parameters": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]},
 "read_only": true,
 "cases": [{"name": "smoke", "args": {"path": "go.mod"}, "expect_exit": 0}]}
```

| action | 作用 | 权限 |
|---|---|---|
| `list` | 列出已装工具与草稿 | 内置 allow |
| `new` | 校验并写草稿 | ask |
| `test` | 跑 `cases`，逐条给结果 | ask |
| `install` | 先测再原子换入；本次运行立即可调用 | ask |
| `remove` | 删除已装工具（草稿保留） | ask |

`test` 与 `install` 会**真的执行**清单里的程序，所以默认要问用户——它和 `bash` 同级，
而且它绕过了 bash 的 OS 沙箱（执行器直接 argv 调用），这一点写在
[declarative-tools.md](declarative-tools.md) 的已知边界里。

## 安装到底做了什么

`toolsmith.Manager.Install`：

1. **校验清单**（结构、占位符声明、必填参数是否真的出现在 command 里）。
2. **必须有 cases**，否则返回 `ErrNoCases`——没有证据的安装不是安装。
3. **跑全部 cases**，任一条失败就拒绝，磁盘上什么都不动。
4. **写暂存目录** `.stage-<name>-<时间戳>/tool.json`（0600 的原子写：临时文件 + rename）。
5. **回读暂存清单**：装进去的东西必须能被重新解析出来；解析不了就中止。
6. **换入**：旧版本先 rename 成 `.backup-<name>-<时间戳>`，暂存目录 rename 成正式目录；
   第二步失败就把备份 rename 回去。
7. 成功后删除备份，安装根目录里不留 `.stage-` / `.backup-`（`List` 也会跳过点开头的目录）。

失败路径和成功路径一样有测试：`TestInstallKeepsTheOldVersionOnFailure` 装一版好的，再
装一版 cases 失败的，断言旧版本还在、描述没变。

## 安装之后

- **磁盘**：`~/.harness/tools/<name>/tool.json`。下一次 `runtime.Build` 的声明式工具
  发现流程会装载它（同一个目录，同一套 trust 规则：用户目录永远加载，项目目录要信任）。
- **本次运行**：`install` 成功后回调把工具 `Register` 进当前 registry（同名则 `Replace`），
  所以模型装完**马上**就能调用，不必重启。
- **子代理**：`tool_forge` 在子代理的 registry 里被移除——两个子代理同时往同一个用户目录
  写会互相踩，而安装是全局动作，属于父代理。

## 提示词

`tools.ToolForgePromptRules` 是静态文本，只在 `tool_forge` 处于活跃集时追加到系统提示词
（`agent` 按活跃工具追加，与 web/memory/todo 同一机制），所以：

- 不给这个工具的场景（子代理、窄 profile）不会看到造工具的说明；
- 文本是常量，不会移动 prompt-cache 前缀。

## 权限与安全边界

| 风险 | 处置 |
|------|------|
| 模型写一个 `sh -c "…"` 的清单 | 格式本身是 argv 数组；`sh -c` 仍要显式写在 `command[0]`，并且被 ask 挡住 |
| 清单偷读没声明的输入 | 占位符必须声明，否则加载失败 |
| 坏清单污染目录 | 先写草稿目录，`install` 才进扫描目录；校验不过连草稿都不写 |
| 更新把好工具弄坏 | 先测后换；换入失败回滚备份 |
| 装完的工具绕过沙箱 | 默认 ask；文档明说；需要强隔离的场景写进程插件（可用 `-sandbox-plugins`） |

## 从评测失败到 skill 草案

`tool_forge` 是模型在会话里造工具；另一条路是从**评测失败**里提炼 skill，由人把关：

```bash
harness eval matrix -root packs -report out/before.json      # 失败轨迹自动存到 out/traces/
harness skill draft --from-report out/before.json --failed   # 每个失败任务一份草案
# 人审 docs/skill-drafts/<slug>/SKILL.md，有用的手动搬进 skill 目录，然后复测：
harness eval compare out/before.json out/after.json --per-task --gate
```

草案永远不会自动安装，守卫拒绝写进任何 skill 目录。目录约定与审草案的要点见
[skill-drafts/README.md](skill-drafts/README.md)。

## 已知边界

- **不打包程序**：清单只是引用一个 argv（PATH 上的程序或绝对路径）。要随包分发脚本，
  用进程插件或 `plugin.json` 的目录语义。
- **草稿不会自动清理**：`~/.harness/tool-candidates/` 会累积，`list` 会显示它们；删目录
  就是删除。
- **同名覆盖不留历史**：换入成功即删备份，没有「回退到上一版」的命令（磁盘上的
  旧文件只在失败窗口内存在）。
- **cases 的环境就是清单所在目录**：`install` 用执行器默认工作区（本地执行器 = 会话工作
  区），自测的 `path` 参数应给相对工作区的路径，或先 `new` 出来再用 `test` 反复调。

## 测试

```bash
go test ./toolforge/...     # new→test→install→list→remove 全链路、失败拒绝、无 cases 拒绝
go test ./toolsmith/...     # 原子换入、失败回滚、草稿校验、broken 安装可见、路径越界拒绝
go test ./perm/ -run Forge  # list 放行，其余 ask
go test ./runtime/ -run Forge   # 装配后 registry 里确实有 tool_forge
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「自编写与自验证：模型自己造工具并证明它能用（[toolforge/](../toolforge/)、[toolsmith/](../toolsmith/)、[docs/self-authoring.md](self-authoring.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 自编写与自验证：模型自己造工具并证明它能用（[toolforge/](../toolforge/)、[toolsmith/](../toolsmith/)、[docs/self-authoring.md](self-authoring.md)）

```json
{"action": "new", "name": "json_keys", "command": ["jq", "-r", "keys_unsorted[]", "{path}"],
 "parameters": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]},
 "cases": [{"name": "smoke", "args": {"path": "go.mod"}, "expect_exit": 0}]}
```

`tool_forge` 把「造工具」做成三段闭环：`new` 写草稿 → `test` 跑 `cases` → `install`
原子换入。硬条件是**没通过 cases 的清单装不上**——把「完成」从模型的声明变成可复现的
证据。`install` 先写 `.stage-` 暂存目录、回读校验、再把旧版本 rename 成 `.backup-`、
换入失败就回滚，所以一次坏更新不会带走能用的工具；成功后回调把工具注册进当前 registry，
模型装完**马上**能调用。

`list` 内置放行，`new`/`test`/`install`/`remove` 默认 ask（它会执行模型刚写的程序，且
不经过 bash 的 OS 沙箱）；子代理里该工具被移除，避免并发写同一个用户目录。细节与失败
路径见 [docs/self-authoring.md](self-authoring.md)。
