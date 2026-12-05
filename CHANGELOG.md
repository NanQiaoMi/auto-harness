# Changelog

本文件记录 auto-harness 的所有值得注意的改动，格式遵循
[Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循
[Semantic Versioning](https://semver.org/lang/zh-CN/)。

条目全部取自真实 git 历史（`git log --oneline --no-merges`、`git tag`），
每条末尾括号里的短哈希就是出处提交，可以逐个 `git show` 复核。
`docs/**` 与测试类提交通常合并进对应功能条目，不单列。

> **版本策略摘要**（完整规则见 [docs/versioning.md](docs/versioning.md)）
>
> - 用语义化版本，但当前处于 **0.x**：**破坏性变更走 minor**（`0.MINOR.0`），
>   修复与兼容新增走 **patch**（`0.MINOR.PATCH`）。
> - 算 breaking 的东西：配置格式与键语义、会话与历史格式、RPC 方法/事件与 SDK schema、
>   CLI 参数与默认值、审计日志格式与哈希链、插件 manifest 与 lock、工具输出契约。
> - 发版流程由 `scripts/release.sh <version>` 负责（R3-3 入库，R6-2 起用 `-ldflags -X`
>   注入 `version.Version`）；产物写 `dist/`，tag 与发布由所有者执行。
> - **版本号已定为 `v0.3.0`（2026-12-03 所有者确认）。** 版本号只写一处：
>   `version/version.go` 的 `version.Version`（见 R6-2）。

## [Unreleased]

> 尚未发版。下一版按 [docs/versioning.md](docs/versioning.md) 的规则编号：
> 破坏性变更升 minor，修复与兼容新增升 patch。

## [0.3.0] - 2026-12-05

`v0.1.6`（2026-11-19）之后的首次发布，按 [docs/versioning.md](docs/versioning.md)
的规则取 minor。区间 `v0.1.6..c7c76a8` 共 149 个非合并提交
（`git rev-list --count --no-merges v0.1.6..c7c76a8`）：12 月 3 日定版时的
`v0.1.6..8997247`（125 个）加上之后的 #52–#71（24 个，R6-2 至 R6-19）。
tag 打在包含本节的合并提交上。

### Added

- **评测基线（P0 / P0-7）**：eval runner、任务发现、程序化校验、JSON/Markdown 报告，
  任务在隔离配置与隔离工作区里跑；provider 录制/回放、本地价格估算、`harness doctor`；
  parsing / RPC / session / archive / snappy / prompb 的基准与 fuzz 目标，加一个每周 fuzz workflow
  （`a114b7a`）。
- **20 任务评测基线套件（P0-7）**：7 个编码任务（nil map、context 取消、字符串归一化、LRU 淘汰、
  并发、CSV 解析、HTTP 超时）、5 个本地调研、3 个运维、2 个数据任务，全部带程序化校验与 3 次重复；
  另有一个钉住任务发现与 10/5/3/2 领域矩阵的仓库级测试（`f235ecf`）。
- **运行时装配抽离**：`runtime.Build` 统一了 config / provider / session / tool / extension /
  permission / MCP / agent 的组装，REPL、RPC、JSON 与 eval 共用同一条装配路径（`a114b7a`）。
- **评测矩阵与门（M10 / M11）**：任务 × profile × 重复次数的矩阵、对已记录基线的门、榜单；
  每个 pack 的评测任务、pack 索引、`harness skill draft`（把一次失败变成可审阅的技能草案）；
  CI 增加 eval-gate 与 bench 两个 job（`50a6aa6`）。
- **验证闭环（P1-2）**：工作区改动后跑项目自身的检查，把有界的失败信息在 run 结束前喂回模型；
  含生态探测、带超时/取消/bash 沙箱的命令执行、输出尾部截断、带尝试预算与「无进展即停」的
  单 run 状态机；config/profile 的 `verification` 块、JSON / RPC / SDK 里的 verification 事件、
  `-eval-verify`（`ada3e82`）。
- **运行守卫（P1-3）**：检测重复工具调用与无产出回合——首次越线注入提醒，再次重复则以
  `StopReason=loop` 或 `stalled` 停止；**runtime 里默认开启**，可按 config/profile 调整；
  `agent_settled` 携带 `StopReason`，`guard_triggered` 事件贯通 JSON / RPC / SDK schema，
  eval 报告输出 `stop_reason`、`guard_reminders`、`guard_stops`、`stopped_runs`（`5d12785`）。
- **工具契约（P1-4）**：参数校验、超时、结果上限与结构化工具输出（`c9b0a22`）。
- **Prompt 缓存（P1-5）**：缓存 key 是前缀的精确字节，渲染顺序固定为 tools → system → messages，
  任何字节变化只让它之后的缓存失效；命中的 token 按缓存读取价计费，并且同样计入 run 预算（`04796ab`、`b906c5d`）。
- **模型路由与降级（P1-6）**：`primary` / `fallbacks` / `utility_model` 与预算进配置——主模型配额耗尽、
  下线或鉴权失败时换后备，压缩与 judge 这类后台调用走独立的 utility 模型（`3a9eff0`）。
- **结构化输出（P1-7）**：契约前移到 provider——`llm.ChatRequest.ResponseSchema` 能用原生约束就用，
  不能用就退回提示词；解析与校验始终在本地执行，失败还有一次定向修复（`dd6c0d1`）。
- **上下文效率（P1-8）**：`read` 对「未变区间的重复读取」回一个短的 `unchanged` 标记（按路径+区间做键，
  用文件 SHA-256 校验，run 开始、自动压缩后、请求被 artifact 化或裁剪后都会失效）；
  相同工具结果以「引用首份」的形式发出（去重只作用于出站副本，转录与持久化历史保留全文）；
  压缩时把上一份 capsule 前推，只摘要新增的丢弃单元（`0879ad0`）。
- **执行器（P2-1）**：本地与 Docker 执行器（`2da962f`）；SSH 后端（把工作区 rsync 上去、在远端执行、
  把结果取回）与每个后端的能力矩阵，让工具层按能力降级而不是在运行时才发现「这里没有后台进程」；
  另有可移植性说明、规模基准和远端后端共用的 shell 助手（`4c77821`）。
- **后台进程工具（P2-2）**：开发服务器、watch、长构建的起停与输出读取（`0474ee6`）。
- **Web 工具（P2-3）**：`webfetch` 与 `websearch`，含私有地址与回环地址拒绝（`b34e45b`）。
- **记忆系统（P2-4）**：跨会话的耐久笔记（`308f3f9`）。
- **知识库（P2-5）**：可追溯的本地文档检索（`54f5c63`）。
- **编码智能（P2-6）**：仓库地图、内容检索与补丁应用（`80f9957`）。
- **Domain packs（P2-7）**：可安装的领域包与 `-pack` 参数（`34d6c9a`）。
- **环境探测（M1）**：把「这台机器能做什么」变成报告——shell、语言生态、容器运行时、沙箱后端、
  git、网络、执行器能力矩阵；报告进系统提示的 `<environment>` 块，也进 `harness env` 与 `harness doctor`（`08310f2`）。
- **声明式工具与自编写（M2 / M3）**：工具可以只是一份清单——`toolspec` 校验、`toolsmith` 安装、
  `runtime/declarative_tools.go` 让它与内建工具走同一套权限、超时与输出规则；`harness plugin init`
  生成可跑通的插件骨架；`tool_forge` 让一次 run 自己写、自己校验、自己安装一个工具；
  另有 `document` 工具（PDF 文本/页、OOXML 抽取）及其 doctor 检查（`aa3f18c`）。
- **服务化（M5 / M6 / M7）**：把一次 run 暴露成 HTTP 服务（SSE 事件、审批走同一条连接、单进程单用户、
  鉴权交给网关）；把 harness 自己作为 MCP server 提供；耐久工作流定义（每步可绑 profile）与
  A2A 消息/流式子集（`6836b13`）。
- **安全治理（M8 / M9）**：按哈希链串起来的只追加决策日志；`secret://` 引用解析，并对每个事件做脱敏；
  带 `gen_ai` 属性的 span 导出；网络工具的出网 allow/deny 策略（首跳 URL 与每一次重定向）；
  插件吊销列表、SBOM 生成与供应链校验；权限裁决写进审计日志，调用方可以注入自己的 approver（`39dd835`）。
- **多模态输入（阶段一）**：图片输入与全链路闭环，`-image` 可重复（PNG / JPEG / WebP / GIF）（`dce09f6`，#1）。
- **SDK（阶段二）**：协议 schema 版本化，Go / Python / TypeScript 三份零依赖 SDK（`a4f7a40`，#2）。
- **可替换内核层与并行只读工具**：kernel 层可替换；只读工具可以并行（`e93164b`）。
- **分支感知的任务计划工具**：任务计划可以按分支组织（`60ebff2`）。
- **工具调用重试与 run 预算**：可重试的工具调用会重试，一次 run 的 token 消耗有上限（`b906c5d`）。
- **`harness eval compare`（R6-3）**：逐任务对比两份评测报告，列出修好、退化、仍失败、仍通过，
  退化排在最前；`--gate` 在缺少逐任务明细时直接判失败，不退回比总数。报告新增可选字段
  `runs[].run_id`、`tasks[].failed_run_ids` 与矩阵报告的 `tasks` 数组，旧报告照常读取（`c2759c8`，#55）。
- **`harness skill draft --from-report --failed`（R6-4）**：从评测报告里每个失败任务的轨迹起草一份技能草案，
  写到 `docs/skill-drafts/`，frontmatter 带来源；解析符号链接后检查路径，草案永远写不进技能安装目录；
  没有可用轨迹的任务跳过并说明原因；正文先过脱敏（`7cfe829`，#57）。
- **评测保留失败轨迹（R6-9、R6-5）**：失败 run 的 `--mode json` 事件流写到报告旁的
  `traces/<run_id>.jsonl`（矩阵为 `traces/<suite>/<run_id>.jsonl`），落盘前逐字符串脱敏，
  文件 0600、目录 0700；`skill draft --from-report` 因此可以端到端使用（`d75b166`，#61）。
- **插件加载耗时基准（R6-1）**：`BenchmarkPluginLoad` 走生产加载路径，分开报告冷启动与热加载中位数；
  3–5 个插件热加载 26–46ms（原生）/ 154–256ms（python3），低于 300ms，加载保持串行，R2-8 关闭（`2e24a26`，#59）。

### Changed

- **破坏性**：运行守卫默认开启，一次 run 现在可能因为重复调用/无产出而被提前停止，
  并带出 `StopReason=loop|stalled` 与 `guard_triggered` 事件（`5d12785`）。
- **破坏性**：`read` 对未变区间的重复读取返回 `unchanged` 短标记、相同工具结果以引用形式
  发出——直接解析工具输出做下游处理的客户端需要适配（`0879ad0`）。
- **破坏性**：插件安装默认拒绝装回旧版本，要降级必须显式 `-plugin-allow-downgrade`（`39dd835`）。
- RPC 事件现在透传原因字段，重试记录能自己解释清楚（`6d95bf5`）。
- 并行只读路径保留 hook 改写过的参数——以前并行路径会用回改前的原始参数（`3ec977f`）。
- Linux 上的插件子进程可以用 Landlock / seccomp 原生沙箱收住，并按插件给最小权限（`a39e8cb`，#3）；
  插件子进程的 OS 沙箱收束（`9c17698`）。
- **数据格式**：审计日志新增 `kind:"audit"` / `action:"prune"` 记录
  （删旧代之前写下被删的序号范围与锚点哈希），`verify` 报告新增 `prune_seq` 与
  `legacy_prune`。按未知 `kind` 忽略即可的读取方不受影响；把 `kind`/`action` 当固定枚举、
  或按「条目数 = 事件数」计数的消费方需要适配（R5-2，`d3253c0`）。
- 版本号收成一处（R6-2）：`version.Version`（零依赖的 `version` 包）是唯一来源，
  `harness -version`、`llm.UserAgent`、遥测 resource/scope 与 MCP client/server 握手都读它；
  `scripts/release.sh` 用 `-ldflags -X github.com/NanQiaoMi/auto-harness/version.Version=<tag>`
  注入。同包内 `TestNoHardcodedVersionLiteral` 守住「仓库里没有第二份版本字面量」
  （`evals/`、`docs/`、`CHANGELOG.md` 除外）。
- 平台差异与可移植性说明、规模基准写进文档（`4c77821`）。
- **数据格式**：新会话的 ID 从纯时间戳改为「时间戳 + `-` + 16 位随机十六进制」，旧 ID 的会话照常读取，
  字典序仍与时间序一致；详见下方 Fixed（R6-6，`80dd3fd`，#53）。
- Windows 上权限规则的 `paths` 同时按本地形式和 `/` 形式匹配：以前在 Windows 上不生效的
  用 `/` 写的规则（包括内置受保护路径拒绝）现在会生效，可能拦下原先放行或只询问的写入（R6-17，`48f0596`，#69）。
- CI 的 Windows job 重新成为门禁：去掉 `build` / `vet` / `test` 上的 `continue-on-error`，
  Windows 失败此前已从 72 条清到 0（R6-18，`9dee0ef`，#70）。
- Windows 上 0600 / 0700 只是尽力而为，事实与决定写在 `docs/security.md` §7；
  对应断言在 Windows 上跳过（R6-15，`5f6ada8`，#67）。

### Fixed

- Web 工具的代理豁免按 `host:port` 匹配，而不是只按 host——本机设了 `HTTP_PROXY` 时
  `TestFetchRefusesPrivateAndLoopback` 会误判（`ea8c9a7`）。
- 供应商连接返回裸 EOF 时会重试（`86f1f53`）。
- 工具重试的退避同时受 `RetryMaxDelay` 约束，不会只被指数上限兜住（`8e13ecd`）。
- 沙箱拒绝的命令不再把一次 run 挂住（`a14e991`）。
- snappy 解码对伪造的 decoded-length 头做了加固（`a114b7a`）。
- 执行器的假 docker CLI 改成按信号退出，跟真实 CLI 一样（`94c2919`）。
- **Windows 上同一时钟 tick 创建会话会撞 ID（R6-6）**：会话 ID 从纯时间戳
  `20060102-150405.000000000` 改为「同一时间戳 + `-` + 16 位随机十六进制」。Windows
  系统时钟精度低，新建会话后立刻分叉、或并发创建子代理会话，会得到同一个文件名，
  `O_EXCL` 直接报 `The file exists.`；macOS/Linux 概率低但存在同一竞态。时间戳前缀
  保持不变，旧 ID 的会话仍能 `Load`、追加和迁移，`List` 仍按创建时间排序，新 ID 的
  字典序仍与时间序一致（`80dd3fd`，#53）。
- **并发 `Submit` 会同时起两个 run**：`Submit` 原先检查 `running` 后解锁，再由
  `RunWithImages` 置位，两个并发调用都可能看到「空闲」，在同一份历史上并行跑。现在
  检查与占用运行权在同一个临界区完成，其余调用一律入队；`Run`/`Enqueue` 行为不变
  （`e563aef`，#58）。
- **`session.Fork` 与写入并发时读树不加锁**：`Fork` 取出树指针就解锁，再遍历树的
  map，与 `Append` 等写入并发时会触发数据竞争，最坏是 `concurrent map read and map
  write` 直接崩溃。现在在源会话锁内把分支条目与计划快照复制出来，解锁后只做文件 I/O
  （`e563aef`，#58）。
- **条目 ID 计数器非原子**：所有会话共用的 `entryCounter` 改为原子递增，并发追加
  不会再丢计数、撞条目 ID（`e563aef`，#58）。
- **安全：Windows 上内置受保护路径拒绝失效（R6-17）**：拒绝写 `.git/`、`.env`、`.ssh/`、`.aws/credentials`
  的规则用 `/` 书写，匹配不到 `C:\repo\.git\config` 这样的本地路径，写入只会被询问、不会被拒绝。
  现在 Windows 上路径先按本地形式、再按 `/` 形式匹配，任一命中即算命中；macOS/Linux 不变（`48f0596`，#69）。
- **Windows 上审计日志轮转失败（R6-6b）**：其他句柄打开同一份日志时重命名被拒，撞上轮转点的那次写入失败。
  所有审计日志句柄在 Windows 上带删除共享打开（`1c96916`，#60）。
- **容器与 SSH 的路径按宿主规则解析（R6-10）**：Windows 宿主上会把 `/workspace/...` 当成相对路径、
  用 `\` 拼接；现在远端路径一律按 POSIX 规则处理（`2d7cf42`、`0d3c7c3`，#62）。
- **Windows 上找不到任何插件（R6-11）**：发现逻辑检查可执行位，而 Windows 没有这一位；
  现在按 `PATHEXT` 判断，`plugin test` 构建出 `.exe`（`76bd025`、`10ae7dd`，#63）。
- **Windows 上 MCP 资源 URI 往返失败、技能位置被二次转义（R6-12）**：盘符路径输出为 `file:///C:/...`
  并能解析回来，旧的 `file://C:/...` 仍接受；`/skill:` 块里的位置改用 XML 转义（`324e846`、`06bd1b3`，#64）。
- **Windows 上超时或停止只结束 `cmd.exe`（R6-13）**：子进程继续运行并占住输出管道和日志文件，
  `Stop` 报「did not stop」，退出码为 1。现在用 job object 结束整棵进程树，被停止的进程报 -1（`0cb5878`，#65）。
- **RPC 会话句柄泄漏、同一时刻创建的会话顺序不定（R6-14）**：`fork` 关闭它写出的会话，
  `Server.Close` 关闭 `new_session` 打开的会话；`session.List` 在创建时间相同时按 ID 排序（`e2d6ea5`，#66）。
- **停止 Docker 后台进程时退出码不稳定（R6-19）**：`Stop` 先结束容器侧，docker CLI 常常先以
  128+信号（如 143）自行退出，`Wait` 便报出这个码而不是 -1。现在 `Stop` 一开始就记下「正在停止」，
  无论哪一侧先结束都报 -1（`763e8a7`、`6da0339`，#71）。
- 测试夹具不再依赖 POSIX 语义（shell、`;`、`/` 分隔符、`/tmp`、`.exe` 后缀等），Windows 上 `go test ./...`
  全部通过（R6-7、R6-16，`4cc72e1`、`5507911`，#56、#68）。

- **审计日志把「清理」和「历史被删」分开了（R5-2）**：`keep_files` 在删除旧代之前，先在同一
  把跨进程锁内向链里写一条 `audit`/`prune` 记录（被删部分的序号范围、末条 `seq` 与 `hash`）；
  `verify` 只在这条记录与保留段首条（`seq-1`/`prev`）对得上时才判 `pruned`，否则报
  「历史缺失且没有清理记录」并指出位置。此前只要保留段首条 `seq > 1` 就判 `pruned`、`valid`，
  于是一份被删掉任意代的历史与正常清理无法区分。旧版清理过的日志没有这条记录，默认判失败，
  用 `harness audit verify -allow-legacy-prune` 显式放行（库层 `audit.VerifyOptions.AllowLegacyPrune`）。
  `Open` 对这类旧缺口继续追加，升级后第一次清理写下的记录会覆盖整段缺失前缀
  （R5-2，`d3253c0`）。

### Removed

- 本区间没有移除任何公开接口或既有配置键。

## [0.1.6] - 2026-11-19

到目前为止最大的一次发布：一个 run 的生命周期补全了，插件从「手工拷目录」变成可签名分发的生态，
Git 从模型跑的 shell 命令变成内核能力，子代理能真正并行干活。（32 个提交，区间 `v0.1.5..v0.1.6`）

### Added

- **重试**：只对一次模型请求重试，且只有在一个 delta 都没流出去时才重试（delta 已进转录，
  第二次尝试会把答案打印两遍）。额度/账单/鉴权/模型不存在/上下文超长不重试；限流、5xx、传输中断才重试。
  退避 `base * 2^(n-1)` 封顶，可配 `max_retries` / `retry_base_delay_ms` / `retry_max_delay_ms`，
  负数即关闭；重试前发 `retry` 事件（原因、第几次、退避毫秒）（`c68ec4f`）。
- **输入队列**：运行中敲的行不再丢也不打断，进队列后由当前 run 在 `turn_end` 之后取走
  （助手消息和工具结果都已落地，绝不插在工具调用和结果之间）；REPL 与 TUI 把 run 放后台 goroutine、
  主循环继续读行，插话显示 `[queued: …]`；RPC 的 `prompt` 在运行中回 `disposition: "queued"`（`c68ec4f`）。
- **settle 边界**：`agent_before_settle` 是自动工作结束前的最后决策点，handler 可以续跑或注入消息，
  最多 8 轮；中止的 run 跳过它（`c68ec4f`）。
- **子代理与耐久任务运行时**：`agent` 工具启动后台任务，每个任务有独立 session、上下文预算、摘要器、
  artifact 目录和工作区绑定工具；父上下文只收到有界摘要；默认在 Git 仓库内建 detached worktree，
  非 Git 目录回退 shared；并发、深度、超时、取消级联、原子 JSON 任务记录齐备；重启把未完成任务标记
  `interrupted` 而不是假装续跑；REPL `/agents` 与 RPC `get_agents` / `get_agent` / `cancel_agent` 可检查与控制（`c142f35`、`288d085`）。
- **Git 工作区检查点与回退**：`git` 工具（`gitkit/git_tool.go`）用参数数组直接执行、不经 shell，
  支持 stdin、仓库内 workdir、非交互环境；每个修改型工具与用户 `!` / RPC `bash` 前自动快照，
  快照失败则拒绝执行，只读工具与只读 Git 子命令跳过（`b1343b7`）。
- **回合级撤销**：`/rewind` 只恢复工作区；`/undo` 在恢复之后把会话 leaf 移到该检查点绑定的本轮用户消息之前，
  所以不会留下没有 tool result 的 assistant tool call；恢复前先建 safety 检查点，`/undo <safety-id>` 就是 redo（`63fce1f`、`e8e5b39`、`b63c5c3`）。
- **从检查点恢复会话**：RPC 可以从检查点还原对话；session 支持首回合之前的锚点（`600d178`、`61429f2`）。
- **声明式 agent 环境 profile**：一份 JSON 同时选择模型、系统提示词、turn/token 上限、工具白名单、
  进程插件、MCP server、Skills、Prompt 模板和压缩参数；`tools`/`plugins`/`mcp_servers`/`skills`/`prompts`
  区分「省略 = 全部」与「`[]` = 全不要」；工具白名单在所有工具源注册完之后最后生效，
  引用不存在的工具直接启动失败（`b44a1c4`、`c82dc1c`）。
- **插件目录与能力授权**：`plugin.json` 描述启动命令、固定 cwd、环境变量和 `capabilities`（只有 `tools`/`hooks`/`events`）；
  未授权的工具、consult hook 和推送事件分别拒绝或丢弃；`cwd`/路径型入口在 symlink 解析后不能逃出插件目录（`b43a861`）。
- **进程监督**：`never` / `on_failure` / `always` 三种恢复策略，`max_restarts` 默认 3，
  退避 250ms 指数增长到 30s；每次重启重新握手，运行时 manifest 必须与首次批准时完全一致
  （不能靠崩溃偷偷加工具或削 consult 授权）（`8ab4ca6`、`02a67b3`、`25cf8d6`）。
- **registry、签名与托管安装**：registry 声明版本、artifact SHA-256 和依赖约束；解析器选最高兼容版本并支持回溯；
  安装器先把完整依赖图下载/校验/解包到 stage，再原子替换目录，最后写 `plugins.lock.json`；
  Ed25519 签名覆盖带协议域的规范化元数据、artifact URL 与摘要；`-plugin-verify` 重算目录树、
  检查依赖版本并找出未入锁的目录，`-plugin-remove` 拒绝删除仍被依赖的包；tar 解包拒绝绝对路径、
  目录穿越、链接、设备、重复路径与超限内容，远程 registry 仅 HTTPS（`a6ad850`、`294de38`、`e20674a`、`eed1e15`、`e3fb684`）。
- **发布者密钥**：可以生成发布者密钥对并管理发布者信任（`80c801d`、`e20674a`）。
- **自动请求压缩**：接近预算时自动压缩请求（`717b053`）；RPC 暴露上下文预算状态（`3f27630`）。
- **项目信任**：项目自己的资源在信任判定之前不加载（`efe3843`）。

### Changed

- **破坏性**：`agent_end` 不再是空闲信号，`agent_settled` 才是——它带 `aborted` 说明是跑完还是被停的；
  RPC 客户端和 JSON 流消费者应改为等它（`c68ec4f`）。
- **破坏性**：`Enqueue` 不因「没在跑」报错，所以「运行已被接受」到「运行真的开始」之间的窗口不会丢输入（`c68ec4f`）。
- **破坏性**：快照失败时修改型工具直接拒绝执行（`b1343b7`）。
- 版本号提到 `0.1.6`：`-version` 输出、`llm.UserAgent`、`telemetrybackend.Version`、MCP client/server 的版本字段（`bc4d82b`）。

### Fixed

- 该区间没有独立修复提交；`/undo` 的 tool-call 完整性问题在 `63fce1f` 内一并解决。

## [0.1.5] - 2026-11-15

### Added

- 三个会话审批事件：会话切换、分叉、树导航之前都可以取消（`7e04e66`）。

### Changed

- 版本号提到 `0.1.5`（`11365e4`）。

## [0.1.4] - 2026-11-15

### Added

- `input` 事件：prompt 进模型之前可以被改写或接管（`7ba63d0`）。

### Changed

- 版本号提到 `0.1.4`（`3277436`）。

## [0.1.3] - 2026-11-14

### Changed

- **破坏性**：consult 通道改成 fail-closed——扩展必须在 manifest 里声明 `consults`，未声明即视为不支持（`6e1dfc6`）。
- 版本号提到 `0.1.3`（`51dfcd9`）。

## [0.1.2] - 2026-11-14

### Added

- 进程扩展的反向通道：harness 可以问扩展「这件事你能不能做」（consult）（`44f6585`）。

### Changed

- 版本号提到 `0.1.2`（`66a736b`）。

## [0.1.1] - 2026-11-14

### Fixed

- e2e 模板测试的偶发失败：`SYSTEM.md` 会整个替换系统提示词，测试里模型手里只剩一句「reply with X」，
  于是先去 `ls` 工作目录、有时干脆说没找到系统文件；而 `res.Final` 只在助手消息有正文时才赋值。
  改法是把指示写完整（说清自己是测试 fixture、说清不要用工具）（`df66125`）。

### Changed

- 版本号提到 `0.1.1`（`f150739`）。

> 注：`v0.1.1` 的标签正文同时提到「RPC 测试客户端丢记录的死锁」修复，但按提交区间该修复属于
> `v0.1.0`（`396cfe9`，见下）。本文件以 `git log v0.1.0..v0.1.1` 为准。

## [0.1.0] - 2026-11-14

首个版本：以 pi 为蓝本的 Go 版 agent harness，零外部依赖，Linux 与 macOS 都能构建（`0c24d99`，144 个文件、37.6k 行）。

### Added

- **内核**：极简 agent 循环 + 事件总线（核心只做「LLM 补全 → 工具执行 → 通知」）；统一 LLM API
  （OpenAI 兼容 / Anthropic Messages / Gemini 三种协议）；工具注册表与 `bash`、`read`、`write`、`edit`，
  按真实路径串行化文件改动。
- **harness 层**：REPL、one-shot（`-print`）、JSON 输出模式（`--mode json`）、RPC 模式（`-rpc`）；
  权限层（内置 deny 是不可抬起的底线，用户规则按来源排序，默认只在没有规则命中时生效）；
  macOS Seatbelt 沙箱（不可用时明确标注未受控）；会话树与分叉、上下文压缩、推理透传。
- **扩展面**：进程扩展协议（stdio 上的 JSON-RPC，任何语言可写）+ 热重载；Prompt 模板；
  项目上下文文件（`AGENTS.md` / `SYSTEM.md`）；Skills（Agent Skills 标准，渐进披露）；
  MCP 客户端（stdio 与 streamable HTTP）；遥测契约与两个后端（OTLP over HTTP、Prometheus remote write）。
- **工程**：零外部依赖（`go.mod` 为空）。

### Changed

- 模块路径改为 `github.com/NanQiaoMi/auto-harness`（`eccbf65`）。
- 终端代码按平台拆成 BSD 与 Linux 两份（`5e5a4d2`）。
- 补 MIT LICENSE（`02d5b5c`）。
- 加 CI workflow（`08426be`）。

### Fixed

- RPC 测试客户端丢记录导致的死锁：客户端读到不匹配的记录就扔掉，而响应与运行事件顺序不定，
  于是 `agent_settled` 可能被先读走丢掉、之后永远等不到第二份（`rpc.TestAbortStopsTheRun`
  在 race detector 下挂十分钟超时）。改法是留住所读记录、每种查找有自己的游标、并给查找加期限（`396cfe9`）。

---

**关于本文件的维护**

- 每次发版把 `[Unreleased]` 的内容整段改名成 `## [x.y.z] - YYYY-MM-DD`，再新开一个空的 `[Unreleased]`。
- 条目写法：一句话说清「改了什么 + 为什么」，末尾附出处短哈希；面向使用者的接口变化写在最前面。
- breaking 条目在句首标 **破坏性**，并在发版说明里再列一次。
- 版本号、标签、发布流程与 breaking 判定口径见 [docs/versioning.md](docs/versioning.md)。
