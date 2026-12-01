# auto-harness

以 [pi](https://github.com/earendil-works/pi)（badlogic 的 "minimal, extensible agent harness"）为设计蓝本，用 Go 实现的基础 agent harness 框架。

**设计哲学（继承 pi）**：极简内核 + 一切皆扩展。核心只做一件事——把 LLM 补全、工具执行和事件通知跑成一个循环；其余所有能力（UI、统计、压缩、权限……）都通过扩展挂在事件总线上。

> 本页只留六件事：定位、安装、5 分钟上手、架构图、能力清单、文档索引。每个能力的完整说明、配置全表、扩展协议、评测与故障排查都在 `docs/` 下，入口是 **[docs/README.md](docs/README.md)**（按「我正在做什么」分组，不按文件名）。

## 安装

需要 Go 工具链，版本以 [go.mod](go.mod) 为准（当前 `go 1.26.7`）；`go.mod` 里没有任何 `require`，构建不需要下载第三方依赖。

```bash
go build -o bin/harness ./cmd/harness     # 产出 ./bin/harness
go install ./cmd/harness                  # 或装进 GOPATH/bin
```

零依赖不是巧合：protobuf 与 snappy 都是手写编码器，上游实现只作为测试里的 oracle，见 [docs/telemetry.md](docs/telemetry.md)。

## 5 分钟上手

```bash
# 1. 设置 key（二选一，provider 由模型名推断）
export ANTHROPIC_API_KEY=sk-ant-...        # claude-* 模型
export OPENAI_API_KEY=sk-...               # 其他模型（可配合 OPENAI_BASE_URL）

# 2. 交互式 REPL / 一次性提问
./bin/harness
./bin/harness -print "解释一下这个项目的结构"

# 3. 指定模型，或走 OpenAI 兼容网关（DeepSeek/Moonshot/vLLM/…）
./bin/harness -model claude-opus-5-5
./bin/harness -model deepseek-chat -base-url https://api.deepseek.com/v1

# 4. 自检这台机器能不能跑，然后挑一个领域包
./bin/harness -doctor
./bin/harness -pack coding
```

REPL 内置命令：`/help` `/tools` `/profile` `/plugins` `/model <id>` `/models` `/sessions` `/context` `/compact` `/checkpoints` `/rewind` `/undo` `/quiet` `/extensions` `/reload` `/tree` `/fork` `/clone` `/mcp` `/telemetry` `/prompts` `/skills` `/exit`。

`.harness/prompts/` 里的模板和 skill 也注册成斜杠命令，和上面这些并列出现在 `/help` 里。

REPL 里以 `!` 开头的行是 shell 快捷：`!cmd` 跑命令并把结果放进对话，`!!cmd` 只给你看、模型看不到。

其余命令与模式（图片输入、JSON 事件流、RPC、profile、pack、插件管理、会话管理、评测、录制/回放、沙箱开关……）逐条列在 **[docs/quickstart.md](docs/quickstart.md)**；配置字段见 [docs/configuration.md](docs/configuration.md)。

## 架构总览

```
cmd/harness/          CLI 入口（REPL + one-shot + RPC + JSON/eval + env/tool/pack 子命令），只解析参数并驱动 Runtime
runtime/              统一装配：config / provider / profile / session / tools / extensions / MCP / 权限 / agent
  runtime.go            Build / Start / Close，CLI、RPC、JSON、eval 共用同一套装配
  guard.go              运行守卫的生产默认值：默认开启、配置校验、与 profile 覆盖
  commands.go           内置斜杠命令（REPL 与 RPC 共用）与内容命令安装
tui/                  差分渲染终端 UI（对齐 pi-tui）                    ← pi-tui
  diff.go               帧差分：只重写变化的行
  components.go         Component 体系（Text/Container/VStack/HStack）+ 样式 + 宽度计算
  screen.go             屏幕抽象：主屏/备用屏、同步输出、渲染循环
  transcript.go         Transcript（对话滚动区）+ Editor（输入行）
agent/                核心 agent 循环（turn loop + 工具执行 + 全程事件）   ← pi-agent-core
  agent.go              Run / 队列 / settle 边界 / 工具循环 / StopReason
  guard.go              运行守卫：重复调用 + 无进展检测，提醒或终止
  retry.go              重试：错误分类 + 指数退避（模型请求与工具调用共用）
  toolresult.go         工具结果收尾：上限截断、artifact 保存、耗时/截断指标
agentprofile/         Agent 环境描述：模型 / 提示词 / 工具 / 插件 / MCP / Skills / 压缩策略
verify/               验证闭环：跟踪修改 → 运行项目检查 → 失败反馈 → 有限次重试
  detect.go             生态探测（委托 envprobe）：Go / Node / Python / Rust / Makefile
  run.go                命令执行、超时/取消/沙箱、有界输出、失败与最终警告块
  verify.go             事件订阅、每轮状态、重试预算、无进展检测、verification 事件
  prompt.go             验证激活时追加的静态提示词规则
envprobe/             环境探测：OS/shell/容器/CI/git/生态/工具/代理/沙箱，一份报告五处消费
  envprobe.go           Probe + 可注入钩子（LookPath/Stat/ReadFile/Run/Getenv）+ 完整/快速两种探测
  tools.go              36 个已知工具的路径与版本探测（并发、有序、缺工具给安装提示）
  ecosystem.go          生态与测试命令检测（node 按 lockfile 选包管理器，Makefile 认 test 目标）
  report.go             Summary / PromptBlock（有界）/ JSON
llm/                  统一 LLM API：中立消息模型、流式事件、模型目录      ← pi-ai
  llm.go                Message / ToolCall / Provider / Stream 抽象
  openai.go             OpenAI 兼容协议（OpenAI/DeepSeek/Moonshot/Ollama/…）
  anthropic.go          Anthropic Messages API
  catalog.go            模型目录 + provider 推断/工厂
tools/                工具系统：JSON Schema 参数 + Execute + 活跃工具集   ← pi.registerTool
  bash.go / fs.go       内置工具：bash / read / write / edit
  process.go            后台进程：start / status / logs / stop / list
  web.go                Web 工具：webfetch / websearch，结果按不可信内容包裹
  memory.go             记忆工具：memory_search / memory_write / memory_forget
  knowledge.go          知识库工具：knowledge_search / knowledge_ingest / knowledge_list
  grep.go / repomap.go / patch.go  编码工具：grep / repo_map / apply_patch
  document.go           文档工具：PDF 文本/页面渲染 + DOCX/PPTX/XLSX 纯 Go 提取
  schema.go             零依赖 JSON Schema 子集校验（执行前、模型可读错误）
  limits.go             结果上限与 UTF-8 安全截断
  todo.go               计划/待办：会话快照 + 尾部状态块 + todo_update 事件
  render.go             工具渲染器契约：RenderCall / RenderResult + 解析器链
  builtin_renderers.go  内置工具的渲染器（read/write/edit/bash）
  diff.go               行级 diff（渲染器用来展示改动）
  mutation_queue.go     文件变更队列：同一文件的改动串行，不同文件并行
cmd/harness/plugin_cli.go   扩展工具链：plugin new/validate/test/list（三语言零依赖骨架 + 真实握手契约测试）
toolsmith/            安装器：先跑 cases 再原子换入，失败回滚（没有证据不许安装）
workflow/            工作流引擎：DAG（agent/命令/审批门）+ 原子持久化 + 失败恢复
  definition.go         定义解析与校验：依赖、环、种类、限额；稳定拓扑序
  engine.go             调度、重试、超时、取消、审批门、state.json/events.jsonl
  templates.go          三个内置模板（plan-execute-verify / fix-until-green / review-and-ship）
mcp/server.go         MCP 服务端：把白名单工具暴露给其它宿主（stdio，默认只读类）
skilldraft/          skill 草案：从成功运行的轨迹生成 SKILL.md（只写事实，不自动安装）
eval/board.go        榜单：多份矩阵报告排序（成功率优先、其次每次通过的成本）
eval/matrix.go       评测矩阵：多套件汇总报表 + held-out 切分 + 回归门
serve/                HTTP/SSE 服务：运行 → 事件流 → 审批 → 结果，零依赖 + 单页 Web 客户端
  serve.go              端点、Bearer、SSE 扇出、运行生命周期（服务持有，非请求持有）
  approval.go           审批队列：超时/停机/传输失败一律 fail-closed
  ui.go                 内嵌单页 UI（fetch 流式读 SSE，因为 EventSource 带不了 token）
  workflow.go           工作流端点：定义内联、复用运行的 SSE/abort/store、审批门走 /v1/approvals
  a2a.go                A2A 最小子集：能力卡 + message/send + tasks/get（任务即运行）
toolforge/            tool_forge：模型自己 new → test → install → 本次运行立即可调用
toolspec/             声明式工具：tool.json 换一个工具，零代码接入（参数 schema + argv 模板）
  toolspec.go           严格解析/校验 + 占位符替换（永不过 shell）+ text/lines/json 解析 + 自测用例
gitkit/               内置 Git 与逐步回退
  git.go                非交互 Git 执行、worktree 定位、环境隔离
  git_tool.go           模型直接调用的 git 工具（参数数组 + stdin）
  checkpoint.go         工作树 / 精确 index / HEAD / refs / stash 检查点
  checkpoint_tool.go    模型侧 checkpoint 工具（create / list / restore）
orchestrator/         委派子代理：并发、深度、超时、取消、持久化任务记录
ext/                  扩展系统：事件总线 + Extension API + 加载器         ← pi.ExtensionAPI
  ext.go                事件总线、Extension API（hooks / 工具 / 命令 / 渲染器）
  loader.go             Manager：加载、卸载、热重载  scope.go              注册作用域：记录扩展注册了什么，重载时自动撤销
  protocol.go           进程扩展的 JSON-RPC 协议（stdio）
  process.go            进程扩展客户端：握手、工具桥接、事件转发
  supervisor.go         进程级重启：生命周期上限、指数退避和健康状态
plugins/              目录插件：plugin.json、签名 registry、依赖解析、安全安装、锁文件校验、旧插件兼容
pack/                 领域 Pack：pack.json、校验、锁文件、本地/远程安装、profile/skills/prompts/权限叠加
packs/                首批领域包：coding / research / ops / data / docs（含 smoke eval）

envsubst/             严格 ${NAME} / ${NAME:-默认} 展开，未定义变量直接报错
shellext/             `!` shell 快捷：用户直接跑命令，不经过模型
  shellext.go           解析 `!` / `!!`、user_bash 事件、结果格式化
prompts/              Prompt 模板：markdown 文件变成斜杠命令
  templates.go          模板解析（frontmatter）、目录发现、注册表
  expand.go             参数替换（$1 / $@ / ${1:-默认} / 切片）+ shell 式切分
projcontext/          项目上下文文件：AGENTS.md（项目指示）+ SYSTEM.md（系统提示词）
  context.go            从工作目录向上查找、折叠进系统提示词
skills/               Skills（Agent Skills 标准）：模型按 description 自己决定加载哪个 SKILL.md
  skills.go             SKILL.md 解析、校验、目录发现、名字冲突
  prompt.go             系统提示词里的渐进披露（只放 name/description/location）
  registry.go           注册表 + /skill:name 命令展开
  dirs.go               发现位置（.harness/skills、.agents/skills、~/.agents/skills）
frontmatter/          markdown 的 YAML frontmatter 解析（零依赖，供 prompts/ 和 skills/ 共用）
  frontmatter.go        标量 / 块标量（| 与 >）、转义、错误处理
rpc/                 RPC 模式：harness 当长驻子进程，被别的程序用 JSON 驱动  ← pi rpc-mode
  protocol.go          JSONL 分帧：命令 / 响应 / 事件、LF-only 切分
  commands.go          命令名、参数结构、返回载荷
  server.go            服务器：分发命令、把事件总线转成事件流
jsonout/             JSON 输出模式：一次性运行的完整事件流（--mode json）
  jsonout.go           会话头 + 事件记录、事件转发、答案提取
session/              会话持久化（JSONL 会话树，可 resume/list/fork）  ← pi-durable
  session.go           会话文件读写、v1 → v2 迁移
  tree.go              会话树：entry / 分支 / 上下文构建
  fork.go              分叉与克隆（fork / clone / 分支摘要）
contextmgr/           上下文预算与自动压缩：估算 / 摘要 / 工件化 / 硬裁剪
  estimator.go         可替换的 token 估算器（默认保守启发式）
  summarizer.go        用当前模型生成“上下文胶囊”
  artifact.go          超大工具输出的内容寻址存储
  contextmgr.go        预算、分段摘要、递归合并与安全兜底
mcp/                  Model Context Protocol 客户端
  protocol.go          JSON-RPC 2.0 消息类型与工具命名规则
  transport.go         传输层：stdio 子进程 / streamable HTTP
  client.go            连接、握手（initialize）、工具发现与调用
  resources.go         resources/list、resources/read、资源工具的载荷
  manager.go           多 server 管理：工具桥接进 tools.Registry
  config.go            mcp.json 读取、合并与校验
perm/                权限层（内核无内置权限，作为扩展挂在 tool_call 上）
  perm.go              规则模型：工具/参数/路径匹配，allow/ask/deny 判定
  config.go            内置规则（deny 底线）、permissions.json 读取与合并
  guard.go             Guard：tool_call 钩子、审批器、统计
  input.go             共享输入流（REPL 与审批提示共用一个 reader）
sandbox/             跨平台进程沙箱（可插拔 Backend：macOS Seatbelt + Linux Landlock/seccomp）
executor/            执行后端：local / Docker（bind mount，路径 /workspace）/ SSH（rsync 同步到远端根）
  shell.go            平台 shell 解析：bash -c / cmd.exe /C / HARNESS_SHELL 覆盖
  capabilities.go       能力矩阵：shell/argv/文件/后台进程/网络，工具据此降级
  ssh.go                SSH 后端：push → 远端执行 → pull，逐参数引号 + 词法路径包含
web/                 Web 访问：抓取与 SSRF 防护、HTML→文本、搜索 provider（零依赖）
memory/              记忆：耐久笔记的 JSONL 存储、BM25 索引、召回与抽取
knowledge/           知识库：文档分块、JSONL 清单与分片、BM25 检索与摄入
textutil/            共享文本工具：分词（中英文/CJK）、token 估算
egress/              出网策略：域名 allow/deny（deny 优先），覆盖 webfetch 与知识库摄入
secret/              密钥：secret:// 引用（env/file/cmd/keychain）+ 解析值脱敏
audit/               审计日志：追加写 + 哈希链（permission/tool/plugin/trust/session），verify 指断裂点
traceview/           轨迹查看器：JSONL → 自包含 HTML（时间线 + 过滤 + 原始记录）
telemetry/           厂商中立遥测契约（对齐 pi-telemetry）               ← pi-telemetry
  telemetry.go         Context/Span/Metrics/Propagation/Store 接口 + Noop 实现
  metrics.go           counter / upDownCounter / histogram + 类型化绑定
  schema.go            schema 定义（span / event / metric / 属性类型）
  harness_schema.go    harness 自己的 `pi.harness.*` 词汇表
  memory.go            内存参考实现（记录 + 查询 trace/metric）
  exporter.go          JSONL 导出器（按 schema 脱敏）
telemetryext/        遥测采集扩展：把事件总线的流量变成 span
  collector.go         Collector：订阅事件，括号式地开/关 span
telemetrybackend/    遥测后端：把契约的数据发到真正的 collector
  backend.go           Backend 接口 + Resource/Scope/MetricPoint
  otlp.go              OTLP/JSON 编码（trace / metric / 属性 / 标识符）
  client.go            OTLP/HTTP 客户端：批量、重试、统计
  aggregator.go        指标聚合：计数器求和、直方图分桶
  exporter.go          导出器：span 批量队列 + 指标定时刷新
  prometheus.go        Prometheus 名字/标签翻译 + 直方图展开
  prometheus_backend.go Prometheus remote write 客户端（protobuf + snappy）
  prompb/              remote write 的 protobuf 编码/解码（零依赖）
  snappy/              snappy 块压缩/解压（零依赖，与参考实现逐字节一致）
config/               配置：默认值 < ~/.harness/config.json < 环境变量
```

上面这张图是分层与包职责的全部内容；与 pi 的模块对应关系、以及 11 条刻意的设计差异（裁决方式、进程扩展、反向通道、工具并行默认值……）见 **[docs/architecture.md](docs/architecture.md)**。

## 能力清单

每条一行，点最后一列看完整说明与已知边界。

| 能力 | 一句话 | 详见 |
|---|---|---|
| Agent 环境 profile | 模型、提示词、工具面、插件、MCP、Skills、压缩策略装进一份 JSON | [agent-profiles.md](docs/agent-profiles.md) |
| 上下文治理 | 预算、结果去重、增量摘要、工具调用不拆、大输出工件化、硬裁剪兜底 | [context-governance.md](docs/context-governance.md) |
| Agent 循环边界 | 请求重试、工具级重试、预算闸门、排队输入、`agent_settled` 才是空闲 | [agent-loop.md](docs/agent-loop.md) |
| 运行守卫 | 重复调用与无进展检测，先提醒换策略、无效则止损 | [guard.md](docs/guard.md) |
| Prompt 缓存 | 前缀布局与断点位置、Anthropic 显式 / OpenAI 自动、命中率报表 | [prompt-cache.md](docs/prompt-cache.md) |
| 模型路由与降级 | 主模型 + fallbacks + 后台 utility 模型 + 单次费用上限 | [routing.md](docs/routing.md) |
| 结构化输出 | `ResponseSchema` 走原生约束或提示词回退，解析校验始终在本地 | [structured-output.md](docs/structured-output.md) |
| 工具契约 | 参数校验、单次超时、结果上限、失败信息怎么交回模型 | [tool-contracts.md](docs/tool-contracts.md) |
| 内置工具 | bash / read / write / edit / grep / repo_map / apply_patch / document / git / checkpoint / agent 等 | [builtin-tools.md](docs/builtin-tools.md) |
| 声明式工具 | 一个 `tool.json` 换一个工具，argv 永不过 shell | [declarative-tools.md](docs/declarative-tools.md) |
| 自编写与自验证 | `tool_forge` new → test → install，没通过 cases 的清单装不上 | [self-authoring.md](docs/self-authoring.md) |
| 编码智能 | `repo_map` 看结构、`grep` 按名字定位、`apply_patch` 一次可校验地改完 | [code-intelligence.md](docs/code-intelligence.md) |
| Web 工具 | `webfetch` / `websearch`，内网与 SSRF 边界，结果按不可信内容包裹 | [web.md](docs/web.md) |
| 文档阅读 | PDF 文本/页面图像 + DOCX/PPTX/XLSX 纯 Go 提取 | [documents.md](docs/documents.md) |
| 后台进程 | 开发服务器与 watch，跨工具调用继续跑 | [processes.md](docs/processes.md) |
| 记忆 | 跨会话耐久笔记：BM25 召回 + 结束时自动抽取 | [memory.md](docs/memory.md) |
| 知识库 | 摄入文件/目录/网页，检索返回路径与行号 | [knowledge.md](docs/knowledge.md) |
| Prompt 模板、上下文、Skills | markdown 变斜杠命令；`AGENTS.md` / `SYSTEM.md`；`SKILL.md` 渐进披露 | [prompts-and-skills.md](docs/prompts-and-skills.md) |
| 会话树 | `/tree` `/fork` `/clone`，离开的分支仍留在会话文件里 | [sessions.md](docs/sessions.md) |
| 委派子代理 | `agent` 工具 + worktree 隔离 + 父上下文只收有界摘要 | [subagents.md](docs/subagents.md) |
| 工作流引擎 | DAG（agent / 命令 / 审批门）+ 原子持久化 + 失败恢复 | [workflow.md](docs/workflow.md) |
| 执行器 | 本地 / Docker（只挂工作区）/ SSH 三种后端 + 能力矩阵 | [executor.md](docs/executor.md) · [ssh-executor.md](docs/ssh-executor.md) |
| 权限与沙箱 | 权限守卫挂在 `tool_call`；macOS Seatbelt、Linux Landlock + seccomp | [permissions.md](docs/permissions.md) |
| 项目信任 | 项目级资源（扩展/插件/profile/MCP/权限/模板/skill）判定前一个都不加载 | [trust.md](docs/trust.md) |
| 出网、密钥、供应链 | 域名 allow/deny、`secret://` 引用与脱敏、SBOM 与签名 registry | [security.md](docs/security.md) |
| 可观测与审计 | 两套遥测词汇、哈希链审计日志、轨迹查看器 | [observability.md](docs/observability.md) |
| 遥测契约与后端 | `pi.harness.*` 词汇表 + OTLP/HTTP + Prometheus remote write | [telemetry.md](docs/telemetry.md) |
| MCP 客户端 | `mcp.json`、`mcp__server__tool` 命名、resources 三件套 | [mcp.md](docs/mcp.md) |
| MCP 服务端 | `mcp-serve` 把白名单工具借给编辑器或另一个 agent | [mcp-serve.md](docs/mcp-serve.md) |
| HTTP 服务与 A2A | `serve`：SSE 事件流、审批队列、单页 UI、A2A 最小子集 | [serve.md](docs/serve.md) |
| 扩展开发 | hooks 一览、可替换的内核层、进程扩展协议、`event.consult`、热重载 | [extensions.md](docs/extensions.md) |
| 插件工具链与分发 | 脚手架、registry、Ed25519 签名、托管安装、进程监督 | [plugin-toolchain.md](docs/plugin-toolchain.md) · [agent-profiles.md](docs/agent-profiles.md) |
| 领域 Pack | 一个目录装好 profile / skills / prompts / 权限 / 评测 | [packs.md](docs/packs.md) |
| 评测 | `-eval`、矩阵与回归门、held-out、录制回放、榜单与 skill 草案 | [eval.md](docs/eval.md) · [eval-matrix.md](docs/eval-matrix.md) · [ecosystem.md](docs/ecosystem.md) |
| 环境探测 | 一台机器一份答案，CLI / doctor / verify / pack / 提示词五处消费 | [environment.md](docs/environment.md) |
| 可移植性与基线 | Windows 与「不是这台机器」的假设、bench 基线 | [portability.md](docs/portability.md) · [bench-baseline.md](docs/bench-baseline.md) |
| RPC 与 JSON 模式 | 长驻子进程被别的程序驱动；一次性运行的完整事件流 | [rpc.md](docs/rpc.md) · [json-output.md](docs/json-output.md) |
| 配置 | 全部字段、优先级与环境变量 | [configuration.md](docs/configuration.md) |
| 测试与 CI | go test / race / fuzz / bench、真实模型 e2e、CI 三个 job、`-doctor` | [testing.md](docs/testing.md) |
| 状态与路线图 | 哪些真跑过、哪些需要外部环境、明确不做什么、下一步 | [status-and-roadmap.md](docs/status-and-roadmap.md) · [verification-status.md](docs/verification-status.md) |

## 文档索引

- **[docs/README.md](docs/README.md)** —— 55 份文档的总索引，按「使用 / 扩展 / 运维 / 安全 / 评测 / 规划」六组编排。
- 想先跑起来：[docs/quickstart.md](docs/quickstart.md) · 想改配置：[docs/configuration.md](docs/configuration.md)
- 想加工具、加插件、加 pack：[docs/declarative-tools.md](docs/declarative-tools.md) · [docs/extensions.md](docs/extensions.md) · [docs/packs.md](docs/packs.md)
- 想上生产（服务、遥测、平台）：[docs/serve.md](docs/serve.md) · [docs/telemetry.md](docs/telemetry.md) · [docs/portability.md](docs/portability.md)
- 想知道边界与结论：[docs/security.md](docs/security.md) · [docs/verification-status.md](docs/verification-status.md)
- 想读「为什么这么做」：[docs/architecture.md](docs/architecture.md) · [docs/universal-agent-foundation.md](docs/universal-agent-foundation.md) · [docs/roadmap-v3.md](docs/roadmap-v3.md)
- 中文长文都在 `docs/`；代码各包的职责见上面那张架构图。

## 贡献

- 本地门禁：`go vet ./...` 与 `go test ./...`（可选 `go test -race ./...`），命令与 CI 口径见 [docs/testing.md](docs/testing.md)。
- 动了 `README.md` 或 `docs/` 里的相对链接，跑 `bash scripts/checklinks.sh`：离线校验相对路径，失效时输出 `文件:行号: 目标` 并 exit 1。
- 新增文档要在 [docs/README.md](docs/README.md) 的索引里登记一行；`docs/` 下的每份文件都从索引可达。
- 结论要带证据：跑过的写进 [docs/verification-status.md](docs/verification-status.md)，没验证的如实标注（例如「没有真实 Windows 机器」）。

## License

MIT
