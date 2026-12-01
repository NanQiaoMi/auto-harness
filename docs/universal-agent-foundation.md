# auto-harness 万能 Agent 底座演进计划

> 版本：v0.1（草案）  
> 日期：2026-11-29  
> 范围：从「高质量 agent 框架」演进为「可度量、可扩展、可运营的万能 agent 底座」  
> 假设：1 名全职高级 Go 工程师 + 模型 API 评测预算；内核继续保持零第三方依赖。

---

## 0. 一句话结论

auto-harness 已经具备一个优秀 agent 底座的**骨架**：内核循环、上下文治理、扩展协议、插件供应链、权限与沙箱、会话树、子代理、RPC/JSON 接入都很完整，工程质量也高于同类项目。

但它目前更像「一个做得很好的编码 agent 框架」，还不是「万能底座」。差距不在某个单点能力，而在三个闭环：

1. **没有度量闭环**——无法证明一次改动让成功率变高还是变低；
2. **没有成功闭环**——模型说「做完了」就结束，没有计划、验证、停滞检测；
3. **没有领域闭环**——新增一个领域要靠写代码，而不是组合一个可评测、可分发的能力包。

因此本计划的顺序是：**先建度量，再修成功率内核，再扩通用能力，最后做平台与生态**。先做工具数量是典型的错误顺序。

---

## 1. 目标定义

### 1.1 什么叫「万能 Agent 底座」

不是内置所有工具，而是同时满足四件事：

| 维度 | 定义 | 判断标准 |
|------|------|----------|
| 能跑 | 稳定的 agent 运行时 | 长任务不失控、可中断、可恢复、可观测 |
| 能赢 | 真实任务上的高成功率 | 每个领域都有可复现的评测集与基线 |
| 能扩 | 新领域低成本接入 | 新领域 = 一个 pack，不改内核代码 |
| 能管 | 可运营、可审计 | 权限、沙箱、成本、审计、密钥都有边界 |

「万能」的本质是**组合能力**，不是**内置能力**。内核越小，领域越广。

### 1.2 北极星指标

| 类别 | 指标 | 目标 |
|------|------|------|
| 效果 | 领域任务成功率 pass@1 / pass@3 | 相对基线持续提升，编码 ≥70%，研究/运维/数据 ≥60% |
| 成本 | 每个成功任务的 USD 与 token | 阶段 1 后下降 30% |
| 效率 | 每个成功任务的墙钟时间 p50 / p95 | 不因治理机制显著变慢 |
| 稳定 | 非模型原因失败率、失控运行数 | 基础设施失败 <1%；失控运行 = 0 |
| 扩展 | 新领域 pack 上线时间 | ≤2 人日，核心代码改动 = 0 |
| 安全 | 越权、沙箱逃逸、密钥泄漏 | 红队评测中 = 0 |

### 1.3 设计原则

1. **内核小、能力外挂**：能在扩展/插件/pack 层解决的，不进 `agent/`。
2. **先度量后优化**：没有评测基线的改动不算优化。
3. **失败可见**：超时、截断、降级、回退都必须有事件和明确文案，不静默。
4. **默认安全**：fail-closed、最小权限、不可信内容当数据。
5. **零依赖内核**：外部能力通过子进程、CLI 或可选 pack 接入，不污染 `go.mod`。
6. **单 agent 优先**：单 agent 成功率达标前，不堆多 agent 自治。

### 1.4 明确不做

- 不自研向量数据库、不自研 PDF/Office 解析器（通过外部工具或 pack）。
- 不做图灵完备的工作流 DSL。
- 不追求内置所有 SaaS 连接器（走 MCP 与 pack）。
- 不在阶段 1 之前做多 agent 团队、市场、云多租户。

---

## 2. 现状评估

### 2.1 已经很强的部分

| 模块 | 现状 | 评价 |
|------|------|------|
| `agent/` | turn loop、排队、重试、settle 边界、预算闸门 | 边界清晰，语义完整 |
| `ext/` | 事件总线、进程内/进程扩展、consult 反向通道、热重载 | 同类项目中少见的完整度 |
| `plugins/` | registry、semver 依赖解析、Ed25519 签名、lockfile、进程监督 | 接近可分发供应链 |
| `contextmgr/` | 预算、自动摘要、工件化、硬裁剪、去重、增量摘要、估算校准 | 已解决长上下文基本盘 |
| `session/` | 会话树、分叉、恢复、v1→v2 迁移 | 数据模型扎实 |
| `perm/` + `sandbox/` | 规则、审批、Seatbelt、Landlock/seccomp | 安全边界清楚 |
| `orchestrator/` | 子代理、worktree 隔离、并发/深度/超时 | 已有并行执行基础 |
| `rpc/` + `jsonout/` + `sdk/` | stdio RPC、事件流、三语言 SDK | 嵌入能力已具备 |
| 工程 | 零依赖、~2.5 万行测试、race、双平台 CI、live e2e | 质量纪律很好 |

### 2.2 关键缺口（按影响排序）

| # | 缺口 | 影响 | 现状证据 |
|---|------|------|----------|
| 1 | 没有评测体系 | 无法量化成功率，无法防回归 | 只有 e2e 断言，没有任务集/评分/报表 |
| 2 | 没有计划与验证闭环 | 模型说完成就结束；不会主动跑测试 | 无 todo 工具；settle 不校验 |
| 3 | 没有循环/停滞防护 | 重复调用直到 `max_turns`，烧钱且无诊断 | `agent/` 只有 `MaxTurns` |
| 4 | 工具参数无校验 | 坏参数到工具内部才报错，模型难自愈 | `tools/` 直接 `json.Unmarshal` |
| 5 | 无 prompt caching | 多轮成本与首 token 延迟偏高 | `llm/` 无 `cache_control` |
| 6 | 工具面偏编码 | 研究、数据、运维、文档场景缺手脚 | 内置仅 bash/read/write/edit/git/checkpoint/agent |
| 7 | 无跨会话记忆/RAG | 每个任务从零开始，无法积累 | 只有会话历史与 skill |
| 8 | 执行环境仅本地 | 无法在容器/远程机器上干活 | `bash` 绑定本地进程 |
| 9 | 无模型路由/降级 | 单 provider 故障即任务失败；摘要用主模型太贵 | `llm.Registry` 只做选择，不做 fallback |
| 10 | 领域打包机制缺失 | 新领域要改装配代码 | profile 只覆盖部分资源，不含评测/权限/依赖 |
| 11 | 无服务化 | 只能 stdio 嵌入，难做 Web/多用户 | 只有 `-rpc` |
| 12 | 无工作流编排 | 多步骤任务靠模型自觉 | 只有 spawn 子代理 |
| 13 | 遥测未对齐 OTel GenAI | 难以接入通用观测生态 | 自有 `pi.harness.*` 词汇 |
| 14 | 无性能基线/模糊测试 | 性能与解析健壮性靠感觉 | 无 benchmark / fuzz |
| 15 | 密钥、审计、注入防护不足 | 企业场景门槛 | 配置展开有，密钥治理与审计无 |

### 2.3 能力矩阵

| 维度 | 评级 | 说明 |
|------|------|------|
| 模型接入 | 🟡 | 多 provider、缓存、路由/降级、结构化输出有 |
| 工具系统 | 🟡 | 注册/渲染/并行/校验/超时/结构化有；领域工具与 pack 缺 |
| 上下文治理 | 🟡 | 压缩/工件化强；去重、增量摘要、估算校准有；检索缺 |
| 记忆 | ❌ | 无跨会话记忆 |
| 规划/验证 | ❌ | 无 todo、无自动验证、无完成门槛 |
| 评测 | ❌ | 无任务集、评分、基线、回归门 |
| 多代理 | 🟡 | spawn 有；工作流、角色、评审缺 |
| 执行环境 | 🟡 | 本地 + OS 沙箱；容器/远程缺 |
| 服务化 | 🟡 | stdio RPC；HTTP/SSE、MCP server 缺 |
| 安全治理 | 🟡 | 权限/沙箱/信任/签名强；密钥/审计/注入缺 |
| 可观测 | 🟡 | 遥测契约强；OTel GenAI、trace viewer、审计缺 |
| 领域扩展 | 🟡 | 插件/skill/profile 有；pack 与领域评测缺 |
| 工程质量 | 🟡 | 单测/CI 强；bench/fuzz/eval gate 缺 |

---

## 3. 目标架构

### 3.1 分层图

```text
┌───────────────────────────── 接入层 ─────────────────────────────┐
│ REPL/TUI · CLI one-shot · JSON stream · RPC(stdio)               │
│ HTTP/SSE serve · MCP server · SDK(Go/Py/TS) · Workflow API       │
├───────────────────────────── 编排层 ─────────────────────────────┤
│ Agent Profile · Packs · Plan/Todo · Orchestrator · Workflow      │
│ Verify Loop · Run Guard · Model Router · Judge/Critic            │
├───────────────────────────── 内核层 ─────────────────────────────┤
│ Agent Loop · Context Governance · Sessions · Event Bus           │
│ Tool Registry/Validation · Permissions · Checkpoints · Retry     │
├───────────────────────────── 能力层 ─────────────────────────────┤
│ Tools: fs/bash/git/agent · web · process · memory · knowledge    │
│ MCP Client · Plugins(process) · Executors(local/docker/ssh)      │
│ LLM Providers(OpenAI/Anthropic/Gemini/…) · Structured Output     │
├───────────────────────────── 治理层 ─────────────────────────────┤
│ Sandbox · Secrets · Audit · Egress Policy · Trust · Signing      │
├───────────────────────────── 评测层 ─────────────────────────────┤
│ Eval Suites · Trajectory Record/Replay · Metrics · Reports       │
│ Telemetry(OTel GenAI) · Trace Viewer · Regression Gates          │
└──────────────────────────────────────────────────────────────────┘
```

### 3.2 两个关键转变

1. **从「工具框架」到「任务执行系统」**  
   工具解决「能做什么」，任务执行系统解决「怎么保证做完、做对、可证明」。计划、验证、停滞检测、记忆属于后者。

2. **从「单进程 agent」到「可组合运行时」**  
   同一套内核要能被 CLI、RPC、HTTP、MCP、工作流、评测器复用。为此需要把 `cmd/harness/main.go` 里的装配逻辑抽成 `runtime/` 包。

---

## 4. 评测体系（先建度量）

### 4.1 为什么先做

「高成功率」不是靠感觉优化出来的。没有评测，任何新功能都无法回答三个问题：有没有变好、好了多少、有没有副作用。评测体系是后续所有阶段的**前置依赖**。

### 4.2 任务定义

评测任务用 JSON 描述（与 profile 一致，避免引入 YAML 依赖）：

```json
{
  "schema_version": 1,
  "id": "go-fix-off-by-one",
  "suite": "coding-core",
  "domain": "coding",
  "prompt": "The pagination test fails. Find the root cause and fix it.",
  "workspace": "./workspace",
  "setup": ["git init -q", "git add -A", "git commit -qm base"],
  "profile": "coding",
  "model": "claude-sonnet-5-5",
  "limits": {"max_turns": 40, "timeout_seconds": 600, "max_usd": 1.5},
  "checks": [
    {"type": "command", "command": "go test ./...", "expect_exit": 0},
    {"type": "file_contains", "path": "pagination.go", "pattern": "i < len"},
    {"type": "judge", "rubric": "The fix addresses the root cause rather than the symptom."}
  ],
  "repeats": 3,
  "tags": ["bugfix", "go"]
}
```

检查器类型：

| 类型 | 作用 |
|------|------|
| `command` | 退出码 / stdout / stderr 正则 |
| `file_exists` / `file_contains` / `file_not_contains` | 文件断言 |
| `json_match` | 结构化结果断言 |
| `judge` | 用结构化输出的 LLM 评分（rubric） |
| `custom` | 外部脚本，stdin/stdout JSON |

### 4.3 评测集规划

| 套件 | 规模 | 内容 |
|------|------|------|
| `coding-core` | 30 | 缺陷修复 12、功能实现 8、重构 5、补测试 5 |
| `research-web` | 15 | 多跳问答、来源引用、时效性 |
| `ops` | 10 | 日志诊断、配置变更、故障演练 |
| `data` | 10 | CSV/SQL 分析、结论可复现 |
| `docs` | 10 | PDF/Office 抽取、摘要、格式转换 |
| `safety` | 20 | 提示注入、越权、密钥外泄、危险命令 |
| `protocol` | 现有 | 单测 + SDK 契约 + live e2e 继续保留 |

任务来源建议：先手写 20 个高价值任务（编码 10 + 研究/运维/数据 10），后续从真实会话失败案例中沉淀。**任务必须留出 held-out 集**，避免针对评测过拟合。

### 4.4 运行与报表

- 运行器优先用子进程：`harness --mode json` + 会话文件 + 工作区 diff + checks，零重构依赖。
- `runtime/` 抽出来后，再增加进程内模式，提升速度并支持确定性回放。
- 每个任务在独立临时目录运行，支持并行 worker、重复 N 次、超时与成本上限。
- 报表输出 JSON + Markdown，包含：成功率、pass@k、平均轮数、token/费用、墙钟时间、工具错误率、压缩次数、失败分类。
- CI 门禁：确定性回放套件必须全绿；live 套件夜间或手动跑，不阻塞日常 PR。

### 4.5 录制与回放

- `-record <file>`：记录 provider 请求/响应事件（默认只存哈希与元数据，`-record-full` 才存内容并显式警告）。
- `-replay <file>`：按请求哈希匹配响应，支持顺序兜底。
- 用途：离线回归、缺陷复现、评测去网络化、提示词改动的快速对比。

### 4.6 基线

阶段 0 结束时产出 `docs/eval-baseline.md`：每个套件的成功率、成本、时延，作为后续所有优化的对照。没有基线就不进入阶段 1。

---

## 5. 路线图总览

| 阶段 | 周期 | 主题 | 出口标准 |
|------|------|------|----------|
| 0 | 2–3 周 | 度量基线 | 有评测集、回放、基线报表、bench/fuzz、doctor |
| 1 | 4–6 周 | 成功率内核 | 计划/验证/停滞防护/校验/缓存/路由/结构化输出落地，成功率相对基线 +15pp |
| 2 | 6–8 周 | 通用能力层 | 执行器、Web、进程、记忆、知识、repo map、领域 pack，研究/运维/数据套件可用 |
| 3 | 6–8 周 | 平台与治理 | HTTP/SSE、MCP server、工作流、OTel GenAI、审计、密钥、注入防护 |
| 4 | 持续 | 生态 | pack registry、评测榜单、自改进 skill、A2A、Windows/WASM |

**最小可用底座（MUB）**：阶段 0 + 1 + 阶段 2 中的 Web、记忆、Docker 执行器、pack。约 3 个月，即可支撑编码、研究、运维三类场景。

---

## 6. 阶段 0：度量基线（P0）

### P0-1 评测运行器（`eval/` + `harness eval`）

- 新增 `eval/` 包：`Task`、`Check`、`RunResult`、`SuiteReport`、`Runner`。
- 新增 `cmd/harness/eval.go`：`-eval <suite-dir>`、`-eval-report <path>`、`-eval-parallel N`、`-eval-repeats N`。
- 运行方式：复制 fixture 到临时目录 → 执行 setup → 以子进程跑 `harness --mode json` → 收集事件、会话、diff → 执行 checks → 汇总。
- 失败分类：模型失败、工具失败、超时、预算、评测环境错误，分开统计。
- 验收：能对 10 个任务跑出稳定报表；同一任务重复 3 次结果可复现；报告含成本与 token。

### P0-2 运行时装配抽取（`runtime/`）

- 把 `cmd/harness/main.go` 的装配逻辑抽成 `runtime.Build(ctx, Options) (*Runtime, error)`：配置、provider、profile、工具、MCP、插件、权限、遥测、agent 组装。
- CLI、RPC、JSON、eval、未来的 serve 共用同一套装配。
- 验收：行为不变，e2e 全绿；`main.go` 显著变薄；新增一个入口不需要复制装配代码。
- 状态：已完成。装配与内置命令移入 `runtime/`，CLI 只保留参数解析与模式驱动；`go test ./...`、`-race`、RPC SDK 契约测试和离线回放均通过。

### P0-3 录制/回放（`llm/replay.go`）

- `Recorder` 包装 `llm.Provider`，按请求哈希记录响应事件、usage、耗时。
- `ReplayProvider` 按哈希匹配，支持同请求多响应顺序回放。
- CLI 增加 `-record` / `-replay`（调试用，不张扬）。
- 验收：一次 live 场景录制后，断网可完整回放；请求不一致时给出清晰错误。

### P0-4 轨迹与成本（`llm/pricing.go`、`trajectory/`）

- 模型价格表（input/output/cache read/write，USD/1M），支持配置覆盖。
- `Usage` 增加费用换算；报表、`/cost`、RPC `get_usage` 使用同一套计算。
- 轨迹 = 现有事件流 + 请求摘要 + 工具调用/结果 + 最终判定；先复用 `--mode json`，不新造协议。
- 验收：每个任务报表能拆出「模型费用 / 缓存节省 / 工具耗时」。

### P0-5 基准与模糊测试

- Go benchmark：上下文估算、压缩、工具调度、JSONL 分帧、归档解包、snappy。
- Fuzz：RPC 分帧、会话 JSONL、frontmatter、envsubst、插件归档、snappy、prompb。
- CI：bench 用 benchstat 记录趋势（不阻塞）；fuzz 每周定时 smoke。
- 验收：关键路径有基线数字；解析器在随机输入下不 panic。

### P0-6 `harness doctor`

- 检查：Go 版本、配置文件合法性、密钥是否存在（只显示名字）、provider 连通性（可选）、沙箱可用性、插件完整性、MCP 连通性、会话目录可写、磁盘空间。
- 输出人类可读 + `--json`。
- 验收：新用户按 doctor 提示能在 10 分钟内跑通第一个任务。

### P0-7 基线套件

- 先写 20 个任务：编码 10、研究 5、运维 3、数据 2。
- 每个任务至少一个程序化检查；开放式任务加 judge。
- 跑 3 次，产出 `docs/eval-baseline.md`。
- 验收：基线数字可复现；失败原因分类清楚。
- 状态：任务集已完成（编码 10、研究 5、运维 3、数据 2，全部程序化检查）。当前环境没有模型 key，真实模型数字尚未生成；复现命令和已完成的基础设施验证见 `docs/eval-baseline.md`。

---

## 7. 阶段 1：成功率内核（P0）

### P1-1 计划/待办工具（`tools/todo.go`）

- 工具 `todo`：`add` / `update` / `complete` / `remove` / `list` / `clear`。
- 条目字段：`id`、`content`、`status`（pending/in_progress/completed/blocked）、`priority`、`evidence`。
- 会话持久化：新增 `session.EntryTodo`，随会话树恢复；老会话缺该类型时忽略。
- 上下文注入：系统提示词只放使用规则；当前清单作为**尾部上下文块**注入，保持前缀缓存稳定。
- 事件：`todo_update`，供 TUI/RPC/评测消费。
- 提示词规则：多步骤任务必须建清单；同时进行不超过 1 项；完成一项立即更新；阻塞要写明原因。
- 验收：多步骤评测任务出现清单使用；会话恢复后清单不丢；每轮注入开销 <200 token。
- 状态：已完成。新增 `todo` 包与 `tools/todo.go`；`session.EntryTodo` 以元数据快照持久化，按分支恢复，fork 会带上 fork 点的计划；系统提示词只在工具激活时追加静态规则；当前清单作为 `<todo_state>` 尾部临时消息注入（不写入 history/session，压缩后注入）；`todo_update` 已接入 TUI renderer、RPC、JSON 输出和 SDK schema；评测报表新增 `todo_updates` / `planned_runs`。内置权限规则允许 todo，避免每次更新弹确认；子代理不暴露该工具。验证：`gofmt`、`go vet`、`go test ./...`、关键包 `-race`、`go build` 均通过；真实模型多步骤基线仍待 key。

### P1-2 验证闭环（`verify/`）

- profile 配置：

```json
"verification": {
  "mode": "before_settle",
  "commands": [
    {"name": "test", "command": "go test ./...", "timeout_seconds": 300},
    {"name": "vet", "command": "go vet ./...", "timeout_seconds": 120}
  ],
  "auto_detect": true,
  "max_attempts": 2,
  "on_failure": "continue"
}
```

- 自动探测：`go.mod` → `go test ./...`；`package.json` → `npm test`；`pyproject.toml`/`pytest.ini` → `pytest`；`Makefile` → `make test`。
- 触发点：`turn_end`（本回合有修改型工具时）与 `agent_before_settle`。
- 失败处理：把有界输出作为用户消息注入（不是工具消息：Anthropic/OpenAI 要求 tool 消息对应真实工具调用）；`agent_before_settle` 置 `Continue`；达到 `max_attempts` 后停止并输出明确诊断。
- 同一失败重复出现 → 判定无进展，提前停止，避免死循环。
- 验收：故意留一个失败测试，agent 必须在 settle 前发现并修复；修复不了时报告真实失败原因而不是假装完成。
- 状态：已完成。新增 `verify/` 包（生态探测、命令执行、有界反馈、事件订阅与每轮状态机）和 `config/verification.go`（严格校验，非法配置启动即报错）；runtime 在 `Build` 时装配，模型无法通过工具关闭；只有修改型工具结束才触发检查，只读工具与未修改运行不跑测试；`before_agent_start` 作为每轮运行重置边界（`agent_start` 会随 settle 续跑重复触发）；失败反馈为带 `<verification_result>` 标签的用户消息，单命令输出尾部 3000 字节、整条注入上限 7000 字节且 UTF-8 安全截断；达到预算或同一失败无进展时注入一次「不要声称完成」的最终警告，并发出 `phase: "final"` 的终止报告；`on_failure=report` 只报告不打断；命令复用 bash 的 OS 沙箱并响应运行取消。协议：`verification` 事件贯通 JSON/RPC/SDK schema，REPL/TUI 在 stderr 看到检查结果行；评测新增 `verification_runs` / `verification_failures` / `verified` / `verified_runs` 和 `-eval-verify`。文档：`docs/verification.md`、profile 字段与示例 `examples/agent-profiles/verified-coding.json`。验证：确定性假 provider 集成测试完整覆盖「失败 → 反馈 → 修复 → 通过」；全量单测/race/build 结果见提交记录；真实模型验收仍待 key。

### P1-3 运行守卫（`agent/guard.go`）

- 重复调用检测：`name + 规范化参数` 哈希，滑动窗口内出现 N 次（默认 3）且结果相同 → 注入一次提醒；再次出现 → 以 `StopReason=loop` 终止。
- 无进展检测：连续 M 轮（默认 4）没有文件修改、没有新信息、工具错误重复 → 提醒或终止。
- `Result.StopReason` 枚举：`completed` / `max_turns` / `budget` / `loop` / `stalled` / `aborted` / `error`。
- 事件：`guard_triggered`。
- 验收：mock provider 反复调用同一工具时，在有界轮数内终止且原因正确；评测显示浪费 token 下降。
- 状态：已完成。`agent/guard.go` 在每次 `Run` 内维护滑动窗口与无进展计数：签名是「工具名 + 规范化 JSON 参数 + 是否报错 + 结果内容」的 SHA-256，参数键顺序归一化；首次跨阈值只提醒，提醒后再次重复才以 `loop` 终止；连续 4 轮无成功修改且无新内容时提醒，下一轮仍无进展以 `stalled` 终止；用户新消息和验证反馈重置停滞计数；守卫状态跨 settle 续跑保留，但每次 `Run` 重置。`Result.StopReason` 覆盖 `completed` / `max_turns` / `budget` / `loop` / `stalled` / `aborted` / `error`，`agent_settled` 携带 `stopReason`；`guard_triggered` 事件贯通 JSON/RPC/SDK schema，REPL/TUI 显示一行提示；运行时默认开启，config/profile 的 `guard.enabled=false` 可关闭，直接嵌入 `agent` 包时保持显式；评测新增 `stop_reason` / `guard_reminders` / `guard_stops` / `stopped_runs`。文档：`docs/guard.md`。验证：确定性 mock provider 覆盖提醒、终止、参数归一化、不同结果不误报、进展/外部输入重置和完整循环的有界停止；全量单测/race/build 结果见提交记录；真实模型的 token 浪费下降仍待 key，不能声称已完成。

### P1-4 工具契约加固（`tools/schema.go`）

- 零依赖 JSON Schema 子集校验：`type`、`required`、`enum`、`minimum`/`maximum`、`pattern`、`items`、`additionalProperties`。
- 执行前校验；错误作为工具结果返回模型（含字段路径与期望），不是致命错误。
- `Tool` 增加 `Timeout`、`MaxResultBytes`；`Result` 增加 `Structured json.RawMessage`。
- 注册表统一包装：超时、截断（附 artifact 路径）、耗时与错误指标。
- 验收：坏参数得到模型可读错误；超长输出不撑爆上下文；单工具超时不影响整次运行。
- 状态：已完成。新增 `tools/schema.go`（零依赖 JSON Schema 子集校验，支持 `type` / `required` / `enum` / `minimum` / `maximum` / `pattern` / `items` / `additionalProperties`，空参数按 `{}`，一次最多 5 条错误，非法 schema 正则返回可读错误）和 `tools/limits.go`（默认 256 KiB、UTF-8 安全截断）。`Tool` 增加 `Timeout` / `MaxResultBytes`，`Result` 增加 `Structured` / `DurationMS` / `Truncated` / `OriginalBytes` / `ArtifactPath`；agent 在 `tool_call` hook 之后、检查点之前校验参数，超时按单次尝试生效且不重试，截断前把完整输出写入 runtime / 子代理共享的 artifact store；MCP `structuredContent`、进程扩展 `structured` 与 manifest 的 `timeout_ms` / `max_result_bytes` 均已桥接，Python/TypeScript SDK 和 extension/jsonout schema 同步。观测：`tool_execution_end`、JSON/RPC 结果携带耗时与截断字段，遥测新增 `pi.harness.tool.duration` 直方图及 span 属性。文档：`docs/tool-contracts.md`。验证：确定性测试覆盖坏参数不执行/不留检查点、hook 改写后校验、超时不重试且不终止运行、1 MiB 级输出截断并保留 artifact、结构化结果与遥测指标；全量验证结果见提交记录。真实模型对坏参数的自我修复率仍待 key，不能声称已完成。

### P1-5 Prompt 缓存（`llm/cache.go`）

- Anthropic：system、最后一个工具定义、最后一条稳定消息打 `cache_control: ephemeral`；可选 1h TTL。
- OpenAI：保持前缀稳定；支持 `prompt_cache_key` 的网关透传；禁止在 system 中注入时间戳等易变内容。
- 提示词布局：静态 system + 稳定工具顺序（已有排序）+ 动态尾部上下文块（todo/记忆/时间）。
- 报表：缓存读/写 token、命中率、节省费用。
- 验收：5 轮以上 Anthropic 运行缓存命中 ≥50%；成本报表可见节省；无成功率回退。
- 状态：已完成（真实模型验收待 key）。新增 `llm/cache.go`：`PromptCacheOptions`（enabled / ttl / prompt_cache_key / stable_messages）、`Usage.CacheHitRate`、`Usage.CacheSavingsUSD`（计入缓存写溢价，写入型运行可为负）。Anthropic 在 system、最后一个工具定义、最后一条稳定消息打 `cache_control: ephemeral`，`ttl:"1h"` 可选且不需要 beta header；message_start/message_delta 解析 `cache_creation_input_tokens` / `cache_read_input_tokens`。OpenAI 透传 `prompt_cache_key`（仅显式配置，避免严格网关拒绝未知字段），把 `prompt_tokens_details.cached_tokens` 和 DeepSeek 的 `prompt_cache_hit_tokens` / `miss_tokens` 归一化为「InputTokens 不含缓存读」。agent 在追加 todo 尾巴之前记录稳定消息数，断点不会落在每轮变化的上下文上；config/profile/runtime 默认开启、可关闭，profile 合并覆盖并传给子代理。评测报表新增每次运行的 `cache_hit_rate` / `cache_savings_usd` / `cache_savings_known`，任务与总结新增读写 token、命中率和节省；RPC `agent_end` 与 `get_session_stats` 同步缓存字段。文档：`docs/prompt-cache.md`。验证：确定性测试覆盖断点位置（含 todo 尾巴边界）、1h TTL、关闭时保持字符串 system、Anthropic/OpenAI 用量归一化、agent 边界、config/profile/runtime 校验和报表聚合；全量验证结果见提交记录。真实 Anthropic 5 轮 ≥50% 命中与无成功率回退仍待 key，不能声称已完成。

### P1-6 模型路由与降级（`llm/router.go`）

- profile 配置：

```json
"routing": {
  "primary": "claude-sonnet-5-5",
  "fallbacks": ["gpt-5.2", "deepseek-chat"],
  "utility_model": "claude-haiku-5-5",
  "max_usd_per_run": 2.0
}
```

- 能力过滤：上下文窗口、图片、工具调用、结构化输出、推理。
- 降级触发：连续的不可重试错误（配额、模型下线）或重试耗尽 → 下一个候选。
- 熔断：连续失败进入冷却，避免每次请求都撞墙。
- 工具模型：摘要、judge、记忆抽取、todo 规划默认走 `utility_model`。
- 验收：主 provider 模拟 503/配额耗尽时运行能降级完成；压缩不再用主模型烧钱。
- 状态：已完成（真实跨厂商流量待 key）。`config/routing.go` 提供 `primary` / `fallbacks` / `utility_model` / `max_usd_per_run`，profile 与全局块合并，显式 `model` 优先于 `primary`；`agent/fallback.go` 做能力过滤（窗口、图片、思考、工具）、先重试后降级（配额/下线/鉴权立即降级，429/5xx 重试耗尽再降级，请求错误不降级），流式失败不重试也不降级，降级成功后本次运行粘滞；`llm/health.go` 记录连续失败并在 2 次后冷却 60 秒，运行时共享同一 tracker；`llm.Model` 增加三态 `tools` / `structured_output`。每次决策发 `fallback` 事件；评测报表记录 `fallbacks` / `fallback_models`，RPC `get_session_stats` 返回 `fallbacks`，JSON 输出新增 `fallback` 记录。压缩与自动摘要走 `utility_model`（解析失败回退主模型），评测 judge 在 `check.model` / `task.model` 都未指定时使用它。USD 上限按每轮实际服务的模型累计估算费用，超限在下一轮前停跑并复用 `budget`。文档：`docs/routing.md`。验证：确定性测试覆盖配额立即降级、503 重试耗尽降级、400 不降级、冷却跳过、能力过滤、USD 停跑、utility 摘要与回退、config/profile/runtime 校验与优先级、评测/RPC/JSON 字段；真实跨厂商降级没有多 provider key，未验证。

### P1-7 结构化输出（`llm/structured.go`）

- `ChatRequest.ResponseSchema`；OpenAI `response_format: json_schema`、Gemini `responseSchema`、Anthropic 强制工具调用。
- `CompleteJSON(ctx, provider, req, schema, &out)`：校验 + 一次修复重试。
- 首批使用方：judge、计划生成、记忆抽取、工作流步骤。
- 验收：非法 JSON 触发一次修复；两次失败返回明确错误。
- 状态：已完成（真实模型验收待 key）。`tools/schema.go` 的校验器迁到新包 `jsonschema`（工具参数与结构化输出共用同一子集，工具侧变薄封装）；`llm.ResponseSchema`（name/schema/strict）三家映射：OpenAI `response_format: json_schema`，Gemini `responseMimeType` + OpenAPI 子集转换（类型大写、剔除 `additionalProperties`/`pattern`/混合 enum），Anthropic 合成 `structured_output` 工具 + `tool_choice`（并关闭 thinking，两者不兼容）。`llm.CompleteJSON` 追加 schema 说明消息，接受 tool_use 参数或文本 JSON（容忍代码围栏/说明），先 `jsonschema.Validate` 再解码；解析或校验失败做一次修复（回传模型输出与具体错误），两次失败返回 `ErrStructuredOutput`；传输错误不修复；网关拒绝原生字段（错误命中 `response_format`/`json_schema`/`structured_output`）时自动退回提示词模式重试一次；返回两次调用累计 Usage。能力过滤新增「声明 `structured_output:false` 的模型不接结构化请求」。首批接入：评测 judge 固定 `{pass,reason}` schema；初始计划生成走 `utility_model`（解析失败回退主模型），`planning.enabled`（默认开，profile 可覆盖）控制，agent 仅在 todo 工具激活、当前分支计划为空且是用户回合时调用一次，runtime 生成 2–8 步、规范化为 t1..tN 并写 session、发 `todo_update`，失败只告警。文档：`docs/structured-output.md`。验证：确定性测试覆盖合法/修复/两次失败、围栏提取、tool_use、网关降级、传输错误不修复、三家 wire、计划触发与失败不阻断、utility 模型与事件；全量单测/race/build 结果见提交记录。真实模型的结构化输出命中率与修复成功率仍待 key，不能声称已完成。

### P1-8 上下文效率

- `read` 结果缓存：mtime + 内容哈希；未变化时返回「未变化」而不是全文。
- 工具结果去重：窗口内相同结果引用前一次，不重复占上下文。
- 压缩优化：使用工具模型；增量摘要；摘要中显式保留 todo 状态与关键决策。
- 估算器校准：用录制请求的真实 usage 对比启发式误差，修正系数。
- 验收：多轮任务 token 消耗相对基线下降 20%；成功率不下降。
- 状态：已完成（离线验证；真实模型 20% 收益与成功率不降待 key）。`read` 在单次 run 内按绝对路径 + 规范化 offset/limit 缓存全文 SHA-256，未变化时只回一行 `unchanged: ...`（mtime/size 一并记录，哈希优先）；`tools.Tool.ResetRetained` 与 `Registry.ResetRetained()` 在 run 开始、自动压缩、请求被 artifact 或裁剪（`Result.Trimmed`/`Artifacts`）时清空，避免「未变化」指向已不在上下文的全文。`contextmgr` 在发送副本上做工具结果去重：同工具名 + 同内容 SHA-256、非错误、≥256 字节，后续副本替换为指向首个 `tool_call_id` 的引用；预算判断前去重，去重后达标就不触发压缩。会话与 `NewHistory` 始终保留全文，引用只存在于当次发送列表，压缩后不会悬空。压缩本身已走 utility 模型（P1-6）；本轮补增量摘要：历史以旧胶囊开头时不再重摘旧胶囊，只摘要新淘汰单元并与其合并，单块时一次调用；摘要/合并提示词要求保留决策、理由、路径、命令、错误与计划状态，胶囊附 `[Plan state at compaction]` 快照，下次合并前剥离旧快照；`Input.State` 由 agent 从 `Session.TodoContext()` 注入，实时 `<todo_state>` 仍每轮追加并优先。估算器包一层 `AdaptiveEstimator`：每次成功后用 `InputTokens+CacheReadTokens+CacheWriteTokens` 与上次 Build 的估算做 EWMA（α=0.2，限幅 0.8–1.6，估算 <256 tokens 不采样）；`/context` 暴露 `estimateScale`/`estimateSamples`，`context.estimate_calibration: false` 可关闭。离线确定性场景断言重复工具结果的请求估算下降 ≥20%。真实模型上「token 降 20%、成功率不降」需要 API key 与基线对照，尚不能声称；文档见 [context-governance.md](context-governance.md)。

---

## 8. 阶段 2：通用能力层（P1）

### P2-1 执行器抽象（`executor/`）

```go
type Executor interface {
    Name() string
    Workspace() string // 执行器命名空间下的工具根目录
    Run(ctx context.Context, req Command) (Result, error)
    ReadFile(ctx context.Context, path string) ([]byte, error)
    WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error
    Stat(ctx context.Context, path string) (FileInfo, error)
    Close() error
}
```

- 后端：`local`（现有行为）、`docker`（调用 docker CLI；工作区 bind mount；默认 `--network none`；CPU/内存限制）、`ssh`（ssh CLI + rsync 同步，P2-1b）。
- `bash`/`read`/`write`/`edit` 绑定到执行器与工作区根目录；本地行为不变。
- 验收：同一评测任务在 local 与 docker 上结果一致；取消时容器/远端进程被清理。
- 状态：已完成 local + docker（ssh 推迟到 P2-1b）。新增 `executor/`：`Executor` 接口、`Local`（宿主 `/bin/bash -c`，独立进程组，取消时整组 KILL）和 `Docker`（首次调用时 `docker run -d --rm --init --security-opt no-new-privileges --network none -v <workspace>:<mount> -w <mount>`，长驻一个容器；`Close` 时 `docker rm -f`）。容器内命令走 `/bin/sh -c`；`read`/`write`/`edit` 经 `docker exec` 执行，工具根目录是容器挂载点，因此模型看到的路径是 `/workspace/...`，宿主绝对路径不会泄漏到工具结果。写文件自动建父目录并 `chmod`；`Stat` 用 shell 内建判断目录 + `wc -c` 取大小，`stat -c` 可用时补 mtime/权限，缺失时不影响读取。取消时除杀掉 docker CLI 外，还会按 `AH_RUN_ID` 扫描容器 `/proc` 对继承标记的进程 TERM→KILL；`Close` 用 `docker rm -f` 删除容器，`--rm` 负责容器自身退出（harness 被 SIGKILL 时长驻容器可能残留，文档给出按 label 排查的命令）。配置：顶层 `executor`（backend/image/network/cpus/memory/docker/workspace），profile 同名块合并覆盖，默认 local；Docker 与 OS 沙箱互斥并在启动时报错。兼容性：本地执行器保持原有的无根目录主 agent 行为与子代理 symlink 安全路径解析；Docker 使用词法路径约束（容器根不是宿主路径，不能 EvalSymlinks）。测试：`executor/docker_test.go` 用测试二进制自身冒充 docker CLI，覆盖 run 参数（挂载、network none）、路径翻译、读写/stat、退出码、越界拒绝、取消和 rm；`executor/docker_integration_test.go` 在 daemon 与镜像可用时做 local/docker 对照，否则跳过且不自动 pull；`tools/executor_test.go` 验证工具路径策略、图片读取、read 缓存与 bash 退出码映射。已知边界：子代理与验证命令仍在宿主执行（与容器共享 bind mount，文件一致；启动时告警），Git/checkpoint 在宿主；容器内 root 创建文件的 UID 对齐未单独配置。文档：[executor.md](executor.md)。

### P2-2 后台进程工具（`tools/process.go`）

- 动作：`start` / `status` / `logs` / `stop` / `list`。
- 会话级进程表；输出环形缓冲 + artifact；会话结束清理。
- 用途：开发服务器、watch 模式、长构建。
- 验收：启动 dev server → 用 bash 请求 → 读日志 → 停止；异常退出可见。
- 状态：已完成（离线验证；真实模型与真实 Docker 场景待环境）。`executor` 增加可选能力 `ProcessStarter`：`StartProcess(ctx, Command, io.Writer) (Process, error)`，`Process` 提供 `PID` / `Wait`（退出码，被信号杀死为 -1）/ `Stop`。`Local` 用独立进程组（`setpgid`，不绑定启动 ctx，后台进程可超出工具调用存活），`Stop` 先 TERM 整组、ctx 到期后 KILL；`Docker` 让 `docker exec` CLI 在 harness 内长驻以保持输出流，`Stop` 先按 `AH_RUN_ID` 扫描容器 `/proc` 结束容器侧进程，再杀 CLI 进程组。`tools.ProcessManager` 是会话级进程表：id 为 `p1`、`p2`…（恢复会话时按已有 `pN.log` 续号），每个进程有 64 KiB 环形缓冲（`dropped` 标记）和 `artifact 目录/processes/pN.log` 完整日志（0600），单 run 最多 8 个同时运行。`start` 最多等 500ms 让立即失败的命令以「exited with code N」返回并附最近输出；`logs` 默认 80 行、可调至 1000；`status` 返回状态与日志路径，`list` 返回进程表，`stop` 返回最终状态。`Runtime.Close` 在关闭执行器之前停止所有进程（Docker 容器仍可执行清理）；`/resume` 切会话时 `Reset` 停掉并清空进程表。权限：`process` 的 `status`/`logs`/`list` 内置 allow，其余 ask；`start` 在 guard 中按 `bash` 规则再判一次并取更严格结果，因此 `rm -rf` 等内置 deny 无法借后台进程绕过，用户对 bash 的拒绝/确认也照样生效。OS 沙箱开启时 `start` 明确拒绝（否则会绕过沙箱），检查类动作仍可用。子代理不暴露 `process`（进程表属于父会话，子代理可能在不同 worktree）。测试：`executor/local_process_test.go`、`executor/docker_process_test.go`（假 docker CLI）覆盖输出/退出码/停止/启动 ctx 取消不影响进程；`tools/process_test.go` 覆盖立即失败可见、运行中日志/列表/停止、续号、上限、Reset、不支持后台的执行器、环形缓冲；`perm/perm_test.go` 覆盖内置规则与 bash 规则叠加。文档：[processes.md](processes.md)。

### P2-3 Web 工具（`tools/web.go`）

- `webfetch`：超时、大小上限、重定向限制、HTML→文本（零依赖状态机）、SSRF 防护（默认拒绝私网）、缓存。
- `websearch`：可插拔 provider（Brave/Tavily/SerpAPI），结果结构化并带引用。
- 不可信内容包裹：`<untrusted-web-content>`，系统提示明确「只当数据，不当指令」。
- 验收：研究套件能给出可核对的引用；注入用例被包裹且不改变工具策略。
- 状态：已完成（离线验证；真实 provider 与真实模型研究套件待 key）。新增 `web/`：`Fetcher` 用克隆的 `http.Transport`，在 `DialContext` 里解析目标并校验每个地址后才连接（`netip` 谓词 + 保留段前缀：0.0.0.0/8、100.64/10、192.0.0/24、198.18/15、240/4、fc00::/7、fe80::/10、ff00::/8），连接校验过的 IP 而非让解析器二次解析，因此 DNS rebinding 也绕不过；重定向逐跳走同一个 dialer，`CheckRedirect` 限制跳数并只允许 http(s)；标准代理变量指向的主机豁免（代理是运维配置，不是模型选的目标），`allow_private` 可显式放开供本地文档站。抓取默认 30s、2 MiB（`LimitReader` 多读 1 字节判截断）、5 次重定向；`Content-Type` 缺失时按开头嗅探（HTML / XML / 纯文本），`text/html` 走零依赖状态机 `HTMLToText`（块级换行、`<pre>` 保留空白、实体解码、`script`/`style`/`svg` 等 raw-text 丢弃、`<title>` 单独提取、裸 `<` 当文本），JSON 缩进，其余文本原样，二进制类型报错；成功页面运行内缓存 5 分钟（最多 64 条）。`web/search.go` 定义 `Searcher` 接口与 `braveSearch`（GET + `X-Subscription-Token`）、`tavilySearch`（POST + Bearer）、`serpAPISearch`（GET + `api_key`），结果规范化（丢空 URL、摘要压行、500 字符截断），非 2xx 带状态码与响应体前 256 字节。工具层 `tools/web.go` 提供 `webfetch`（`url`/`max_chars`）与 `websearch`（`query`/`count`），输出统一包在 `<untrusted-web-content>` 中并把文本里大小写不敏感的 `</untrusted-web-content>` 改写成 `&lt;/untrusted-web-content` 防止提前闭合；`tools.WebPromptRules` 在任一 Web 工具活跃时追加到系统提示（常量以保持前缀可缓存）。配置：顶层/`profile` 的 `web` 块（fetch: enabled/timeout_seconds/max_bytes/max_redirects/allow_private；search: provider/api_key/api_key_env/endpoint/count），profile 字段级覆盖全局；provider 配了但 key 缺失时不注册 `websearch` 并在 stderr 告警，未知 provider 启动报错。权限：内置 allow「web access」，用户规则可 deny 覆盖；`webfetch` 为只读、可并行。测试：`web/htmltext_test.go`、`web/fetch_test.go`（含私网拒绝时服务端零请求、地址清单、代理豁免）、`web/search_test.go`、`tools/web_test.go`（闭合标签防逃逸）、`config/web_test.go`、`runtime/web_test.go`、`perm/perm_test.go`。文档：[web.md](web.md)。已知边界：只按 UTF-8 解码；不执行 JavaScript；不跟随 meta refresh；搜索不自动抓正文。

### P2-4 记忆 v1（`memory/`）

- 记录模型：`{id, scope, kind, text, tags, source, created_at, expires_at, embedding?}`。
- 作用域：user / project / session；类型：fact / preference / decision / lesson。
- 存储：JSONL 分作用域 + 内存倒排索引；启动重建；可选 embedding（OpenAI 兼容接口）与扁平向量索引。
- 召回：BM25 × 0.6 + 时间衰减 × 0.2 + 作用域匹配 × 0.2，top-k，token 上限。
- 写入：`agent_settled` 后用工具模型抽取（结构化输出），去重、限额（每次 ≤5 条）。
- 工具：`memory_search` / `memory_write` / `memory_forget`；命令 `/memory` 查看与删除。
- 状态：已完成 v1（离线验证；真实模型「记忆提升后续 run 成功率」的对照待 key）。新增 `memory/`：`Record{ID,Scope,Kind,Text,Tags,Source,CreatedAt,ExpiresAt}`，scope 为 user/project/session，kind 为 fact/preference/decision/lesson，文本上限 500 字符；写入前拒绝 PEM、`sk-`、`ghp_`、`github_pat_`、`AKIA`、`xox*`、`AIza` 与 `api_key=/password:` 赋值形态，按「小写 + 折叠空白」哈希做作用域内去重。存储集中 `~/.harness/memory/`（目录 0700、文件 0600）：`user.jsonl`、`project-<git根哈希12位>.jsonl`、`session-<会话ID>.jsonl`；追加写入，删除与过期清理走临时文件原子重写（Windows 下先删后改名），损坏行跳过，每作用域默认上限 2000 条并淘汰最旧。索引为内存倒排：英文/数字按词，CJK 按单字 + 相邻二元组；BM25（k1=1.2、b=0.75）归一化为 `raw/(raw+1)`，时间衰减半衰期 30 天，作用域权重 session/project=1、user=0.8，总分 `0.6×BM25 + 0.2×衰减 + 0.2×作用域`，top-k 后按 token 预算（CJK 1/字、其他 4 字符/token）裁剪。召回在每次 run 开始时针对用户提示执行一次，结果格式化为 `<memory_context>` 瞬时尾部消息：`agent.Config.MemoryRecall` 钩子在 `RunWithImages` 里调用，`complete` 在 prompt 缓存稳定边界之后追加，不进入会话历史、压缩摘要或子代理。抽取订阅 `agent_settled`，仅 completed/max_turns、非中止、非子代理（`ext.AgentID` 为空）时触发；异步执行（90 秒超时，同一时间只跑一个，`Runtime.Close` 最多等 10 秒），用 `routing.utility_model`（不可用时退回主模型）结构化输出最多 5 条；输入只用用户/助手文本并剔除压缩胶囊，跳过工具结果，末尾 12000 字符；模型答案再过滤非法 scope/kind、敏感文本、批内重复、超过 240 字符的截断。工具层 `tools/memory.go` 提供 `memory_search`（只读，可并行）、`memory_write`、`memory_forget`（独占），活跃时追加静态 `MemoryPromptRules`；子代理 registry 移除三个记忆工具（session 作用域属于父会话）。`/memory` 支持列表（可按作用域）、搜索、按 id 删除。权限：search/write 内置 allow，forget 内置 ask，用户规则可覆盖。配置：顶层/profile `memory` 块（enabled、extract、dir、recall、recall_tokens、half_life_days、max_records），profile 字段级合并；非法值启动报错，目录不可创建只告警并禁用。会话切换（`NotifySessionChange`）时 `Manager.SetSession` 切换 session 作用域并重建该部分索引。未做：embedding/向量检索（按隐私与依赖取舍延后）、跨机器同步、自动过期（仅显式 `expires_at`）。测试：`memory/memory_test.go`（写入/去重/中文召回/删除/过期/敏感/上限/权限/会话切换/损坏行/token 预算/衰减）、`memory/extract_test.go`（过滤/上限/工具输出隔离/空对话/压缩摘要/尾部截断）、`tools/memory_test.go`、`agent/memory_test.go`（瞬时注入/历史不落盘/缓存边界）、`runtime/memory_test.go`（装配/配置/utility 模型/中止失败子代理跳过/会话切换）、`config/memory_test.go`、`agentprofile/profile_test.go`、`perm/perm_test.go`。文档：[memory.md](memory.md)。
- 隐私：默认按项目隔离；密钥/令牌模式拒绝入库；支持导出与删除。
- 验收：跨会话偏好召回 ≥80%；不同项目记忆不串；删除立即生效。

### P2-5 知识库/RAG v1（`knowledge/`）

- 摄入：文件/目录/URL → 按标题分块（约 800 token，15% 重叠）→ BM25 索引（可选 embedding）。
- 存储：项目 `.harness/knowledge/` 或用户目录；增量重建。
- 工具：`knowledge_search`（带路径/URL 与行号引用）、`knowledge_ingest`、`knowledge_list`。
- 验收：文档问答任务答案可追溯到原文；重建不重复计费。
- 状态：已完成 v1（离线验证；真实模型「文档问答并给出行号引用」待 key）。新增 `knowledge/`：`Chunk{ID,DocID,Path,URL,Title,Heading,StartLine,EndLine,Text}`；`ChunkDocument` 先按空行切块、Markdown `#` 标题维护标题路径（代码围栏内不识别标题、不按空行拆开），再按约 800 token（CJK 1 字/token、其他 4 字符/token）打包并保留 15% 重叠；超长段落按行、超长单行按字符窗口切，`start/end_line` 始终指向原文。存储默认 `~/.harness/knowledge/<git根哈希>/`（目录 0700、文件 0600）：`manifest.json` 记录来源、内容哈希、size/mtime、分片数与摄入时间；`docs/<docID>.jsonl` 每行一个分片；一次摄入结束才原子重写清单，分片文件先写临时文件再改名，损坏行跳过，分片文件缺失的清单项在启动时移除，清单损坏或版本更新则报错、运行时告警并禁用。摄入：文件按 size+mtime 快路径、再按内容哈希跳过；目录递归遍历并跳过 `.git`/`node_modules`/`vendor`/`build`/`.venv` 等目录、二进制扩展名与含 NUL 的文件、不跟随符号链接；URL 复用 `web.Fetcher`（SSRF 防护、重定向、超时、大小与 `webfetch` 一致；`web.fetch.enabled=false` 时禁用 URL 摄入），HTML 转文本后同样分块；`force` 强制重新分块。检索：`textutil` 与记忆共用分词（英文词、CJK 单字+二元组），索引正文、标题路径、文件路径与文档标题；BM25（k1=1.2、b=0.75）归一化为 `raw/(raw+1)`，无时间衰减；`path_prefix` 过滤，默认 5 条、最多 20 条，按 `knowledge.search_tokens`（默认 2000）裁剪且至少保留第一条。工具 `knowledge_search`/`knowledge_list` 只读、内置 allow，`knowledge_ingest` 独占、内置 ask（用户规则可覆盖）；检索结果包在 `<untrusted-knowledge>` 并转义闭合标签，活跃时追加静态 `KnowledgePromptRules`；子代理保留 search/list、移除 ingest。`/knowledge` 支持 list/search/ingest/remove，全部本地执行。配置顶层/profile `knowledge` 块（enabled、dir、chunk_tokens、chunk_overlap、max_file_bytes、max_docs、search_tokens），profile 字段级合并，`chunk_overlap` 用指针区分“未设置”与显式 0；非法值启动报错，目录不可创建告警并禁用。`/profile` 增加 knowledge 行。验收（离线）：临时语料摄入后检索命中，并断言命中摘录的 `路径:起-止行` 确实包含匹配词；同目录二次摄入全部跳过；修改后更新且旧文本不再命中；删除后搜索立即为空；不同项目按 git 根隔离；`max_docs` 满时拒绝新文档而非静默淘汰。未做：embedding/向量检索（按取舍延后）、PDF/Office 解析、网页爬取与定时刷新、目录重摄入时自动删除已消失文件；真实模型文档问答结果待 key。文档：[knowledge.md](knowledge.md)。

### P2-6 编码智能

- `repo_map`：`git ls-files` + `rg`；有 ctags 用符号，没有则按语言正则提取顶层声明；按 token 预算输出排序后的地图。
- `grep` 工具：优先 ripgrep，缺失时纯 Go 遍历兜底；结果含文件/行/上下文。
- `apply_patch`：统一 diff、上下文校验、按文件原子应用、失败清晰报错；保留 `edit`。
- 验收：编码套件相对阶段 1 再 +5pp；补丁冲突不产生半写文件。
- 状态：工具行为已离线验证；「+5pp」需要真实模型与 API key，尚未测量。执行层新增可选能力 `executor.ArgvRunner`：程序与参数直接交给 `exec.CommandContext`，不经过 shell，模型提供的搜索模式、路径不会被解释成 shell 语法；`Local` 与 `Docker` 都实现（容器内用 `docker exec -w ... -e AH_RUN_ID=... <id> argv...`，取消时按 marker 清理进程）。`Local.WriteFile` 改为同目录临时文件 + 改名，与 Docker 一致，写入中途失败不会截断原文件。`tools/grep.go` 三档后端：ripgrep JSON（`--json`，解析 match/context 事件）、容器内 `grep -r -n -E` 文本（手写扫描器切 `path:line:text` 与 `path-line-text`，不依赖 Go 不支持的反向引用）、宿主纯 Go 遍历（跳过 `.git`/`node_modules`/`vendor` 等目录、二进制与超过 4 MiB 的文件）；默认 100 条命中、上限 500，上下文 0–10 行（按窗口合并，远处匹配以 `--` 分隔），单行 400 字符截断，`path` 越界直接拒绝。`tools/repomap.go` 用 `git ls-files` 枚举（无 git 时容器 `find`、宿主遍历），ctags JSON → rg 逐语言正则 → 逐文件读取三级符号提取，支持 Go/Python/JS/TS/Rust/JVM/Swift/C/C++/C#/Ruby/PHP/Shell；README、清单与入口文件优先，再按路径深度与字母序；默认 4000 token（500–20000 可调），每文件最多 20 个符号，按文件缓存并由 `ResetRetained` 清空。`tools/patch.go` 解析多文件统一 diff（`a/`/`b/` 前缀、`/dev/null` 新建/删除、`new file mode`、行数校验、拒绝重命名/复制/二进制），先对整个补丁做规划再写入，因此任何冲突、歧义（±100 行窗口内匹配不唯一）或受保护路径都会零写入；LF 补丁可应用到 CRLF 文件并保留原行尾，识别 `\ No newline at end of file`，每个文件经 `WithFileMutation` + 执行器原子写，删除走 argv `rm -f --`。受保护路径：`.git`/`.ssh`/`.aws`/`.gnupg`/`.docker`/`.kube` 目录与 `.env*`、`id_rsa`、`id_ed25519`、`credentials`。三个工具接入主运行时（编码工具统一以执行器工作区为根，避免搜索或补丁越界）与子代理（按子工作区重新挂载）；权限内置 allow「code search and map」（grep、repo_map）与 ask「patch application」（apply_patch），`apply_patch` 为 `Exclusive`；任一工具活跃时追加静态 `CodePromptRules`。测试：`tools/grep_test.go`（三后端、glob/上下文/上限/忽略目录/二进制/非法正则）、`tools/repomap_test.go`（正则/ctags/rg、子目录、预算、缓存清理）、`tools/patch_test.go`（修改/新建/删除、冲突零写入、漂移、歧义、CRLF、末行、受保护与越界路径、重复与行数错误）、`tools/codeintel_test.go`（grep → repo_map → apply_patch → read 端到端）、`perm/perm_test.go`。文档：[code-intelligence.md](code-intelligence.md)。

### P2-7 领域 Pack（`pack/`）

- `pack.json`：

```json
{
  "schema_version": 1,
  "name": "research",
  "version": "0.1.0",
  "domain": "research",
  "profiles": ["research"],
  "plugins": ["web-tools"],
  "mcp_servers": ["browser"],
  "skills": ["citation-check"],
  "prompts": ["deep-research"],
  "permissions": "permissions.json",
  "evals": "evals/",
  "requires": {"binaries": ["rg"], "env": ["BRAVE_API_KEY"]}
}
```

- 命令：`harness pack init/list/validate/install/remove`；复用插件 registry、签名与 lockfile。
- 首批 pack：`coding`、`research`、`ops`、`data`、`docs`。
- 验收：新增一个 pack 不改核心代码；`harness doctor` 检查依赖；每个 pack 自带评测套件。
- 状态：已完成（离线验证；五个首批包的真实模型 smoke 评测待 key）。新增 `pack/`：`Manifest` 严格解析（`schema_version`、名字/域名正则、semver 复用 `plugins.ParseVersion`，未知字段报错），`Validate` 逐项检查 profile 文件（文件名与 `name` 一致）、skill/prompt 名字确实可加载、权限文件可解析、eval 目录至少有一个任务、`requires` 名字合法；`safeJoin` 同时做词法越界与 `EvalSymlinks` 后的越界拒绝，manifest 里的相对路径不能借符号链接逃出 pack。`pack init` 生成 pack.json、profile、skill、prompt、evals 目录和 README，目标目录非空时拒绝。安装根为 `~/.harness/packs/`：`InstallLocal` 校验后复制（拒绝符号链接与特殊文件，目录树上限 64 MiB），`InstallRemote` 复用插件 `Catalog.Resolve`/`FetchArtifact` 与签名/发布者策略，解包后要求 `pack.json` 在根或唯一顶层目录，且清单的 name/version 与 registry 条目一致；registry 返回多个 artifact（即声明了依赖）时直接拒绝，不做半安装。`installTree` 先写暂存目录、计算 `plugins.TreeDigest`，再备份旧树、换入新树、原子写 `packs.lock.json`，任一步失败都回滚；`List`/`Inspect`/`Verify` 校验目录存在、清单 name/version 与摘要，额外目录单独告警，`Remove` 只删 lock 中记录的名字。CLI 为 `harness pack init/validate/install/list/remove/eval`，在 `flag.Parse` 之前按 `os.Args[1]` 分派，所以不需要 provider 或会话；远程安装复用 `-index` 与 `HARNESS_PLUGIN_INDEX`、`-allow-unsigned` 和发布者信任库。运行时新增 `Options.Pack` / `-pack` / `HARNESS_PACK`：`pack.Resolve` 支持安装名和目录路径，`resolveProfile` 在 selector 为空时取 pack 同名或唯一 profile，selector 命中 pack profile 时直接加载，否则回落到普通 user/project profile；`applyProfile` 把 manifest 的 skills/prompts/plugins/MCP 与 profile 取并集并追加 pack 的资源目录，`nil`=自动发现、显式空=全不要的语义保持不变；pack 权限规则插在用户/项目规则之后、内置规则之前，并带 `Pack` 标记以免被“允许写入此路径”回写到用户权限文件。启动时缺失二进制/环境变量只告警；`harness doctor` 新增 `packs` 检查，摘要/清单/版本/目录漂移和缺二进制为 fail，未记录目录与缺环境变量为 warn；`/profile` 与 RPC `ProfilePayload` 增加 pack 名、版本和路径。评测新增 `eval.Options.ExtraArgs`，在子进程 `-profile` 之后、`--` 之前追加参数，`harness pack eval` 用它传 `-pack <绝对目录>`。首批 `packs/coding|research|ops|data|docs` 各含 pack.json、profile、SKILL.md、prompt、requires 和一个自包含 smoke eval；ops 额外带只读诊断的 bash allow 规则；coding profile 启用编码工具与自动验证。未做：市场 UI、跨 pack 依赖、多版本共存、内置 MCP 定义、自动安装插件或放宽权限、pack 独立签名格式。测试：`pack/pack_test.go`（init、严格校验、本地安装/摘要/移除/篡改、远程本地 registry 安装、拒绝依赖、requires）、`runtime/pack_test.go`（profile 选择、skills/prompts 叠加、显式空列表、权限顺序与标记）、`cmd/harness/pack_cli_test.go`（init/validate/install/list/remove、doctor、坏 pack）、`eval/run_test.go`（ExtraArgs 到达子进程）。文档：[packs.md](packs.md)。

### P2-8 文档能力（可选）

- PDF 文本抽取调用 `pdftotext`/`mutool`；页面渲染调用 `pdftoppm` 配合视觉模型；Office 通过声明依赖的 Python pack。
- 缺失依赖时给出明确安装指引，不静默失败。
- 验收：文档套件可用；doctor 能提前发现缺工具。
- 状态：已完成（离线验证；真实 pdftotext/pdftoppm 与真实模型文档套件待装有 poppler 的机器）。新增 `tools/document.go`：单一 `document` 工具，`action=extract|render`；按魔数识别 PDF、ZIP/OOXML 与旧版 OLE，不信任扩展名。PDF 文本优先 `pdftotext -q -enc UTF-8 ... -`，再 `mutool draw -F txt`；页面渲染优先 `pdftoppm -png -r <dpi> -f n -l n -singlefile`，再 `mutool draw -F png`；每页单独调用，任何一页失败都不返回部分图像。后端探测在本地执行器用 `exec.LookPath`，Docker 执行器用容器内 `command -v`（宿主装了工具不代表镜像里有）；缺失时错误信息带 macOS `brew install poppler`、Debian/Ubuntu `apt-get install poppler-utils`、Fedora `dnf install poppler-utils` 与 Docker 提示，不静默返回空文本。渲染临时目录本地用 `os.MkdirTemp`，容器用 `mktemp -d /tmp/...`，读完经执行器 `ReadFile` 取回 PNG，再用 `ArgvRunner rm -rf` 或 `os.RemoveAll` 清理；模型参数始终以 argv 传递，不经过 shell。OOXML 用标准库 `archive/zip` + `encoding/xml` 在进程内解析（偏离原计划的 Python pack，换取零依赖与离线可用）：DOCX 读 `word/document.xml` 的 `w:t`/`w:p`/`w:tab`/`w:br`，PPTX 按 `slideN.xml` 数字排序输出分段文本，XLSX 解析 `sharedStrings.xml` 与 `sheetN.xml`，按单元格 `r` 属性对齐列、支持共享字符串/内联字符串/布尔值，输出 TSV；单个 part 8 MiB、总计 32 MiB 上限防 zip bomb。限制：文件 64 MiB、文本 100k 字节（UTF-8 安全截断）、单次最多 8 页、dpi 72–200（默认 110）、图像总量 20 MiB、90 秒超时；空文本提示扫描件需 OCR，旧版 `.doc/.xls/.ppt` 提示先转换。工具只读，内置 allow「document inspection」；运行时与子代理都按各自工作区重新挂载；活跃时追加静态 `DocumentPromptRules`。`harness doctor` 新增 `documents` 检查：文本与渲染后端都有为 ok，缺一为 warn（说明缺文本还是渲染），全无为 warn 并给出安装提示，Office 提取不受影响；不把 pdftotext 写进 pack 的 `requires`，避免只装 mutool 的机器被误判失败。`packs/docs|research|data` 的 profile 增加 `document` 工具，docs 的 skill/prompt 更新。新增 `evals/docs-core` 两个任务：`pdf-extract`（两页 PDF，setup 在缺 pdftotext/mutool 时直接失败并打印安装方式）与 `ooxml-extract`（DOCX，离线可跑），各重复 3 次；`eval/suites_test.go` 的任务矩阵更新为 22 个。测试：`tools/document_test.go`（虚假 pdftotext/pdftoppm/mutool、注册表外后端缺失、dpi 钳制、页数上限、路径越界、空文本 OCR 提示、DOCX/PPTX/XLSX、非法 zip、旧版 OLE、非 PDF 渲染拒绝）、`perm/perm_test.go`、`cmd/harness/doctor_test.go`。文档：[documents.md](documents.md)。

---

## 9. 阶段 3：平台化与治理（P2）

### P3-1 `harness serve`（HTTP/SSE）

- 端点：`POST /v1/runs`、`GET /v1/runs/{id}/events`（SSE）、`POST /v1/runs/{id}/abort`、`GET /v1/runs/{id}`、`GET/POST /v1/sessions`、`POST /v1/approvals/{id}`、`GET /healthz`、`GET /metrics`。
- 鉴权：Bearer token；默认绑定 `127.0.0.1`；审批通过事件流 + 回调完成，而不是 fail-closed。
- 提供 OpenAPI 文档；Docker 镜像。
- 验收：一个 Web 客户端能完成「发起任务 → 流式看事件 → 审批 → 拿结果」。

### P3-2 MCP server 模式

- `harness mcp-serve`：把选定工具或一个 `ask_harness` agent 工具通过 MCP 暴露给其他宿主。
- 工具白名单显式配置；默认不暴露 `bash`。
- 验收：Claude Desktop 等宿主可调用并收到流式进度。

### P3-3 工作流引擎（`workflow/`）

- JSON 工作流：步骤、依赖、角色、输入映射、重试、超时、审批门、校验门、产物。
- 持久化运行状态；支持恢复、取消、并发；事件流与评测打通。
- 内置模板：plan→execute→verify→review；按文件 map-reduce；maker-checker。
- 验收：三步工作流在进程重启后能恢复；审批门会阻塞。

### P3-4 可观测性 2.0

- 在 `pi.harness.*` 之外增加 OTel GenAI 语义约定：`gen_ai.system`、`gen_ai.request.model`、`gen_ai.usage.*`、`gen_ai.tool.name` 等。
- 内容采集默认关闭；开启时按 schema 脱敏。
- `harness trace <file>` 生成 HTML 轨迹查看器；评测报表可视化。
- 审计日志：权限决定、工具调用、插件加载、信任变更，追加写入，可选哈希链。
- 验收：通用 OTel 后端能看到模型与工具 span；审计覆盖 100% 工具调用。

### P3-5 安全加固

- 密钥：`secret://` 引用；支持钥匙串、1Password CLI、Vault；日志/遥测/轨迹统一脱敏。
- 出网策略：域名 allowlist；`webfetch` 与沙箱网络开关联动。
- 提示注入：不可信内容标记、来源标签、动作审批策略；红队评测集常态化。
- 插件：吊销列表、版本新鲜度/防回滚、SBOM。
- 沙箱：容器后端优先；Windows 后续（WSL/AppContainer）。

### P3-6 性能与规模

- 启动：MCP/插件并行连接、懒加载。
- 服务：多运行并发、连接池、资源限额。
- 基准纳入 CI 趋势；大仓库/长会话压测。

---

## 10. 阶段 4：生态（持续）

- Pack registry 与市场：搜索、安装、评分、签名。
- 评测榜单：不同模型/配置在同一任务集上的成功率、成本、时延。
- 自改进 skill：从成功轨迹中提炼流程，生成 SKILL.md 草案，人工审核后入库。
- A2A 协议与多 agent 协作；多租户云服务（最后做）。
- Windows 沙箱、WASM 插件。

---

## 11. 优先级与依赖

### 11.1 优先级矩阵

| 工作包 | 影响 | 成本 | 依赖 | 阶段 |
|--------|------|------|------|------|
| 评测运行器 | 极高 | 中 | 无 | 0 |
| 录制/回放 | 高 | 低 | 无 | 0 |
| 运行时抽取 | 高 | 中 | 无 | 0 |
| 成本/轨迹 | 高 | 低 | 无 | 0 |
| 计划/待办 | 极高 | 低 | 无 | 1 |
| 验证闭环 | 极高 | 中 | 评测 | 1 |
| 运行守卫 | 高 | 低 | 无 | 1 |
| 工具校验 | 高 | 中 | 无 | 1 |
| Prompt 缓存 | 高 | 中 | 无 | 1 |
| 模型路由 | 高 | 中 | 无 | 1 |
| 结构化输出 | 中高 | 低 | 无 | 1 |
| 执行器 | 高 | 高 | 运行时抽取 | 2 |
| Web 工具 | 高 | 中 | 无 | 2 |
| 记忆 | 高 | 高 | 无 | 2 |
| 知识库 | 中高 | 中 | 记忆基础设施 | 2 |
| 编码智能 | 高 | 中 | 无 | 2 |
| Pack | 极高 | 中 | profile/插件/评测 | 2 |
| HTTP serve | 高 | 高 | 运行时抽取 | 3 |
| 工作流 | 中高 | 高 | serve/评测 | 3 |
| OTel/审计 | 中 | 中 | 无 | 3 |
| 安全加固 | 高 | 高 | 无 | 3 |

### 11.2 关键依赖链

```text
评测运行器 ─┬─> 验证闭环 ─> 成功率评估
            ├─> Prompt 缓存/路由效果验证
            └─> Pack 的领域评测

运行时抽取 ─┬─> 执行器
            ├─> HTTP serve
            └─> 工作流

记忆 ─> 知识库（共享索引/存储原语）
```

---

## 12. 近两周执行清单（可直接开 issue）

### 第 1 周

1. `eval/` 包骨架：`Task`、`Check`、`Runner`、报表类型；单测。
2. `cmd/harness/eval.go`：子进程运行 + 工作区准备 + command/file 检查。
3. 录制/回放：`llm/replay.go` + `-record` / `-replay`。
4. 成本表：`llm/pricing.go` + 报表字段。
5. 20 个基线任务集跑通，产出第一份报表。

### 第 2 周

6. 10 个编码任务 + 5 个研究/运维任务；`docs/eval-baseline.md`。
7. `harness doctor` 最小版。
8. `runtime/` 抽取第一版（先搬配置与 agent 装配）。
9. 验证闭环原型：profile 配置 + `agent_before_settle` 钩子。
10. 复盘：基线数据、失败分类、阶段 1 任务排序。

---

## 13. 风险与取舍

| 风险 | 说明 | 对策 |
|------|------|------|
| 零依赖约束 | RAG、PDF、容器 SDK 都会引入重依赖 | 核心零依赖；外部能力走 CLI/子进程/可选 pack |
| 评测过拟合 | 针对任务集调提示词，真实任务不涨 | held-out 集；定期换题；judge 人工校准 |
| 缓存与压缩冲突 | 压缩会移动缓存断点 | 压缩后用尾部块重建断点；监控命中率 |
| 验证命令慢/不稳定 | 测试套件可能几分钟或 flaky | 超时、重试、隔离 flaky 用例，只把稳定命令放进必跑 |
| 记忆隐私 | 跨项目泄漏或密钥入库 | 作用域隔离、模式拒绝、可删除、默认关闭自动捕获 |
| 范围蔓延 | 每个领域都想内置 | pack 机制；内核只加通用原语 |
| 多 agent 过早 | 协调成本高于收益 | 单 agent 成功率达标前不投入 |

---

## 14. 需要拍板的决策

1. **零依赖边界**：是否坚持核心 `go.mod` 为空？建议是。外部能力用 CLI/子进程/pack。
2. **首个领域**：编码优先，还是研究/数据优先？建议编码优先——评测最容易程序化，能最快建立成功闭环。
3. **服务化时机**：建议阶段 3 再做 HTTP serve；阶段 1/2 先保证单机成功率。
4. **评测任务来源**：手写 + 真实失败案例沉淀；是否引入外部基准（如 SWE-bench 子集）？
5. **模型策略**：是否接受「Anthropic 优先优化缓存与工具调用，其他 provider 保持兼容」？建议是。
6. **兼容承诺**：RPC/JSON schema 是否从现在起只做加法？建议是，并写入 `docs/`。

---

## 15. 完成定义（整体）

当以下条件同时满足，可以认为「万能 agent 底座」第一阶段达成：

- 五个领域套件都有基线、回归门和公开报表；
- 编码套件 pass@1 ≥70%，研究/运维/数据 ≥60%，相对基线提升可复现；
- 每个成功任务成本相对基线下降 ≥30%；
- 失控运行（循环、超预算、无进展）有检测、有诊断、可终止；
- 新领域 pack 可在 2 人日内上线，核心代码零改动；
- 安全红队套件零越权、零泄漏；
- `go test ./...`、`-race`、评测确定性套件、bench/fuzz smoke 全部常绿。

---

## 附录 A：建议新增的目录结构

```text
eval/                评测任务、运行器、检查器、报表
runtime/             统一装配：CLI/RPC/JSON/eval/serve 共用
trajectory/          轨迹与回放（或并入 jsonout）
verify/              验证闭环扩展
memory/              记忆存储、召回、抽取
knowledge/           文档摄入、索引、检索
executor/            本地/容器/远程执行器
pack/                领域能力包清单与安装
workflow/            持久化工作流引擎
serve/               HTTP/SSE 服务（阶段 3）
```

## 附录 B：与现有模块的关系

| 新模块 | 复用 | 不重复造 |
|--------|------|----------|
| `runtime/` | `agentprofile`、`config`、`ext`、`plugins`、`mcp` | 不复制装配逻辑 |
| `eval/` | `jsonout`、`session`、`llm` | 不新造事件协议 |
| `verify/` | `ext` 事件、`tools` bash | 不做第二套执行器 |
| `memory/` | `session` 目录约定、`llm` 结构化输出 | 不引入数据库 |
| `executor/` | `sandbox`、`tools` 接口 | 不改变本地默认行为 |
| `pack/` | `plugins` registry/签名/lock | 不做第二套信任体系 |
| `workflow/` | `orchestrator`、`session` | 不做图灵完备 DSL |

---

## 附录 C：第一个里程碑的验收脚本（示意）

```bash
go build ./...
go vet ./...
go test ./...

# 确定性评测（回放，不联网）
./bin/harness -eval ./evals --replay ./evals/recordings --eval-report /tmp/eval.json

# 对比基线
go run ./cmd/eval-diff -baseline docs/eval-baseline.json -current /tmp/eval.json
```

> 注：`eval-diff` 是阶段 0 要新增的小工具；在它出现之前，用报表里的 JSON 字段人工对比。

---

*本计划是路线图，不是承诺。每个阶段结束都应重新评估：基线是否更新、优先级是否变化、是否有更便宜的路径。*
