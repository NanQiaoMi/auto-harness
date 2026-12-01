# 怎么写一个扩展：hooks、进程扩展、反向通道与热重载

事件总线与 hooks 一览、可整体替换的内核层、进程扩展协议（任何语言）、反向通道 `event.consult`、热重载。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「扩展开发」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 扩展开发

扩展 = 一个实现 `ext.Extension` 的单元（或用 `ext.Named` 包一个函数），在 `Setup(api)` 里注册 hooks、工具和命令。内置的 `stats` 扩展（[runtime/ext_stats.go](../runtime/ext_stats.go)）是完整示例：

```go
ext.Named("my-ext", func(api *ext.API) error {
    // 1. hooks：观察/改写 harness 行为
    api.On(ext.EventToolExecutionEnd, func(e *ext.Event) error {
        log.Println("tool finished:", e.ToolCall.Name)
        return nil
    })

    // 2. 自定义工具（和内置工具完全同一套接口）
    api.RegisterTool(&tools.Tool{
        Name:        "current_time",
        Description: "Return the current local time in RFC3339 format.",
        Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
        Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
            return tools.Result{Content: time.Now().Format(time.RFC3339)}, nil
        },
    })

    // Retryable：失败是暂时的、且调用幂等时声明它，agent 会退避重跑
    // 这次调用（只重试 error 返回；IsError 结果是工具的答案，不重跑）
    api.RegisterTool(&tools.Tool{
        Name:      "fetch_status",
        Retryable: true,
        Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
            return fetchStatus(ctx) // 返回 error 表示「这次没拿到，可以再试」
        },
    })

    // 3. 自定义斜杠命令
    api.RegisterCommand("hello", &ext.Command{
        Description: "say hello",
        Handler: func(ctx context.Context, args string) error {
            fmt.Println("hello", args)
            return nil
        },
    })

    // 4. 新的线上协议：内核不认识的 API 形状也能像内置的一样路由
    api.RegisterProtocol("acme", func(c llm.ProviderConfig) (llm.Provider, error) {
        return NewAcmeProvider(c.BaseURL, c.APIKey), nil
    })
    api.RegisterModel(llm.Model{
        ID: "acme-1", Provider: "acme", Protocol: "acme",
        ContextWindow: 128000, MaxOutput: 8192,
    })

    // 5. 请求级上下文策略：包装内核的预算/压缩，或者整个换掉
    api.UseContextPolicy(func(next ext.ContextBuilder) ext.ContextBuilder {
        return myPolicy{next: next}
    })
    return nil
})
```


> 迁移自根 `README.md`「事件（hooks）一览」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 事件（hooks）一览

handler 签名 `func(e *ext.Event) error`，按注册顺序同步执行；出错不中断其他 handler（错误被收集返回）。可变字段就地修改（pi 同款语义）。

委派子代理的事件走同一总线，但元数据放在 `e.Data`，避免扩展核心事件结构：

```go
agentID := ext.AgentID(e)          // 空 = 主代理
parentID := ext.ParentAgentID(e)
workspace := ext.Workspace(e)      // 子代理工作区
ext.SetDelegation(e, id, parent, workspace)
```

原始键是 `delegation.agentId`、`delegation.parentAgentId` 和
`delegation.workspace`。进程扩展一样能在 `EventParams.Data` / `ConsultParams.Data`
里看到它们。

| 事件 | 时机 | 可变/可取消 |
|------|------|------------|
| `session_start` / `session_shutdown` | 会话开始/结束 | — |
| `before_agent_start` | 每次 Run 开始前 | 改 `e.Message`、`e.SystemPrompt`；`e.Cancel` 取消 |
| `agent_start` / `agent_end` | 一次底层 run 开始/结束 | `agent_end` 携带 `e.Usage`；**不是**空闲信号，后面可能还有排队消息、重试或续跑 |
| `agent_before_settle` | 自动工作全部做完之前的最后决策点 | `e.Continue` 再跑一轮；`e.Messages` 注入消息（注入也会续跑） |
| `agent_settled` | 真的空闲了（队列空、续跑耗尽） | 只读：`e.Aborted` 说明是中止而不是跑完，`e.StopReason` 说明是正常完成、预算、循环还是停滞；**这才是空闲信号** |
| `guard_triggered` | 运行守卫注入提醒或终止运行 | 只读：`e.Guard` 带 `reason`（repeat/stall）、`action`（remind/stop）、`tool`、`count` / `turns` 和 `stopReason` |
| `retry` | 失败的模型请求或工具调用即将重试 | 只读：`e.Reason`、`e.Data["attempt"]` / `"maxAttempts"` / `"delayMs"`；工具重试另带 `"tool"` |
| `turn_start` / `turn_end` | 每轮补全前后 | `turn_end`：`e.Continue` 强制续跑、`e.Messages` 注入消息 |
| `request_start` | 一次模型请求开始 | 只读：携带 `e.Request`（provider / model / 工具数），便于测量单次请求 |
| `message_start` / `message_update` / `message_end` | 助手消息流式产出 | `message_end` 可替换 `e.Message` |
| `tool_call` | 工具执行**之前** | 改 `e.ToolCall`（改参数）、`e.Block` + `e.BlockReason` 拦截 |
| `tool_execution_start` / `tool_execution_update` / `tool_result` / `tool_execution_end` | 工具执行生命周期 | — |
| `context` | 发给 Provider 前 | 替换 `e.Messages`（上下文改写） |
| `session_before_compact` / `session_compact` | 压缩历史 | 提供 `e.Messages` 扮演压缩器；`e.Cancel` 放弃这次压缩 |
| `session_before_switch` / `session_before_fork` / `session_before_tree` | 换会话、分叉、`/tree` 导航**之前** | `e.Cancel` 取消，操作不发生；携带 `e.Reason`（`new` / `fork` / `clone`）、`e.EntryID`（分叉点或树目标，当前分支在 `e.Data["from"]`） |
| `project_trust` | 项目资源加载之前 | `e.Trusted` = `"yes"` / `"no"` 定下决定（留空交给内置流程）；`e.Remember` 写进 `trust.json`；`e.Cwd` 是项目目录 |
| `input` | 每次 Run 开始、prompt 交给模型之前 | 改 `e.Text` 改写；`e.Cancel` 表示扩展已处理这行，不跑 |
| `user_bash` | `!` 快捷执行 shell 命令前 | `e.Block` + `e.BlockReason` 拦截；携带 `e.BashCommand` 和 `e.ExcludeFromContext` |


> 迁移自根 `README.md`「可替换的内核层」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 可替换的内核层

扩展不只是"加东西"：内核里有三处现在可以整体替换，而不必改内核代码。

| 层 | 注册方法 | 替换的是什么 |
|----|---------|-------------|
| 线上协议 | `api.RegisterProtocol(name, build)` + `api.RegisterModel` | `llm.Registry` 不认识一种 API 形状时，扩展注册它，模型切换就路由过去 |
| 上下文策略 | `api.UseContextPolicy(build)` | 内核的预算/自动压缩/artifact 外置是最内层，策略包在它外面；策略可以改写消息、改结果，也可以完全忽略 `next` 自己来 |
| 工具呈现 | `api.RegisterToolRenderer(resolver)` | 任何工具（包括别人的 MCP 工具）怎么显示 |

这三层都要求返回 Go 值（`llm.Provider`、builder、渲染器），所以只有进程内扩展能注册；
进程扩展跨进程拿不到它们，它能提供的可替换点是工具、命令、hook 和事件。

上下文策略的语义值得说清楚：`UseContextPolicy` 收到的 `next` 是**它下面所有层**合成
出来的 builder，所以一个策略可以选择"先做我的事再交给内核"（`next.Build`）、"只看一眼
结果"（先 `next.Build` 再改返回值），或者"完全接管"（根本不调 `next`）。多个策略按
注册顺序从外到内，先注册的先看到请求。热重载时注册会被撤销，所以 `/reload` 不会让
策略叠两层。

工具并行：一次助手消息里的**连续只读工具调用**会并行执行（上限 4 个），有副作用的
调用保持串行且与前后顺序不变——一次写和它后面的读必须看到写的效果。结果按调用顺序
回填，不按完成顺序，因为工具消息回答的是具体的 call id。只读与否由工具的
`ReadOnly` 声明决定，未知工具按"有副作用"处理——MCP 工具和进程扩展的工具都不算只读，
哪怕服务器在 `annotations.readOnlyHint` 里自称如此：这个标记还决定"改动前要不要存
工作区快照"，不能让被检查的一方自己声明。

并行也把几处"以前只有一个 goroutine 碰"的状态变成了共享：工具通知的输出、TUI 的流式
标志、扩展里的计数器都加了锁；权限层一次只问一个问题——两个并行调用同时弹确认框会
读同一个终端，第二问会把第一问的答案吃掉。

写扩展时要注意：**工具事件可能是并发到来的**。一次助手消息里的连续只读调用并行执行，
所以 `tool_call`、`tool_execution_start` / `_update` / `_end`、`tool_result` 的 handler
可能同时在跑；带状态的 handler 要自己加锁。边界事件（`agent_*`、`turn_*`、`message_*`、
`request_*`、`session_*`）和发出它们的 run 是串行的，不用管。


> 迁移自根 `README.md`「进程扩展（任何语言）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 进程扩展（任何语言）

Go 没有内置脚本解释器，所以扩展也可以是**独立的子进程**：harness 通过 stdio 上的
JSON-RPC 与它通信，扩展用任何语言写都行。

协议是换行分隔的 JSON：

```
harness → 扩展: {"id":1,"method":"manifest","params":null}
扩展 → harness: {"id":1,"result":{"name":"demo","tools":[{"name":"demo_echo",...}]}}
harness → 扩展: {"id":2,"method":"tool.execute","params":{"name":"demo_echo","arguments":{...}}}
扩展 → harness: {"id":2,"result":{"content":"...","is_error":false}}
扩展 → harness: {"method":"event","params":{"event":"demo_started","text":"..."}}
```

扩展握手时返回自己的 manifest（名字 + 工具 + 命令列表），harness 把这些工具注册成
和内置工具完全一样的工具，把命令注册成斜杠命令；模型调用工具时 harness 把调用转发给
子进程，用户敲命令时把整行参数转过去：

```
harness → 扩展: {"id":4,"method":"command.execute","params":{"name":"greet","args":"there"}}
扩展 → harness: {"id":4,"result":{"text":"hello there"}}
```

manifest 里的工具条目可以写 `"retryable": true`，表示失败是暂时的、且调用幂等；
harness 会把这条声明搬到注册出来的工具上，agent 于是会退避重跑。不写就是不可重试
——默认选安全的一边。还可以写 `"timeout_ms"` 限制单次执行，写
`"max_result_bytes"` 覆盖默认的 256 KiB 文本上限。结果里返回
`"structured": {...}` 会进入 `tools.Result.Structured`，供调用方直接消费。`tool.execute`
的传输失败（进程不在、连接断了）按 `error` 返回，所以进程重启后还能再试一次；扩展自己
答 `{"is_error":true}` 是它的答案，不会重跑。

命令和工具的区别是**谁在跑**：工具是模型决定调的，命令是用户自己敲的，所以命令拿到
的是用户原文，返回的文本直接打给用户，不进入对话。扩展也可以主动推送事件到 harness
的事件总线，事件名用内置的或自定义的都行。注意这是**扩展往 harness 推**的方向，和
下面 harness 主动发出的 `input` 事件是两回事。

进程扩展的能力按 manifest 声明授予，装成插件时由 `plugin.json` 的 `capabilities`
决定：`tools`（提供工具）、`commands`（提供斜杠命令）、`hooks`（被 consult 询问）、
`events`（推送事件）。没声明的能力被拒绝而不是静默忽略——一个 manifest 提供了工具却
没拿到 `tools` 授权，加载直接失败。

能力不等于隔离。`capabilities` 限制的是扩展在协议里能碰哪些面，不是进程能碰什么：
只拿到 `tools` 的插件仍然是同一个用户、同一套文件权限，照样读得到你的 SSH 私钥。
要挡住这件事得靠内核，所以 `sandbox_plugins`（或 `-sandbox-plugins`）把插件子进程放
进和 bash 工具同一套系统沙箱：插件自己的目录可写，`~/.ssh` 之类的凭据目录不可读，
网络默认禁止（`sandbox_plugins_network` 单独打开——一个插件要访问 URL 和一条 shell
命令要 curl 不是同一个风险）。`sandbox_plugins_require` 把「这个平台没有沙箱」变成
加载失败而不是警告后照跑：用户要求隔离的时候，不隔离地跑起来等于 harness 在撒谎。
今天只有 macOS 有沙箱；`/plugins` 会显示每个被沙箱插件的实际 profile。这是进程边界，
不是容器，也不是按插件区分的策略——它是整次运行的开关。


> 迁移自根 `README.md`「反向通道：harness 问扩展」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

#### 反向通道：harness 问扩展

`event` 是扩展往 harness 推事件的方向。反方向是 harness **问**扩展：harness 在
真正动手之前问一句"这件事允许吗"，扩展可以否决；对 prompt 还能给出一段替代文本。

```
harness → 扩展: {"id":3,"method":"event.consult","params":{"event":"tool_call","toolCall":{"id":"c1","name":"bash","arguments":{"command":"rm -rf /"}}}}
扩展 → harness: {"id":3,"result":{"block":true,"reason":"不允许"}}
```

被问的事件有七个，它们是内核真正要做决定的地方：

| 事件 | 时机 | 回答的效果 |
|------|------|-----------|
| `tool_call` | 工具执行之前 | `block`：工具不执行，原因作为错误结果回到模型 |
| `user_bash` | `!` 快捷执行命令之前 | `block`：命令不执行 |
| `input` | 每次 Run 开始、prompt 交给模型之前 | `text`：替换 prompt；`cancel`：扩展自己处理了这行，不跑 |
| `session_before_compact` | 压缩历史之前 | `cancel`：放弃这次压缩 |
| `session_before_switch` | 换新会话之前（RPC `new_session`） | `cancel`：不换，会话继续 |
| `session_before_fork` | `/fork`、`/clone` 写文件之前 | `cancel`：不写分叉文件，会话不变 |
| `session_before_tree` | `/tree` 移动分支之前 | `cancel`：叶子不动 |

请求带 `toolCall`（含模型原始的 arguments）、`bashCommand`、`text`、`reason`、
`sessionId`、`entryId`、`data`，扩展拿到的是工具本身会看到的原始参数。回答是
`{"block":true,"reason":"..."}`；压缩和三个会话事件答 `{"cancel":true}`（`reason`
里的话会打印给用户），`input` 还能答 `{"text":"..."}` 来改写 prompt。

三个会话事件的问在**任何副作用之前**：取消之后不会留下写了一半的分叉文件，叶子也
不会已经移走才发现被拒——REPL 的 `/fork`、`/tree` 打一行 `cancelled: <原因>` 就回到
提示符，RPC 的 `new_session` / `fork` 回一条带原因的失败响应。

`project_trust` 不在这七个里：信任决定发生在扩展进程装配之前，只有进程内扩展能参与
（见设计差异第 9 条）。

扩展要在 manifest 里声明它想被问到哪些事件：

```json
{"name": "policy", "consults": ["tool_call", "user_bash"]}
```

两个细节：

- **答不上来就拦下，`input` 除外。** 扩展不回答、报错或者超时（5 秒），这次操作
  **不执行**——和 pi 的 gate handler 一样（pi 文档原话是 "gate handlers should fail
  closed when their safety decision cannot be made"，`tool_call` 出错就拦工具，
  `user_bash` 出错就拦命令）。一个坏掉的策略扩展不能变成一扇开着的门。
  `input` 是这条规则的例外：它是改写不是门，算不出来的改写有一个安全默认值，就是
  用户原来那句话，所以它答不上来时 prompt 保持原样——在那里 fail-closed 等于让一个
  坏扩展吃掉每一条消息。这里比 pi 多一层保障：pi 的进程内 handler 卡住会把 harness
  一起卡住，这里有 5 秒上限。
- **没声明就不问。** manifest 里没写 `consults` 的扩展根本不会被问到，所以它的沉默
  不是拒绝——不然通道出现之前写的扩展会把每一次工具调用都弄挂。

进程内扩展（Go 写的）用同一个事件总线，改 `e.Block` / `e.BlockReason`（门）或
`e.Text` / `e.Cancel`（prompt 和会话操作）就直接生效；子进程扩展则多走一次
JSON-RPC。

可执行文件放在 `~/.harness/extensions/`、`<项目>/.harness/extensions/` 或
`config.json` 的 `extension_dirs` 里（目录内的可执行文件都会被发现）。完整示例见
[examples/extensions/demo_extension.py](../examples/extensions/demo_extension.py)：

```bash
chmod +x examples/extensions/demo_extension.py
./bin/harness -model deepseek-v4.1-flash \
  -base-url https://opencode.ai/inference/go/openai/v1
# 或在 config.json 里： "extension_dirs": ["examples/extensions"]
```

目录插件不需要把入口做成裸可执行文件。它放一个 `plugin.json`，描述启动命令、固定
工作目录、环境变量和声明式能力：

```json
{
  "schema_version": 1,
  "name": "pdf-tools",
  "version": "0.1.0",
  "command": ["python3", "plugin.py"],
  "cwd": "${pluginDir}",
  "env": {"PDF_CACHE_DIR": "${PROFILE_CACHE_DIR}"},
  "capabilities": ["tools", "hooks"],
  "supervisor": {
    "restart": "on_failure",
    "max_restarts": 3,
    "backoff_ms": 250,
    "max_backoff_ms": 30000
  }
}
```

清单不是第二套工具注册表：进程启动后的 `manifest` 响应仍是工具名、参数 schema 和
consult 事件的唯一权威。`plugin.json` 负责稳定身份、启动和授权：未知字段/坏 schema
拒绝；`cwd` 与路径型入口在 symlink 解析后仍必须留在插件目录内；`capabilities` 是
显式授权（`tools` / `commands` / `hooks` / `events`），比如只给了 `tools` 的插件不能
注册 consult hook、manifest 里给了命令会直接加载失败，推送的事件也会被丢弃。旧的
可执行文件发现方式继续兼容。profile 的 `plugins`
按名字选择插件，未列出的插件不启动；`/plugins` 显示版本、来源和状态。

`supervisor` 是可选**进程级恢复**，不是任务 checkpoint：子进程崩溃后从头启动，
内存状态和未完成调用不会续上。`restart` 支持 `never`、`on_failure`、`always`；
`max_restarts` 省略时默认 3，表示这个扩展实例生命周期内最多成功替换几次，不是
“每崩一次给 3 次”；显式 0 表示崩一次就停。初始退避 `backoff_ms` 默认 250ms，
上限 `max_backoff_ms` 默认 30s（两个时长写 0 也取默认值），指数增长。新进程必须
重新握手，而且运行时 manifest
必须与首次批准时完全一致——不能靠重启偷偷增加工具或减少 consult 授权。重启空窗期
工具调用返回错误，策略 consult gate 全部 fail-closed，`input` 保持原样；达到上限、
manifest 漂移或握手失败后不再重启。`/plugins` 和 RPC `get_plugins` 会显示
`restartMode`、`restartCount` / `maxRestarts`、`healthy` / `restarting`、
`lastExit` 和 `lastError`。旧可执行插件没有 `plugin.json`，仍保持不自动重启。


> 迁移自根 `README.md`「热重载」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 热重载

`/reload` 按 pi 的语义重载扩展：

1. 触发 `session_shutdown`（reason `reload`）
2. 撤销旧扩展注册的 hooks / 工具 / 命令，释放它持有的资源（子进程等）
3. 重新执行新扩展集的 `Setup`
4. 触发 `session_start`（reason `reload`）

扩展注册的内容由 harness 自动记录（[ext/scope.go](../ext/scope.go)），所以扩展作者
不需要为重载写任何清理代码——只要把长期运行的资源（如子进程）实现
`ext.Teardown` 接口即可。旧闭包里捕获的状态在重载后即失效。`/extensions` 可以
查看当前加载的扩展。
