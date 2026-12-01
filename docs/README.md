# 文档索引

`docs/` 下 55 份文档的入口（本页不计入那 55 份）。按「我正在做什么」找，而不是按文件名找：

- **想跑起来 / 想用一个能力** → 使用
- **想加工具、加插件、加 pack** → 扩展
- **想把它当服务跑、想看遥测、想上别的平台** → 运维
- **想知道出网、密钥、供应链怎么管** → 安全
- **想知道改动有没有变好、哪些结论真跑过** → 评测
- **想读为什么要这么做** → 规划与路线图

根目录 [README.md](../README.md) 是项目总览与架构地图；本页只做索引。

## 使用

### 核心循环与上下文

| 文档 | 一句话说明 |
|---|---|
| [quickstart.md](quickstart.md) | 快速开始与 CLI 全量命令：模型与网关、one-shot、图片、JSON、RPC、profile、pack、插件、会话、评测、录制回放。 |
| [architecture.md](architecture.md) | 架构与 pi 的对照：模块对应表 + 11 条刻意的设计差异（裁决方式、进程扩展、反向通道、工具并行默认值……）。 |
| [agent-profiles.md](agent-profiles.md) | 怎么选、怎么写一个 profile：模型、提示词、工具面、插件、MCP、Skills、压缩、守卫、路由一次配好；后半篇是插件 manifest v1 与注册表安装。 |
| [context-governance.md](context-governance.md) | `contextmgr`：一次请求塞不进模型窗口时，按什么顺序裁剪而不切断工具调用与结果的配对。 |
| [tool-contracts.md](tool-contracts.md) | 工具契约：参数校验（零依赖 JSON Schema 子集）、超时、结果上限、失败信息怎么交回模型。 |
| [structured-output.md](structured-output.md) | 结构化输出：`ResponseSchema` 走原生约束或提示词回退，解析与校验始终在本地，失败还有一次定向修复。 |
| [guard.md](guard.md) | 运行守卫：重复调用与无进展检测，先提醒换策略、无效则停，并记录真实停止原因。 |
| [verification.md](verification.md) | 验证闭环：agent 准备收尾前由 harness 自己跑项目检查，失败把有界输出交回模型继续修。 |
| [prompt-cache.md](prompt-cache.md) | Prompt 缓存：前缀怎么排、Anthropic 与 OpenAI 兼容协议各自怎么命中、命中率怎么报。 |
| [routing.md](routing.md) | 模型路由与降级：主模型失败换谁、后台活（压缩/judge）走哪个便宜模型、费用上限怎么设。 |
| [agent-loop.md](agent-loop.md) | 一次 Run ≠ 一次补全：请求重试、工具级重试、运行级 token 预算闸门、排队输入，以及为什么 `agent_end` 不是空闲信号。 |
| [sessions.md](sessions.md) | 会话树：`/tree` `/fork` `/clone` 的语义、`leaf_pointer` 与 v1 → v2 迁移，离开的分支仍留在同一个会话文件里。 |
| [configuration.md](configuration.md) | `~/.harness/config.json` 的全部字段（默认值、含义、指向专题文档）、优先级与环境变量。 |

### 工具与能力

| 文档 | 一句话说明 |
|---|---|
| [environment.md](environment.md) | 环境探测：OS、shell、容器、CI、git、生态、工具、代理、沙箱，一份报告五处消费。 |
| [executor.md](executor.md) | 执行器：默认本地，选 Docker 后 `bash`/`read`/`write`/`edit` 都在只挂工作区的容器里跑。 |
| [ssh-executor.md](ssh-executor.md) | SSH 执行器：同步 → 在远端干活 → 同步回来，复用系统 `ssh`/`rsync`，远端不装守护进程。 |
| [processes.md](processes.md) | 后台进程：开发服务器、`watch`、长构建交给 `process` 工具，跨工具调用继续跑、输出进日志。 |
| [web.md](web.md) | `webfetch`/`websearch`：配置、私网与 SSRF 边界、搜索结果与页面内容一律当作不可信数据。 |
| [documents.md](documents.md) | 文档工具：PDF 与 Office 的抽取与渲染，PDF 工具怎么装，页数与体积上限。 |
| [code-intelligence.md](code-intelligence.md) | 编码智能三件套：`repo_map` 看结构、`grep` 按名字定位、补丁一次可校验地改完。 |
| [memory.md](memory.md) | 记忆 v1：跨会话耐久笔记，按提示召回、run 结束自动抽取，存本机 JSONL。 |
| [knowledge.md](knowledge.md) | 知识库 v1：用户主动摄入文件/目录/网页，`knowledge_search` 返回带路径与行号的原文摘录。 |
| [git-checkpoints.md](git-checkpoints.md) | 内置 Git 与工作区检查点：在 worktree 内让「每一步可退回」成为运行时契约（`/undo`），以及它明确不覆盖什么。 |
| [builtin-tools.md](builtin-tools.md) | 内置工具的参数表、工具渲染器（`RenderCall`/`RenderResult` + 解析器链），以及 REPL 的 `!` / `!!` 快捷。 |
| [prompts-and-skills.md](prompts-and-skills.md) | 三种「不改代码就能改行为」的数据：markdown 模板变斜杠命令、`AGENTS.md`/`SYSTEM.md`、`SKILL.md` 的渐进披露与发现顺序。 |

### 编排

| 文档 | 一句话说明 |
|---|---|
| [workflow.md](workflow.md) | 工作流引擎：DAG + 审批门，每次状态迁移先落盘，死掉的运行从最后一个完成的步骤续上。 |
| [subagents.md](subagents.md) | 委派子代理（`orchestrator`）：隔离了哪些东西、隔离模式、生命周期与上限、权限、Git 检查点。 |

## 扩展

| 文档 | 一句话说明 |
|---|---|
| [declarative-tools.md](declarative-tools.md) | 声明式工具 `toolspec`：一个 JSON 清单换一个工具，加能力的边际成本从「一个程序」降到「一个文件」。 |
| [self-authoring.md](self-authoring.md) | `tool_forge`：模型自己写工具，并且必须自己证明它能用（三段闭环，第三段是硬条件）。 |
| [plugin-toolchain.md](plugin-toolchain.md) | `harness plugin`：脚手架、打包、安装，写进程扩展不用从协议读起。 |
| [packs.md](packs.md) | Domain packs：一个声明式包（profile + skills + 提示词 + 权限 + 插件/MCP 选择 + 评测套件），加载即装配。 |
| [extensions.md](extensions.md) | 扩展开发全景：事件（hooks）一览、可整体替换的内核层、进程扩展 JSON-RPC 协议、反向通道 `event.consult`、热重载。 |

## 运维

| 文档 | 一句话说明 |
|---|---|
| [serve.md](serve.md) | `harness serve`：零依赖 HTTP 服务，发起运行、跟事件流、代答审批、取回结果；鉴权与运行生命周期。 |
| [mcp-serve.md](mcp-serve.md) | `harness mcp-serve`：反过来当 MCP server，把已有工具暴露给编辑器、桌面客户端或另一个 agent。 |
| [observability.md](observability.md) | 可观测与审计：遥测两套词汇（harness 自有 + OTel GenAI）、只增不丢的审计日志、轨迹查看器。 |
| [portability.md](portability.md) | 可移植性：Windows 与「不是这台机器」的假设怎么收敛到少数入口，以及哪些平台差异没验证。 |
| [rpc.md](rpc.md) | RPC 模式：把 harness 当长驻子进程驱动——JSONL 分帧、响应与事件共用一条流、命令清单、关 stdin 即有序关机。 |
| [json-output.md](json-output.md) | `--mode json`：整次运行的 JSONL 事件流，会话头 / 增量 / `agent_settled` 各自的含义。 |
| [mcp.md](mcp.md) | MCP 客户端接入：`mcp.json`、stdio 与 streamable HTTP、`mcp__server__tool` 命名、resources 三件套。 |
| [telemetry.md](telemetry.md) | 遥测契约（`pi.harness.*` 词汇表与隐私策略）与两个后端：OTLP/HTTP、Prometheus remote write。 |
| [testing.md](testing.md) | 测试与自检：`go test`/race/fuzz/bench、真实模型 e2e、CI 三个 job、`-eval` 与 `-doctor`。 |

## 安全

| 文档 | 一句话说明 |
|---|---|
| [security.md](security.md) | 三件会决定「这个 agent 到底能干什么」的配置：出网策略、密钥、供应链（SBOM、吊销与防回滚）。 |
| [trust.md](trust.md) | 项目信任：克隆下来的仓库自带扩展/插件/profile/MCP/权限/模板/skill，判定之前一个都不加载。 |
| [permissions.md](permissions.md) | 权限与沙箱：内置 deny 底线、规则来源顺序、allow/ask/deny、`permissions.json`、Seatbelt 与 Landlock。 |

## 评测

| 文档 | 一句话说明 |
|---|---|
| [eval.md](eval.md) | 评测运行器：用真实二进制跑任务集、程序化检查、JSON/Markdown 报表、录制与回放。 |
| [eval-matrix.md](eval-matrix.md) | 评测矩阵：把各 pack 的套件汇总成一份报表、一个 held-out 切分、一道能挡回归的门。 |
| [eval-baseline.md](eval-baseline.md) | 评测基线：已提交的范围与数字、为什么没有别的数字、有 key 的机器怎么出完整基线（数据文件 `eval-baseline.json`）。 |
| [bench-baseline.md](bench-baseline.md) | 性能基线：`scripts/bench.sh` 怎么跑、本机实测数字、还差什么。 |
| [ecosystem.md](ecosystem.md) | 生态两件事：多次评测汇总成榜单（pack index/search）、一次成功运行变成可审阅的 skill 草案。 |
| [verification-status.md](verification-status.md) | 验证状态总账：哪些结论真跑过、哪些需要外部环境、哪些明确不做；引用路线图结论时以此为准。 |


## 规划与路线图

> 这一组不是能力说明，是决策与执行记录。读「现在能干什么」看上面五组，读「为什么这么做、接下来做什么」看这里。

| 文档 | 一句话说明 |
|---|---|
| [universal-agent-foundation.md](universal-agent-foundation.md) | v0.1 蓝图：从「高质量 agent 框架」到「可度量、可扩展、可运营的万能底座」，P0–P2 的原始设计。 |
| [roadmap-v2.md](roadmap-v2.md) | v2 执行版计划：M1–M12 里程碑、依赖顺序、DoD，以及每条的验收命令。 |
| [roadmap-v3.md](roadmap-v3.md) | v3 后续计划：收口 → 实证 → 补缺 → 演进，按卡号拆的待办与背景。 |
| [roadmap-v3-execution.md](roadmap-v3-execution.md) | v3 的多智能体执行版：24 张卡拆成 4 个波次，写清依赖、隔离方式、验收命令与证据要求。 |
| [status-and-roadmap.md](status-and-roadmap.md) | 项目状态与 Roadmap：M1–M12 的落地与验证口径、已完成的深化项、明确不做的方向。 |

| [architecture-review.md](architecture-review.md) | 包边界审视：真实依赖图、逻辑环、小包合并候选、过胖文件与分层反转，附按优先级排序的建议（只出报告，不重构）。 |
| [versioning.md](versioning.md) | 版本策略：0.x 下 breaking 走 minor、breaking 判定表、版本号五处落点、发版流程与首版号建议。 |
| [design/self-improvement-loop.md](design/self-improvement-loop.md) | 设计（待拍板）：评测失败 → skill 草案 → 人工审 → 回归对比，人始终是闭环里的执行器。 |
| [design/plugin-load-parallel.md](design/plugin-load-parallel.md) | 设计（待拍板）：插件串行加载的并行化方案，先测量再决定，含 `ext.Extension` 接口变更的取舍。 |

| [coverage-baseline.md](coverage-baseline.md) | 覆盖率基线：56 个包的实测覆盖率（合计 71.1%）、低于 50% 的核心包与补测建议；`scripts/coverage.sh` 可重算。 |

## 维护这份索引

1. 新增一份 `docs/*.md`，就在对应分组里加一行；找不到组时先问「使用者拿它做什么」，别为一份文档新开一个分组。
2. 改文件名或挪目录后，跑一次链接检查：

   ```bash
   bash scripts/checklinks.sh
   ```

   它扫描根 `README.md` 与 `docs/**/*.md` 里的 `[text](target)`，只校验相对路径（跳过 `http(s)://`、`mailto:`、`#anchor`），`foo.md#section` 只校验 `foo.md` 存在，代码围栏与行内代码里的示例链接不参与检查。有失效时输出 `文件:行号: 目标` 并返回退出码 1。
3. 锚点（`#section`）**不校验**：改了标题就等于改了锚点，靠人看。表格里的链接是检查的，跨行折断的链接不是。
