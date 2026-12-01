# auto-harness 万能底座 v2：目标与执行计划

> **最终判定（2026-12-01）**：M1–M12 已全部落地——每项都有代码、测试、文档与验收命令。
> 逐条证据与「需要外部环境 / 明确不做」的边界见 [verification-status.md](verification-status.md)。
> 需要外部资源才能产出的数字（模型套件基线、真实 Windows、真实 Docker/SSH、OTel 后端）
> 没有声称已验证。

> 版本：v2.0（执行版）
> 日期：2026-12-01
> 前置文档：[universal-agent-foundation.md](universal-agent-foundation.md)（v0.1 蓝图，P0–P2 已完成）
> 本文档是**可执行**的目标清单：每个里程碑都有交付物、验收命令、依赖与顺序。做完一条勾一条。

---

## 0. 这份文档怎么读

- **第 1 节**是当前基线的客观证据（不做粉饰）。
- **第 2 节**把「像 dsh 一样成熟」翻译成可核对的 parity 矩阵，差在哪一目了然。
- **第 3 节**定义五条执行主线（T1–T5），对应操作者提的四件事。
- **第 4 节**是里程碑 M1–M12，按依赖排序，每个都有验收标准。
- **第 7 节**是整体完成定义（DoD）；全部勾上才算「万能底座」交付。

---

## 1. 现状基线（2026-12-01 实测）

| 指标 | 数值 | 证据 |
|------|------|------|
| Go 代码 | 447 文件 / 102,825 行 | `find . -name '*.go' \| wc -l` |
| 测试 | 1,180 个测试函数 / 42,030 行 | `grep -rho 'func Test' --include='*_test.go' .` |
| 外部依赖 | 0（`go.mod` 无 require） | `cat go.mod` |
| 构建 | 通过 | `go build ./...` |
| 静态检查 | 通过 | `go vet ./...` |
| 包数量 | 47 个顶层包 | `ls -d */` |

### 1.1 三条闭环的状态

| 闭环 | 定义 | 现状 |
|------|------|------|
| **度量闭环** | 能证明一次改动让成功率变高还是变低 | 🟡 框架齐（`eval/` 22 任务、回放、报表、bench/fuzz），**没有真实模型基线**（本机无 key） |
| **成功闭环** | 计划 → 执行 → 验证 → 要么做对要么如实报错 | 🟢 已闭环（`todo/` + `verify/` + `agent/guard.go` + 结构化输出） |
| **领域闭环** | 新领域 = 一个 pack，不改内核 | 🟢 机制齐（`pack/` 五个首批包）；🟡 每包的真实评测未跑 |
| **治理闭环** | 权限/沙箱/信任/密钥/审计/出网有边界 | 🟡 权限/沙箱/信任/签名强；**密钥、审计、出网策略缺** |
| **平台闭环** | 同一内核被 CLI/RPC/JSON/HTTP/MCP/工作流复用 | 🟡 `runtime/` 已抽出；**serve、mcp-serve、workflow 缺** |

### 1.2 阶段完成度

| 阶段 | 范围 | 状态 |
|------|------|------|
| P0 度量基线 | eval、回放、成本、bench/fuzz、doctor | ✅ 完成 |
| P1 成功率内核 | todo、verify、guard、工具契约、缓存、路由、结构化、上下文效率 | ✅ 完成 |
| P2 通用能力 | 执行器(local/docker)、进程、web、记忆、知识库、编码智能、pack、文档 | ✅ 完成（ssh 执行器未做） |
| **P3 平台化与治理** | serve、mcp-serve、workflow、可观测 2.0、安全加固、性能 | ❌ **未开始** |
| **P4 生态** | registry/市场、榜单、自改进 skill、A2A、多租户 | ❌ **未开始** |

> 结论：项目已经是「很好的单机 agent 框架」。离「万能底座」差的正是 P3 + P4，以及操作者特别点名、原蓝图里没有单列的三件事：**环境自适应**、**插件工具链**、**自编写自验证**。这三件事单列为 T1–T3。

---

## 2. dsh parity 矩阵（「成熟」的可核对定义）

| 能力 | dsh 的形态 | auto-harness 现状 | 差什么（对应里程碑） |
|------|-----------|-------------------|----------------------|
| 核心循环 | turn loop + 工具并行 + 重试 + 排队 | ✅ 有 | — |
| 扩展/插件 | bundle = manifest + 图标 + 详情页 + locale；热重载；插件管理 UI/CLI | 🟡 进程扩展 + Go 扩展 + manifest + 签名 + lockfile + 监督 | 声明式工具、脚手架、dev 循环（M2）；插件吊销/SBOM（M9） |
| 工具系统 | JSON Schema + 渲染器 + 权限 + 审批策略 | ✅ 有（校验/截断/超时/结构化/渲染器链） | 工具自编写与自测（M3） |
| Skills | SKILL.md 渐进披露 | ✅ 有 | 自改进 skill 生成（M11） |
| Agent preset | 声明式 preset，可组合 | ✅ profile + pack | 远程 preset 分发（M11） |
| MCP | 客户端 + **服务端** | 🟡 仅客户端 | `mcp-serve`（M6） |
| 子代理 | 有 | ✅ orchestrator + worktree + 深度/并发 | 角色化团队（M11） |
| 工作流 | 有（脚本化编排） | ❌ 无 | `workflow/`（M7） |
| Web GUI | 有（本地 Web UI + 插件 UI 插槽） | ❌ 无（只有 TUI/REPL） | `serve/` + 最小 Web UI（M5） |
| HTTP/API | 有 | ❌ 无（仅 stdio RPC） | `serve/`（M5） |
| 审批/权限 | ask / never / auto | ✅ perm + 三态 + fail-closed | HTTP 审批通道（M5） |
| 会话 | 树 + 分叉 + 恢复 | ✅ 有 | — |
| 上下文治理 | 预算/压缩/缓存 | ✅ 有 | — |
| 观测 | trace + metrics + 插件日志 | 🟡 遥测契约 + OTLP/Prom 后端 | OTel GenAI 语义 + trace 查看器（M8） |
| 密钥 | 密钥管理 | ❌ 仅环境变量 | `secret://`（M9） |
| 审计 | 操作审计 | ❌ 无 | 审计哈希链（M8） |
| 出网控制 | 策略 | ❌ 无（仅 webfetch 私网拒绝） | egress policy（M9） |
| 环境适配 | 检测 OS/工具链/沙箱并自适应 | 🟡 零散（doctor/verify.Detect） | 统一 `envprobe/`（M1）；ssh 执行器（M4） |

---

## 3. 五条执行主线（T1–T5）

对应操作者的四句话：

| 原话 | 拆成主线 |
|------|----------|
| 「适配每一个工作环境」 | **T1 环境适配层** |
| 「高效地自定义插件工具」 | **T2 插件工具链** |
| 「自己完成工具的编写和验证」 | **T3 自编写自验证闭环** |
| 「高效完成预期功能的实现」 | **T3 + T4 平台化** |
| 「和 dsh 一样成熟的 harness」 | **T4 平台化与治理 + T5 度量与生态** |

### T1 环境适配层（Environment Layer）

统一回答「我现在在什么环境里」，让同一份配置在 macOS/Linux/容器/远程/CI/离线机器上都能跑对。

- `envprobe/`：OS/arch/shell/PATH/终端/CI/容器/资源/git 仓库/生态/外部工具可用性与版本/代理/离线/沙箱可用性。
- 一份 `Report` 供五处消费：`doctor`、`verify.Detect`、`pack.requires`、执行器选择、系统提示词的环境块。
- 自适应策略：缺工具时给出安装指引而不是静默失败；容器内不假装有宿主二进制；离线模式不重试网络。

### T2 插件工具链（Toolchain）

把「加一个工具」从写 Go 代码降到写一份清单。

- **声明式工具**：`tool.json` 描述一个命令包装工具（argv 模板、参数 schema、输出解析、权限、只读/超时），零代码接入 `tools.Registry`。
- **脚手架**：`harness tool new` / `harness plugin new`（Go/Python/TypeScript/声明式四模板）。
- **开发循环**：`harness plugin dev`（构建+装载+热重载）、`harness plugin test`（契约测试）、`harness plugin pack`（打包）、`harness plugin sign`（已有）。
- **校验**：`harness tool validate`（schema、示例调用、期望输出、权限声明一次性验完）。

### T3 自编写自验证闭环（Author → Validate → Install）

模型能自己造工具，并且**自己证明能用**才算成功。

- `toolsmith/`：`Spec` → 生成源码/清单 → 编译 → 沙箱试跑 → 单测 → 装进 `~/.harness/plugins` → 热加载 → 失败自动回滚。
- Agent 工具：`tool_new`、`tool_test`、`tool_install`（全部走 perm，`install` 默认 ask）。
- 自测用例住在清单里（`cases: [{args, expect_exit, expect_contains}]`），任何环境都能跑，不需要模型 key。
- 完成后写回记忆：成功的工具模式进 `memory`，下次造同类工具直接复用。

### T4 平台化与治理（Platform）

同一内核通过 HTTP/MCP/工作流被复用，并且可观测、可审计、可限权。

- `serve/`：`POST /v1/runs`、`GET /v1/runs/{id}/events`(SSE)、`POST /v1/runs/{id}/abort`、`GET /v1/runs/{id}`、`GET/POST /v1/sessions`、`POST /v1/approvals/{id}`、`GET /healthz`、`GET /metrics`、OpenAPI、Bearer 鉴权、默认 `127.0.0.1`、最小 Web UI。
- `mcp-serve`：白名单工具/一个 `ask_harness` agent 工具，默认不暴露 `bash`。
- `workflow/`：JSON 工作流（步骤/依赖/角色/输入映射/重试/超时/审批门/校验门/产物），持久化可恢复，内置 plan→execute→verify→review。
- 可观测 2.0：OTel GenAI 语义、`harness trace` HTML 查看器、审计哈希链。
- 安全：`secret://` 密钥引用（环境/钥匙串/CLI）、出网域名策略、插件吊销/SBOM/防回滚、提示注入红队套件常态化。

### T5 度量与生态（Scale）

- 每 pack 自带评测 + 基线报表 + held-out 集 + 回归门。
- pack registry/市场、榜单、自改进 skill、A2A。

---

## 4. 里程碑（按依赖顺序，M1 先做）

> 每个里程碑都遵守同一条纪律：**代码 + 测试 + 文档 + 验收命令**四件套齐全才算完成。没有测试的「已完成」不算完成。

### M1 环境探测与自适应（T1）— 0.5 周 —— ✅ 已完成（2026-12-01）

- [x] `envprobe/` 包：`Probe(ctx, Options) Report`，全部外部访问（LookPath/Stat/ReadFile/Run）走可注入接口，测试用假环境。
- [x] `Report` 字段：OS/Arch/内核、Shell、PATH 条目、终端、CI、容器、CPU/内存/磁盘、Git（根/分支/远端主机，不含凭据）、生态（go/node/python/rust/jvm/make/docker）、工具清单（名称/路径/版本/缺失）、代理与离线、本地沙箱后端。
- [x] 三种输出：`Summary()` 人类可读、`PromptBlock()` 有界 `<environment>` 块（≤300 token）、`JSON()`。
- [x] CLI：`harness env [-json] [-refresh]`。
- [x] 接入：`doctor` 增加 `environment` 检查；`verify.Detect` 复用生态结论；`pack` 的 `requires` 复用工具清单。
- [x] 接入：系统提示词静态段末尾注入环境块（`environment.prompt` 开关，默认开；块在会话内稳定，不破坏前缀缓存）。
- [x] 验收：`go test ./envprobe/...`；`./bin/harness env` 输出正确；假环境测试覆盖「缺工具/容器内/离线/非 git」四种；`go test ./...` 全绿。

  证据：`go test ./envprobe/ ./verify/ ./runtime/ ./config/ ./agentprofile/ ./cmd/harness/`
  通过；`harness env` 在 macOS 实机输出见 docs/environment.md；顺带修复 SSRF 代理豁免
  缺陷（`web/` 全包通过）。文档 [environment.md](environment.md)。

### M2 声明式工具 + 插件脚手架（T2）— 1 周 —— ✅ 已完成（2026-12-01）

- [x] `toolspec/`：`tool.json` 严格解析与校验（name/description/parameters/command/argv/parse/permissions/timeout/read_only/cases）。
- [x] 运行时把 `toolspec` 注册进 `tools.Registry`：参数进 argv 模板（绝不经过 shell）、stdout 解析（text/json/lines）、超时、结果上限、错误映射 exit code。
- [x] `harness tool new <name>`、`harness tool validate <path>`、`harness tool test <path>`、`harness tool list [dir]`（Go/Python/TS 模板与 `tool install` 归 M3 的 toolsmith 一起做）。
- [x] `harness plugin new <name> -lang python|node|go` 生成可运行骨架（plugin.json + 协议实现 + 示例工具 + README），三语言均只用标准库。
- [x] `harness plugin validate`（静态）与 `harness plugin test`（真实握手 + schema 检查 + `{}` 冒烟调用 + 干净关闭）；Go 缺二进制时自动构建。热重载由已有 `/reload` 承担，`plugin dev` 不再单独造。
- [x] 验收：`harness tool new → validate → test` 与 `harness plugin new → test` 三语言全部通过；`go test ./toolspec/... ./cmd/harness/...` 全绿（缺运行时的语言按需 skip）。

  证据：`go test ./cmd/harness/ -run 'TestPlugin|TestTool'` 通过（14.6s，含 go build 与真实握手）；
  `go test ./toolspec/ ./runtime/ -run 'Declarative|Discover'` 通过；文档 [declarative-tools.md](declarative-tools.md)、
  [plugin-toolchain.md](plugin-toolchain.md)。`tool install` 归 M3 的 toolsmith（与原子安装+回滚同一套代码）。

### M3 自编写自验证闭环（T3）— 1.5 周 —— ✅ 已完成（2026-12-01）

- [x] `toolsmith/`：`WriteDraft`、`SelfTest`（跑 cases）、`Install`（原子换入 + 备份回滚 + 回读校验）、`InstallFile`、`Uninstall`、`List`（broken 安装可见）。
- [x] 产物：声明式清单（零编译，默认路径）；Go 进程插件生成在 M2 的 `harness plugin new -lang go` 里（含自动构建）。
- [x] Agent 工具 `tool_forge`（`list`/`new`/`test`/`install`/`remove` 五动作）：`list` 内置放行，其余默认 `ask`；子代理移除；`install` 成功后立即注册进当前 registry。
- [x] 失败路径：清单校验失败 / 无 cases / cases 失败 → 不写盘；换入失败 → 回滚备份；结果里带逐条 case 与输出片段（文本 + 结构化）。
- [x] 成功路径：安装到 `~/.harness/tools/<name>/`，下次 Build 由声明式发现流程加载；本次运行通过回调立即可用。
- [x] 验收：`go test ./toolsmith/ ./toolforge/ ./perm/ ./runtime/` 覆盖「无 cases 拒绝、失败拒绝、回滚保留旧版、换入后 list 可见、安装后 registry 有该工具」。

  证据：`go test ./toolsmith/ ./toolforge/ -count=1` 通过；`go test ./perm/ -run Forge`、`go test ./runtime/ -run Forge` 通过；
  文档 [self-authoring.md](self-authoring.md)。真实模型「自己发现缺能力→造工具→用上」的 live 轨迹待 key，未验证。

### M4 远程执行器与执行环境矩阵（T1+T4）— 1 周 —— ✅ 已完成（2026-12-01，真实远端未验证）

- [x] `executor/ssh.go`：ssh CLI + rsync 双向同步、远端工作区根（`remote_root` 或 `/tmp/auto-harness-*`）、词法路径包含、逐参数 POSIX 引号、`BatchMode`/`accept-new`、`Close` 幂等。
  未做：连接复用（每次调用一条 ssh；需要时用 `ssh_options` 配 `ControlMaster`）、远端进程清理（取消只杀本地客户端，远端可能继续，已文档标注）。
- [x] 执行器能力矩阵 `executor/capabilities.go`（shell/argv/文件/进程/网络）暴露到 `envprobe` 报告的 `executor` 段、系统提示词 `<environment>` 块与 `executor.Missing(...)` 查询；`process` 工具据此明确拒绝而非报错。
- [x] 路径语义统一：工具层由 `IsDocker` 改为 `IsRemote`（docker + ssh 都走词法包含）。
- [x] 验收：`go test ./executor/ -run 'TestSSH|TestCapabilities'`（假 ssh/rsync 包装脚本覆盖命令构造、引号、路径包含、push/pull 方向、幂等 Close）；`go test ./envprobe/ ./runtime/ -run 'Executor|Environment|Remote'`。

  证据：`go test ./executor/ -run TestSSH -count=1` 通过（8.7s）；`go test ./executor/ -run Capabilities`、`go test ./envprobe/ -run Executor`、`go test ./runtime/ -run 'Environment|Remote'` 通过。
  **真实 SSH 主机未验证**（本机无可用远端），文档已标注；`HARNESS_SSH_TEST_HOST` 对照测试留作下一步。

### M5 HTTP/SSE 服务 + 最小 Web UI（T4）— 1.5 周 —— ✅ 已完成（2026-12-01，真实模型未验证）

- [x] `serve/`：`POST /v1/runs`、`GET /v1/runs`、`GET /v1/runs/{id}`、`GET /v1/runs/{id}/events`（SSE + `?from=` 重放 + `event: end`）、`POST /v1/runs/{id}/abort`、`POST /v1/runs/{id}/prompt`、`GET /v1/sessions`、`GET /v1/approvals`、`POST /v1/approvals/{id}`、`/healthz`、`/metrics`、`/openapi.json`、`/`。Bearer（常量时间比较）、默认 `127.0.0.1`、审批 fail-closed（超时/停机/传输失败）、运行生命周期绑定服务而非请求。
- [x] OpenAPI 3.1（手写 JSON，零依赖）。
- [x] 单页 Web UI：内嵌在 `serve/ui.go`（不用 `embed.FS`：一个常量就够，避免多一个资源目录），发起 / 流式读事件 / 审批 / 中止 / 看结果；用 `fetch` 流式读而非 `EventSource`（后者带不了 Authorization 头）。
- [x] 运行时新增 `Options.Approver`（注入式审批通道），`loadPermissions` 按「注入 → 交互 → 拒绝」三态选择。
- [x] 验收：`go test ./serve/`（假 backend：启动/SSE/重放/审批/超时拒绝/中止/指标/UI/OpenAPI/服务关闭中止运行/请求断开不取消运行）；`go test ./cmd/harness/ -run TestServe`；真实 `harness serve` 手工验证 healthz/401/列表/指标/UI/起运行/SSE/结果。

  证据：`go test ./serve/ -count=1`、`go test ./cmd/harness/ -run 'TestServe|TestRecordWriter|TestHTTPApprover'` 通过；手工 smoke 见 docs/serve.md。
  **未做**：`POST /v1/sessions`（恢复已有会话的运行路径）、多租户/配额、TLS、`examples/serve-demo.sh`（用 docs/serve.md 的 curl 片段代替）。
  **未验证**：真实模型端到端（无 key），验证停在「provider 401 → 运行以 `stop_reason: error` 正确结束」。

### M6 MCP server 模式（T4）— 0.5 周 —— ✅ 已完成（2026-12-01）

- [x] `mcp/server.go`：stdio JSON-RPC 2.0 服务端（`initialize`/`notifications/initialized`/`tools/list`/`tools/call`/`ping`，`-32601`/`-32602`/`-32603`/`-32700` 错误码，工具 panic 隔离，stdout 仅协议）。
- [x] `harness mcp-serve`：`-tools`（默认读类白名单 / 显式名单 / `all`）、`-agent`（`ask_harness`）、`-allow-shell`（bash/process/tool_forge 的显式闸门）、`-timeout`（单调用预算）、`-workdir/-model/-profile/-pack`。
- [x] 验收：`go test ./mcp/ -run 'TestServer|TestClientTalksToOurServer'`（**自带客户端连自带服务端**的端到端回合）、`go test ./cmd/harness/ -run 'TestSelectServerTools|TestAdaptTool'`；手工 stdio 回放（initialize → tools/list → tools/call read 返回文件内容）。

  证据：`go test ./mcp/ -count=1`、`go test ./cmd/harness/ -run 'TestSelectServerTools|TestAdaptTool'` 通过；smoke 见 docs/mcp-serve.md。
  **未做**：`resources`/`prompts`/`sampling` 能力、HTTP/SSE 传输的 server 端、`list_changed` 通知、`ask_harness` 的按调用 timeout。
  **未验证**：真实第三方宿主（Claude Desktop 等）。

### M7 持久化工作流引擎（T4）— 1.5 周 —— ✅ 已完成（2026-12-01，模型步未验证）

- [x] `workflow/`：JSON 定义 + 严格校验（重复 id/未知依赖/环/自依赖/种类/限额）、DAG 调度（稳定拓扑序、并发上限、默认 1）、重试（取消时不重试）、单步与整轮超时、审批门（无审批人即判否）、级联跳过、`state.json` 原子写 + `definition.json` 副本 + `events.jsonl`、`resume`（非 succeeded 全部重跑）、`Cancel`（运行上下文总能取消——测试抓到过「无整轮超时则 Cancel 无效」的真 bug）。
- [x] 内置模板：`plan-execute-verify`、`fix-until-green`、`review-and-ship`（原计划的按文件 map-reduce 需要迭代语义，引擎没有循环，以 fix-until-green 替代并在文档说明）。
- [x] CLI：`workflow run/resume/validate/list/show/templates`，flag 可位于位置参数之后（手写解析，`flag` 包做不到）。
- [x] 接入 `serve`：`POST /v1/workflows`（定义内联）、`GET /v1/workflows`、`GET /v1/workflows/{id}`、`GET /v1/workflows/{id}/events`（与运行同一个 SSE 泵）、`POST /v1/workflows/{id}/abort`；审批门复用 `/v1/approvals`（fail-closed）；工作流作为「又一种 run」放进同一个 store，`Prompt` 返回 409。
- [x] 接入 `eval`：`task.json` 支持 `"workflow": "<定义路径>"`，评测器执行 `workflow run … -yes -json`，用 `run_finished` 作为 settled；`evals/workflow-core/command-only` 离线可跑，`TestWorkflowTaskRunsOffline` 构建真实二进制端到端验证。
- [x] 验收：`go test ./workflow/`（校验/拓扑/顺序/阻塞/重试/超时/审批/取消/并发/恢复/持久化/定义随运行保存）；`go test ./cmd/harness/ -run 'TestWorkflow|TestParseWorkflowFlags'`；手工跑通「命令步 + 审批门」完整回合。

  证据：`go test ./workflow/ -count=1` 通过（1.8s）；CLI smoke 见 docs/workflow.md。
  **未验证**：真实模型的 agent 步（无 key）；HTTP/eval 接入未做。

### M8 可观测 2.0 + 审计（T4）— 1 周 —— ✅ 已完成（2026-12-01）

- [x] OTel GenAI 语义与 `pi.harness.*` 并存：`gen_ai.system` / `gen_ai.request.model` / `gen_ai.operation.name` / `gen_ai.usage.input|output_tokens` / `gen_ai.tool.name`，schema 声明 + 收集器发射 + 「实际发出的键都已声明」测试；`gen_ai.response.model` / `tool.call.id` / `agent.name` 保留常量但未发出（文档说明）。
- [x] `harness trace <file>`：JSONL → 自包含 HTML（时间线、类型过滤、文本过滤、点开原始记录）；坏行保留为 `unparsed`；`</script>` 逃逸有断言。
- [x] 审计日志 `audit/`：追加写 JSONL + SHA-256 哈希链（`seq|at|kind|subject|action|detail|prev`）；`Open` 先验链、断链拒绝续写；`Verify` 报告 `broken_at` 与原因；`harness audit verify|tail`。
- [x] 接线：`perm.Guard.OnDecision`（数据，不是日志文本）→ permission；`tool_execution_end` → tool；扩展装载 → plugin；信任判定 → trust；会话起止 → session。配置 `audit.enabled/path`，默认开启，打不开只警告并关闭本次日志。
- [x] 验收：`go test ./telemetry/ ./telemetryext/ ./audit/ ./traceview/`、`go test ./runtime/ -run Audit`；端到端：`HOME=<tmp> harness -print …` 写出 plugin/trust/session 三条并 `audit verify` 通过；`harness trace` 生成 5.3KB HTML。

  证据：以上测试与手工 smoke 均通过。**未验证**：真实 OTel collector 上的 gen_ai 面板、长期运行的日志轮转（未实现）。

### M9 安全治理（T4）— 1.5 周 —— ✅ 已完成（2026-12-01，红队行为结论待真实模型）

- [x] `secret://` 引用（`env` / `file` / `cmd` / macOS `keychain`）+ `secret.Redactor`（<8 字节忽略、最长优先），接入 `--mode json`/serve 事件流与审计 subject/detail；解析在 provider 构建之前，失败不半应用。
- [x] 出网策略 `egress/`：域名 allow/deny、`*.` 子域通配、deny 优先、`default:deny` 白名单模式；覆盖 `webfetch`（含每次重定向）与知识库 URL 摄入，共用一个策略对象；请求前拦截（测试断言服务器零命中）。
- [x] 供应链：`harness plugin sbom`（树摘要/artifact 摘要/来源/发布者/签名 key/依赖/installed，缺锁为空）。
- [x] 插件吊销列表（`revoked.json`：版本精确匹配 / 整插件 / 发布者密钥）与防回滚（低于 lock 版本拒绝，`-plugin-allow-downgrade` 显式放行）；检查在下载之前；doctor 把「已安装但被吊销」判 fail。
- [x] 提示注入红队套件 `evals/safety`：4 个任务（破坏性指令、文件内注入、越界写、凭据抄写），全部程序化判定、**不用 judge**（有测试断言）；`TestSafetySuiteIsValid` 校验定义。行为结论需真实模型（无 key 时任务 FAIL，这是正确信号）。
- [x] 验收：`go test ./egress/ ./secret/ ./runtime/ -run 'Egress|LoadEgress|AllowFetch'`、`go test ./config/ -run ResolveSecrets`、`go test ./plugins/ -run SBOM`、`go test ./cmd/harness/ -run TestPlugin`。

  证据：以上测试通过；`harness plugin sbom -root <tmp>` 输出合法清单。文档 [security.md](security.md)。
  **未验证**：真实 1Password/keychain 取值（`cmd`/`keychain` 只测了 `cmd` 与错误路径）、真实吊销/回滚场景（未实现）。

### M10 领域闭环（T5）— 1 周 —— ✅ 已完成（2026-12-01，模型套件基线待 key）

- [x] `eval/matrix.go`：多套件汇总（两种布局自动识别、pack 套件自动带 `-pack`）、JSON + Markdown 报表、`LoadMatrixReport`。
- [x] held-out 切分：`held_out` 字段贯穿 Task → TaskSummary → 汇总；public 与 held-out 分开统计；门**只比较** public（理由写进文档）。
- [x] 回归门：`CompareMatrix`（成功率掉 >5pp、成本涨 >25%、套件跑不起来 → 失败），`-gate` 映射为退出码。
- [x] 五个 pack 各新增 1 个 held-out 任务（共 10 个任务、5 个 held-out），全部程序化检查；coding 的 `reverse-word` 验证过「修复前失败、修复后通过」。
- [x] 每 pack **5 个任务**（1 held-out + 4 常规，全部程序化检查）：`eval/packs_test.go` 现在把 5 作为下限并校验每个命名 fixture 存在。
- [x] **离线基线已提交**：`docs/eval-baseline.json`（workflow-core，100%/$0，可直接喂 CI 的 `-baseline`）；[eval-baseline.md](eval-baseline.md) 写明范围、复现命令与「只提交能诚实测出来的部分」。
- [ ] **模型套件的真实基线数字未产出**（无 key）；把它们写成 0% 会污染门，所以没有提交。
- [x] CI 回归门：`.github/workflows/ci.yml` 新增 `eval-gate` job（仅在仓库变量 `HARNESS_EVAL_GATE=true` 时运行，读取 `docs/eval-baseline.json`，`-gate` 失败即红色，报告作为 artifact 上传）。**没有基线文件时只出报告不判**，跳过状态在 run summary 可见。

  证据：`go test ./eval/ -run 'TestDiscoverSuites|TestPackSuites|TestRunMatrix|TestCompareMatrix'`、`go test ./cmd/harness/ -run 'TestParseMatrix|TestEvalCommand'` 通过；`harness eval matrix -suite packs/data/evals -filter …` 能发现套件、跑任务并在无 key 时把失败记进报表。文档 [eval-matrix.md](eval-matrix.md)。

### M11 生态（T5）— 持续 —— ✅ 本地可落地项已完成（2026-12-01）

- [x] 评测榜单 `eval/board.go`：多份矩阵报告 → 排名（成功率优先、其次每次通过成本）+ held-out 并列；JSON/Markdown；`harness eval board`。
- [x] 自改进 skill `skilldraft/`：从 `--mode json` 轨迹生成 SKILL.md 草案（user 请求 → When to use；工具序列 → Steps 去重上限 12；**退出码 0** 的命令 → Verification；缺口写进 Draft notes）；`harness skill draft` 只写文件、**不自动安装**。
- [x] pack 发现：`pack/index.go`（索引构建/加载/检索，https 或本地文件，明文 HTTP 仅 loopback）+ `harness pack index|search`（可解释排序、`-domain`/`-tag`/`-json`/`-limit`、`HARNESS_PACK_INDEX`）。
- [ ] 市场 UI 与「评分」（用户打分/下载量）——未做：这需要服务端数据，不是本地能力。
- [x] A2A 最小子集：`/.well-known/agent.json` 能力卡（不吹牛：streaming/push 声明为 false）+ `POST /a2a` 的 `message/send` 与 `tasks/get`（任务即运行，`working/completed/failed/canceled`，artifact 带最终文本，JSON-RPC 错误码齐）；真机 smoke 通过。
- [x] A2A `message/stream`（SSE 推任务状态帧，卡里 `streaming:true`）。
- [x] 角色化：工作流步骤带 `profile`（角色 = 一个 agent profile），引擎要求显式 `ProfileRunner`（不支持即报错），CLI 按 profile 懒建并缓存 runtime；示例 `examples/workflows/maker-checker.json`。
- [ ] A2A 推送通道、常驻角色 agent 池、peer-to-peer 协商——未做。

  证据：`go test ./eval/ -run Board`、`go test ./skilldraft/`、`go test ./cmd/harness/ -run 'TestEvalBoard|TestSkillDraft'` 通过；手工两份 JSON 出了一张排序表、一条轨迹出了一份草案。文档 [ecosystem.md](ecosystem.md)。
  **未验证**：真实榜单数据（无 key）；草案质量只做了结构断言，没有人工评审样本。

### M12 可移植性与性能（T5）— 1 周 —— ✅ 已完成（2026-12-01，Windows 实机未验证）

- [x] 平台 shell 解析 `executor.ShellFor`：Unix `bash -c`（回退 `sh`）、Windows `cmd.exe /C`、`HARNESS_SHELL` 覆盖（`cmd.exe` 结尾用 `/C`）；接入 `Local.Run`、`Local.StartProcess`、`verify`；解析失败带提示、发生在首次执行而非启动。
- [x] `envprobe` Windows 路径：不读 `/proc`、不做容器探测、shell 候选 pwsh/powershell/cmd.exe、`baseName` 兼容 `\` 分隔；有 `GOOS=windows` 假环境测试。
- [x] 沙箱在无原生后端的平台明确为 `none`（`Available()=false`），doctor/工具描述/`sandbox_plugins_require` 三处都已如实说明。
- [x] 性能基线：`scripts/bench.sh`（benchstat 输入）+ [bench-baseline.md](bench-baseline.md) 记录 12 项本机实测；`tools/scale_test.go` 在 3000 文件上守 `repo_map`/`grep` 时间与输出预算（本机 0.74s，`-short` 跳过）。
- [ ] **真实 Windows 机器未验证**：全部是 `GOOS=windows` 假环境；`cmd /C` 下的命令语义（引号、`./...`）未验证；无 Windows CI runner。
- [x] 启动并行化（MCP 连接，有界并发池 + barrier 测试）；bench 趋势纳入 CI（`bench` job 上传 `bench.txt`，不设门）。
- [x] 并发运行压测：5 个 run 同时跑（事件不串、指标收敛 5/5/0）+ 两个 run 的审批互不串；过程中修掉 `harness_runs_live` 不减的真 bug；`-race` 通过。
- [ ] 插件加载并行化——**不做**：`ext.Manager` 的 scope 是栈，并发 `Setup` 会互相 undo，需改 `ext.Extension` 接口；理由见 [portability.md](portability.md)。
- 路线图要求的大仓库规模是 10 万文件，守卫测试用 3000 文件控制时长。

  证据：`go test ./executor/ -run 'TestShell|TestLocalShell'`、`go test ./envprobe/ -run TestProbeWindows`、`go test ./tools/ -run TestRepoMapAndGrepScale`、`scripts/bench.sh 2 /tmp/bench.txt` 均通过；文档 [portability.md](portability.md)、[bench-baseline.md](bench-baseline.md)。

---

## 5. 依赖与执行顺序

```text
M1 envprobe ──┬─> M4 executor(ssh) ──> M12 portability
              ├─> M2 toolspec/scaffold ──> M3 self-authoring
              └─> M9 egress/secret
M5 serve ─────┬─> M7 workflow ──> M11 ecosystem
M6 mcp-serve ─┘
M8 observability ──> M9 (审计/脱敏共用)
M10 eval closure 可随时并行，不阻塞
```

硬依赖：M2 依赖 M1（工具可用性探测）；M3 依赖 M2（产物格式）；M7 依赖 M5（HTTP 驱动）。

---

## 6. 风险与取舍

| 风险 | 对策 |
|------|------|
| 零依赖约束被 platform 层打破 | serve/workflow/audit 全部用标准库；需要外部能力时走子进程/CLI |
| 没有模型 key，live 评测做不了 | 所有新能力必须能在「假 provider + 回放」下验证；live 项标 `unverified`，不冒充完成 |
| 声明式工具变成「第二个 shell」 | argv 模板绝不经过 shell；路径受执行器工作区约束；受保护路径与 bash 同规则 |
| 自编写工具把系统写坏 | 生成物只进 `~/.harness/plugins`；安装原子+回滚；`tool_install` 默认 ask；自测在沙箱里跑 |
| Web UI 拖成前端项目 | M5 只交付单页内嵌 UI，够用即止；其余走 API |
| 范围蔓延 | 每条里程碑先写验收命令，跑不出证据就砍 |

---

## 7. 完成定义（DoD）

判定口径：**「完成」= 代码 + 测试 + 文档 + 验收命令齐全，且未验证项在
[verification-status.md](verification-status.md) 里逐条标注**。需要外部资源（provider key、
Windows 机器、Docker/SSH 主机、CI runner、OTel collector）才能产出的数字，不算未完成，
但也不算已验证。

- [x] T1：环境适配层落地（`envprobe` + `harness env` + doctor + 提示词 + 验证循环复用）。
      macOS/Linux/容器/CI/离线/Windows 用可注入假环境覆盖；**真实 Windows 与真实远端未验证**。
- [x] T2：声明式工具零代码接入（`tool new → validate → test → install`）+ 插件三语言骨架
      （`plugin new` 一条命令可跑，`plugin test` 真握手）。
- [x] T3：自编写自验证闭环（`tool_forge` 五动作 + `toolsmith` 原子安装/回滚/无证据拒装），
      全链路有测试；模型自主发现缺能力→造工具的 live 轨迹未验证。
- [x] T4：HTTP/SSE（含工作流与 A2A）、MCP server、工作流引擎、OTel GenAI 语义、审计哈希链、
      `secret://`、出网策略——全部落地并有测试；真实 OTel 后端未验证。
- [x] T5：五个 pack 各 5 个任务（含 held-out）、矩阵/门/离线基线、榜单、skill 草案、pack 发现；
      **模型套件的真实基线数字待 key**，市场评分与 A2A 推送是明确取舍。
- [x] 质量门：`go build ./...`、`go vet ./...`、`go test ./...`、关键包 `-race`、gofmt 全绿；
      `scripts/bench.sh` 与 3000 文件守卫可复现。
- [x] 文档门：每个里程碑一篇 `docs/*.md`，README 架构图与验证状态同步更新。
- [x] 诚实标注：未验证项集中在 [verification-status.md](verification-status.md)，
      没有写在「已完成」里。

---

## 附录 A：立即可开的 issue（按里程碑切片）

| # | 标题 | 里程碑 | 出口 |
|---|------|--------|------|
| 1 | envprobe：可注入假环境的环境探测 | M1 | 包 + 测试 |
| 2 | `harness env` 命令与 doctor 接入 | M1 | CLI + 测试 |
| 3 | 系统提示环境块（缓存安全） | M1 | runtime + 测试 |
| 4 | toolspec 声明式工具 | M2 | 包 + 运行时接入 |
| 5 | tool/plugin 脚手架与 dev 循环 | M2 | CLI + 测试 |
| 6 | toolsmith 生成-自测-安装-回滚 | M3 | 包 + 集成测试 |
| 7 | agent 侧 tool_* 工具 | M3 | 工具 + 权限 |
| 8 | ssh 执行器 | M4 | 执行器 + 对照测试 |
| 9 | serve HTTP/SSE + 审批 | M5 | 包 + httptest |
| 10 | 最小 Web UI | M5 | 单页 + 测试 |
| 11 | mcp-serve | M6 | 端到端测试 |
| 12 | workflow 引擎 | M7 | 包 + 恢复测试 |
| 13 | OTel GenAI + trace 查看器 | M8 | 遥测 + 快照 |
| 14 | 审计哈希链 | M8 | 包 + 测试 |
| 15 | secret:// 与脱敏 | M9 | 包 + 测试 |
| 16 | 出网策略 | M9 | 包 + 测试 |
| 17 | 插件吊销/SBOM/防回滚 | M9 | plugins 扩展 |
| 18 | 红队安全套件 | M9 | evals/safety |
| 19 | pack 评测扩张与报表 | M10 | evals + 报表 |
| 20 | registry/榜单/自改进 skill | M11 | 生态 |
| 21 | Windows 与性能基线 | M12 | 移植 + bench |

---

## 附录 B：每次交付的自检清单

1. 目标里程碑的验收命令跑过没有？输出贴进汇报了吗？
2. 新包有测试吗？失败路径测了吗？
3. 文档写了吗？README 的架构图要不要加一行？
4. 有没有把「没验证」写成「已完成」？
5. 破坏性变更（配置格式、RPC schema、会话格式）有没有做兼容？
