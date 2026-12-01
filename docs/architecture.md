# 架构：模块地图与 pi 的对照

`cmd/harness` → `runtime` → 各包的分层、pi 模块与本项目模块的对应关系，以及 11 条刻意的设计差异。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「与 pi 的设计差异」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。


与 pi 的模块对应关系：

| pi (TypeScript)             | auto-harness (Go)            | 职责 |
|-----------------------------|------------------------------|------|
| `pi-ai`                     | `llm`                        | 多 Provider 统一 API |
| `pi-agent-core`             | `agent`                      | agent 循环、工具调用、状态 |
| `pi-durable`                | `session`                    | 会话持久化 |
| （pi 上下文压缩）            | `contextmgr`                 | 请求级预算、自动摘要、工件化 |
| Extension API (`pi.on` 等)  | `ext`                        | hooks、注册工具/命令 |
| `pi-tui`                    | `tui`                        | 差分渲染终端 UI |
| `pi-telemetry`              | `telemetry` + `telemetryext` | 厂商中立遥测契约 + 采集扩展 |
| （pi 无内置后端）           | `telemetrybackend`           | OTLP/HTTP + Prometheus 后端（可插拔） |
| `pi-coding-agent`           | `cmd/harness`                | CLI |
| （pi 无内置权限）           | `perm` + `sandbox`           | 权限守卫（扩展）+ 沙箱执行 |
| `pi-coding-agent` 工具渲染器 | `tools/render.go`            | RenderCall / RenderResult + 解析器链 |
| `pi-coding-agent` `!` 快捷  | `shellext`                   | 用户直接跑 shell 命令 |
| `pi-coding-agent` 文件变更队列 | `tools/mutation_queue.go`  | 同一文件的改动串行化 |
| （pi 无内置 Git 检查点）     | `gitkit`                     | 内置 Git 工具 + 工作区逐步回退 |
| （pi 无内置委派编排）        | `orchestrator`               | 隔离子代理、独立上下文、持久化任务 |
| `pi-coding-agent` Prompt 模板 | `prompts`                   | markdown 文件变成斜杠命令 + 参数替换 |
| `pi-coding-agent` AGENTS.md  | `projcontext`               | 项目指示 + SYSTEM.md 替换系统提示词 |
| `pi-coding-agent` Skills   | `skills`                    | SKILL.md 技能库 + 渐进披露 + /skill:name |
| `pi-coding-agent` RPC 模式 | `rpc`                       | JSONL 命令/响应/事件，被别的程序驱动 |
| `pi-coding-agent` JSON 模式 | `jsonout`                  | 一次性运行的完整事件流（--mode json） |

### 与 pi 的设计差异

模块对应关系说"哪里像"，这一节说"哪里不一样"——每一条都是刻意的选择，不是漏做。

**1. 裁决是改字段，不是返回值。** pi 的 handler **返回**裁决：`return { block: true,
reason: "..." }`，`terminate` 还能让 agent 提前收工；`session_before_*` 则返回
`{ cancel: true }`。auto-harness 的 handler **改事件**：`e.Block` / `e.BlockReason` /
`e.Cancel`。区别在于 pi 的返回值天然是「短路」的——一个 handler 回了 `block`，后面的
handler 根本不跑（`if (result.block) return result`）；auto-harness 的事件总线是广播，
所有 handler 都会跑，改字段的结果按顺序叠加。代价是 auto-harness 少一个 `terminate`
语义（工具批次提前收工），换来的是 Go 里不用为每个事件定义一套结果类型——一个
`Event` 结构体带 `Block` / `Cancel` / `Continue` 三个裁决字段，够所有事件用。

**2. 进程扩展是 auto-harness 独有的。** pi 的扩展只能是 TypeScript——`pi.on(...)` 是
一个函数调用，扩展进程活在 harness 进程里，共享内存，没有跨进程这回事。auto-harness
多了一层：扩展可以是**独立子进程**，任何语言写，走 stdio 上的 JSON-RPC。这让扩展能
用 Python 写、能在容器里跑、能崩了不影响 harness。

**3. 反向通道（`event.consult`）是两边都要解决的问题，但解法不同。** 进程内扩展和
pi 一样，改字段就行；**跨进程就没法改字段了**——harness 得把事件送出去、等回答、
再把裁决拿回来。这条通道在 pi 里不存在（因为不需要），在 auto-harness 里是必需的。

具体做法是问一次、答一次（request/response），不是订阅：harness 把要问的事件发过去，
扩展答 `{"block":true,"reason":"..."}`。

| | pi（进程内扩展） | auto-harness（进程扩展） |
|---|---|---|
| 提问方式 | handler 直接收事件对象 | JSON-RPC 请求 `event.consult` |
| 裁决载体 | 返回值 `{block, reason, terminate}` | 回答体 `{block, reason}` / `{cancel}` / `{text}`（input） |
| 谁被问 | 所有注册了这个事件的扩展 | manifest 里声明了 `consults` 的扩展 |
| 答不上来 | 抛异常 → **拦下**（fail-closed） | 不回答/报错/超时 → **拦下**（fail-closed）；`input` 例外，保持原样 |
| 扩展卡住 | 挂住整个 harness | 5 秒超时，拦下 |

失败策略两边一致，都是 **fail-closed**：pi 文档原话是 "gate handlers should fail closed
when their safety decision cannot be made"，`tool_call` 出错就拦工具，`user_bash` 出错
就拦命令。auto-harness 沿用这个策略，但多了两层保障——**等待有上限**（pi 的进程内
handler 卡住会把 harness 一起卡住，这里 5 秒就放手）和**没声明就不问**（扩展要在
manifest 里写 `"consults": ["tool_call"]` 才会被问到；没声明的扩展它的沉默不是拒绝，
不然通道出现之前写的扩展会把每一次工具调用都弄挂）。唯一的例外是 `input`：它是改写
不是门，算不出来就用用户的原话，否则一个坏扩展会吃掉每条消息。

**4. 被否决的调用不再问用户。** pi 的 `tool_call` 和权限层是两条独立的路，扩展否决
之后权限层照样问用户。auto-harness 让权限层看到 `e.Block` 就跳过——用户不会为一
个根本不会执行的调用做决定。

**5. pi 的 `user_bash` 是"接管"，auto-harness 是"否决"。** pi 的 `user_bash` handler
返回 `{ operations }`（换执行后端，比如走 SSH）或 `{ result }`（整个替换执行结果），
**没有单独的 block 标志**——想拒绝执行，扩展得自己返回一个 `result`（比如
`{ output: "denied", exitCode: 1 }`）。auto-harness 的 `user_bash` 直接有
`e.Block` / `e.BlockReason`，拒绝是一条命令的事，不用伪造执行结果。

**6. 四个可取消的会话事件都做了，语义是「动手之前问」。** `session_before_switch`
（RPC 的 `new_session`）、`session_before_fork`（`/fork`、`/clone` 和 RPC 的 fork）、
`session_before_tree`（`/tree` 切换分支）和 `session_before_compact` 都在**写任何
东西之前**发事件：`Cancel` 一出，操作就不发生，会话保持原样——不会留下写了一半的
分叉文件，叶子也不会移动，命令只打一行 `cancelled: <原因>` 就回到提示符。这和
pi 的问题一样是"切换被拒之后 UI 怎么办、分叉失败怎么收拾"，答案是把问的时间点放在
副作用之前。差别在载荷：pi 的 `session_before_tree` 还能让扩展提供自定义分支摘要，
auto-harness 的 `/tree` 不做摘要，所以只支持取消；pi 的 fork 分 `position: before/at`，
auto-harness 的 `/fork` 和 `/clone` 都从某个 entry 开始，所以用 `reason: fork/clone`
区分命令，`session_before_switch` 目前只有 `reason: "new"`（没有切换会话的命令）。

**7. 事件集：auto-harness 多两个，pi 多的是十五个。** auto-harness 有 pi 没有的
`request_start`（一次模型请求的事实：provider / model / 工具数，用来测量单次请求而
不改 provider）和 `retry`（失败请求或工具调用即将重试：原因、第几次、退避多久）。
pi 多出来的
15 个大致分三类：
**provider 挂钩**（`before_provider_headers` / `before_provider_request` /
`after_provider_response` / `provider_stream_event`）、**UI 与选择**
（`ui_prompt_start` / `ui_prompt_end` / `model_select` / `thinking_level_select` /
`cache_warming_decision`）、**生命周期补集**（`session_compact_failed` /
`session_tree` / `session_info_changed` / `context_with_system` /
`mcp_servers_change` / `resources_discover`）。
生命周期那类里 pi 有的 `agent_settled` / `agent_before_settle`，auto-harness 也补齐了
（见下面「重试、排队与 settle 边界」）。

auto-harness 的 provider 挂钩不在事件总线上，而在 `llm.Hooks`（`BeforeHeaders` /
`BeforeRequest` / `AfterResponse`）——它们服务的是 HTTP 层（改头、改请求体、读响应），
事件总线上那份是给扩展看的生命周期，混在一起反而两种都难用。

**8. `input` 事件的时机不同：pi 在 skill 展开之前，auto-harness 在之后。**
两边要解决的问题一样，裁决的写法不同：pi 的 handler 返回
`{action:"continue"|"transform"|"handled"}`，auto-harness 沿用"改事件字段"——
改 `e.Text` 就是 transform，置 `e.Cancel` 就是 handled。auto-harness 在
`Agent.Run` 开头发这个事件，所有入口（REPL、一次性、JSON、RPC、skill、模板）都从
那里过，所以没有哪条路径会漏掉它；代价是扩展看到的是**最终要发给模型的 prompt**，
不是用户敲的那一行——`/skill:foo` 在 auto-harness 里就是一个命令，input 事件看到
的是它展开后的全文（pi 看得到 `/skill:foo`，因为 pi 先查扩展命令、再发 input、最后
才展开 skill）。pi 的 `images` 和 `streamingBehavior` 字段 auto-harness 也没有：
它没有图片输入，也没有"边流式边发"的输入模型。

这个事件和 `before_agent_start` 有重叠，区别是三处：input 先发；载荷是一行文本而
不是 `llm.Message`；以及进程扩展**能**被问到 input（`before_agent_start` 不在被问
之列）。

**9. 项目信任：顺序照抄 pi，但决定者只能是进程内扩展。** pi 的 `project_trust` 由
用户级/全局/CLI 扩展处理（项目自己的扩展这时还没加载），返回
`{trusted:"yes"|"no"|"undecided", remember}`；auto-harness 照抄判定顺序（扩展 →
`trust.json` → `trust_project` 配置 → 问用户）和 `remember` 语义，但**进程扩展
（Python 之类）不参与**：它们在信任范围内先加载了，consult 通道本来可以问，但信任
决定要发生在项目资源装配之前，这条路上只开放给进程内扩展。另一个差别是
`defaultProjectTrust` 这个三态开关 auto-harness 没有——`trust_project: true` 就是
"总是信任"，没配置时交互式问、非交互式拒绝。信任覆盖的范围比 pi 文档点名的
（`.pi` 和 `.agents/skills`）更明确：项目级扩展/插件清单、agent profile、MCP
server、权限规则、prompt 模板、skill 都算，`AGENTS.md` / `SYSTEM.md` 不算（它们是
给模型的指示，不会自己运行）。

**10. 工具并行：pi 默认全并行、由工具声明"必须串行"；auto-harness 默认串行、由工具
声明"只读"。** pi 的 `executeToolCalls` 在 `toolExecution` 不是 `sequential` 且没有哪个
调用来自 `executionMode: "sequential"` 的工具时，把整批调用一起 `Promise.all`——并行是
默认，串行是工具的声明。auto-harness 反过来：只有**连续的** `ReadOnly` 且未声明
`Exclusive` 的调用并行，其余一律串行，未注册的工具按"有副作用"处理。差别在于默认值
朝哪边错：pi 的默认要求每个工具作者判断自己是否安全并发，漏写就是并发；auto-harness
的默认要求工具作者声明自己只读，漏写就是串行。代价是 auto-harness 少一点吞吐（一个
写把前后两段读隔开），换的是一个没声明的新工具不会突然和别的调用竞争同一个文件。
`Exclusive` 用于"不写工作区、但会改会话状态"的工具（例如 todo）：它不需要 Git 检查点，
但同一轮的两个调用不能并发。另外 pi 有 `terminate`（一批工具里某个调用可以让剩下的
不跑），auto-harness 没有——见第 1 条。

**11. 换 provider：pi 换的是"整条 provider"，auto-harness 换的是"线上协议"。**
pi 的 `registerProvider(name, config)` 一次接管一个 provider 名：baseUrl、apiKey、模型
列表、自定义 `streamSimple`、OAuth 登录流程、`refreshModels` 全在一起，还能覆盖内置
provider 的 baseUrl 做代理。auto-harness 的 `RegisterProtocol(name, build)` 更窄：只注册
"怎么建一个 `llm.Provider`"，模型和 provider 条目分开注册（`RegisterModel` /
`RegisterProvider`），没有 OAuth、没有远程刷新模型列表、也不能覆盖内置协议名（重名
直接拒绝）。窄是刻意的——harness 的登录和凭据是 config 和环境的职责，不该在扩展
生命周期里重写；换来的是一条清楚的边界：扩展提供**协议实现**，身份、凭据和选择仍是
内核的。

同理，pi 用 `context` / `context_with_system` 两个事件让扩展改每次请求的消息（前者不含
system，后者连 system 和工具声明一起交给 handler），auto-harness 用
`UseContextPolicy` 包 builder：不是"改这一份 messages"，而是"替换生成这份 messages 的
那层"。差别是 pi 的 handler 每次请求跑一遍、看不到预算和压缩，auto-harness 的策略在
预算和压缩的外面，可以决定要不要压缩、压完再改。
