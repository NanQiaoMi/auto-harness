# mcp-serve：把 harness 的工具、工作区与 skills 暴露给别的宿主

harness 一直是 MCP 的**客户端**：连数据库、浏览器、文件系统那些 server。这个包是
反方向——harness 变成 server，让编辑器、桌面客户端、另一个 agent 调用它已有的工具。

现在这块服务端面上有三样东西：

| 能力 | 内容 | capabilities |
|---|---|---|
| `tools` | 白名单工具（默认读类），外加可选 `ask_harness` | `tools.listChanged=false`（启动时固定） |
| `resources` | **工作区的只读文本文件**，走和 read 工具同一条路径包含规则 | `resources.listChanged=true` |
| `prompts` | **每个加载到的 skill 一个 prompt**，渲染出的就是 `/skill:name` 那块 | `prompts.listChanged=true` |

```bash
harness mcp-serve                      # 默认只暴露读类工具 + 工作区资源 + skills
harness mcp-serve -tools read,grep     # 显式白名单
harness mcp-serve -tools all -allow-shell   # 把 bash 也放出去（危险）
harness mcp-serve -agent               # 额外暴露 ask_harness
kill -HUP <pid>                        # 重新宣告资源/提示集合（见 list_changed 一节）
```

协议走 stdio：一行一个 JSON-RPC 2.0，**stdout 只属于协议**，诊断全在 stderr。

## 暴露面

| 选项 | 暴露 |
|---|---|
| 默认工具 | `read`、`grep`、`repo_map`、`webfetch`、`websearch`、`document`、`knowledge_search`、`knowledge_list`、`memory_search`（本 build 缺的自动略过） |
| `-tools a,b` | 精确白名单；名字不存在 → 启动就报错（不是悄悄少一个工具） |
| `-tools all` | 注册表里全部工具，但 `bash`/`process`/`tool_forge` 仍需 `-allow-shell` |
<<<<<<< HEAD
| `-agent` | 追加 `ask_harness`：一句话驱动整个 agent，返回最终回答；可选 `timeout_seconds`，上限是 `-timeout` |
| resources（默认开） | 工作区的文本文件，`resources/list` 最多 200 条（细则见下） |
| prompts（默认开） | 本次运行加载到的每个 skill 一个 prompt |

**为什么默认是读类**：`bash`、`process`、`tool_forge` 能跑用户能跑的任何东西。把它们
暴露给另一个 agent，等于把「谁的权限」这个问题从「用户点同意」变成「对端模型决定」。
显式 `-allow-shell` 是一个需要打字才能越过的坎。

**为什么显式名单里的未知名字要报错**：客户端看不到它以为存在的工具时会静默降级，
排查成本远高于启动失败。

## 协议实现

| 方法 | 行为 |
|---|---|
| `initialize` | 回 `protocolVersion`（客户端版本一致就回同一版本，否则回我们支持的）、`capabilities`、`serverInfo`、`instructions` |
| `notifications/initialized` | 不回应（通知没有 id） |
| `tools/list` | 白名单工具的 `name`/`title`/`description`/`inputSchema`（直接复用工具的 JSON Schema） |
| `tools/call` | 调工具；工具级失败（`IsError`）作为**结果**返回，协议错误才用 error |
| `resources/list` | 见下一节；没有 resource source 时回 `-32601` |
| `resources/read` | 读一个 `file://` URI；失败统一 `-32002`（URI 本身不合法才是 `-32602`） |
| `prompts/list` | 每个 skill 一个 prompt；没有 prompt source 时回 `-32601` |
| `prompts/get` | 渲染成 `[{role:"user", content:{type:"text", …}}]`；未知名字 `-32602` |
| `notifications/resources/list_changed` | reload 时由服务端主动发，没有 id |
| `notifications/prompts/list_changed` | 同上 |
| `ping` | `{}` |
| 其它 | `-32601 method not found` |
| 坏 JSON | `-32700 parse error`（无 id，按规范用 null/0） |

**capabilities 如实声明**：`resources` 只在配置了 resource source 时出现，`prompts`
同理；没有能力却声明，客户端会调用一个只会回 `-32601` 的方法。`resources.subscribe`
**不声明**——服务端不推送单 URI 的变化，只宣告集合变化。

工具内部 panic 会被 `safeCall` 接住并变成 `-32603`：一个坏工具不该带走整个 server。
调用是**串行**的——这些工具共享一个工作区，客户端想要并行可以开多个连接。

<<<<<<< HEAD
## 按调用超时（`ask_harness`）

`ask_harness` 的 `timeout_seconds` 是**可选整数秒**，语义固定在工具层：

| 传值 | 行为 |
|---|---|
| 省略 / `0` / 负数 | 用服务端默认，即 `-timeout`（CLI 默认 120 秒） |
| `0 < 值 <= -timeout` | 本次调用用这个预算 |
| 值 `> -timeout` | 钳到 `-timeout`，结果文本带 `clamped` 说明，`structuredContent` 同时给出 `requested_timeout_seconds` / `timeout_seconds` / `max_timeout_seconds` |
| 字符串、小数、布尔、数组等 | 工具错误（`isError: true`，`structuredContent.error = "invalid_timeout"`），不会 panic，也不会开始运行 |

超时用 `context.WithTimeout` 从调用方 context 派生。等待运行结束的协程通过一个带缓冲的
channel 回报结果，调用方在 `ctx.Done()` 时立即返回，不会卡在「等 agent 收尾」；取消信号
一发出，遵守 context 的运行就会退出，协程不会滞留在 channel 发送上。

超时的结构化形状（文本内容同时给出同一句话）：

```json
{
  "error": "timeout",
  "message": "ask_harness timed out after 1s (requested 1s; server maximum 120s)",
  "timeout_seconds": 1,
  "requested_timeout_seconds": 1,
  "default_timeout_seconds": 120,
  "max_timeout_seconds": 120
}
```

`-timeout` 本身不是正数时，`ask_harness` 退回 2 分钟兜底（普通工具维持原来的「不设
单调用超时」语义），这样参数上限始终是一个确定的数。

## 一个真实回合
=======
## resources：URI 方案、范围与上限
>>>>>>> origin/main

**URI 方案只有一种**（选它是为了让客户端不需要第二个解析器）：

```
file://<执行器命名空间里的绝对路径>，百分号编码
  本地执行器：  file:///home/user/project/README.md
  docker 执行器：file:///workspace/README.md
```

`resources/read` 只接受这个形状：相对路径、非 `file` scheme、带 host 的
`file://host/path` 一律 `-32602`（"invalid resource URI"）。URI 由
`mcp.ResourceURI(path)` 生成，客户端用它拼出来的 URI 服务端一定认得。

**列什么**（`mcp.WorkspaceResources`，默认值都在常量里）：

| 规则 | 默认 | 原因 |
|---|---|---|
| 只看工作区根下 | `MaxDepth=4` | 再深就不是「工作区的文件」，是 `node_modules` 的宇宙；根下文件算 depth 0 |
| 跳过隐藏项 | 以 `.` 开头的文件/目录 | `.git`、`.harness`、`.env` 就在这儿；顺手把凭据挡在资源面之外 |
| 跳过依赖树 | `node_modules`、`vendor` | 同上 |
| 不列符号链接 | — | 链接可能指向工作区外，列出来就是一个必然失败的 URI |
| 不列空文件 | — | 没有内容可服务，而且线上表示分不清「空文本」与「没有文本」 |
| 不列二进制 | 前 512 字节嗅探 | read 层只服务 UTF-8 文本 |
| 单文件上限 | `256 KiB` | 超了是错误而不是截断：模型拿到半个文件无法自知 |
| 条数上限 | 200 | 五万个文件的仓库不该在握手后吐五万个 URI |
| 扫描上限 | 2000 个文件 | 防止在一个大仓库里为了凑 200 条走完整棵树 |

超限错误是明确的（不静默截断、不悄悄少一条）：

```
resource /w/big.txt: 4096 bytes exceeds the 262144-byte read limit
resource /w/blob.bin: binary content (7 bytes) is not served as a resource; use the read tool
```

`mimeType` 按扩展名给（`.md→text/markdown`、`.json→application/json`、`.go→text/x-go`…），
其余 `text/plain`——因为能服务的就是文本。

**远端执行器（docker / ssh）**：`resources/list` 返回空。理由写在这里而不是留在代码里：
宿主的 `WalkDir` 看不到容器里的树，executor 接口也没有目录枚举，走宿主路径只会列出
另一棵树。`resources/read` 仍然工作（是不是容器路径由 `executor.IsRemote` 决定），
客户端从工具结果里拿到的绝对路径可以直接读。

## 路径包含：和工具层是同一条规则，不是抄了一份

资源层不自己实现包含判断，而是**注入工具层的函数**：

```go
// mcp/workspace_resources.go
type WorkspaceResources struct {
    Root     string
    Remote   bool
    Resolve  func(path string) (string, error) // 传 tools.ResolveToolPath
    ReadFile func(ctx context.Context, path string) ([]byte, error) // 传 executor.ReadFile
    …
}
```

```go
// tools/fs.go —— 导出的包装，内部还是原来那一套
func ResolveToolPath(root, path string, ex executor.Executor) (string, error) {
    return resolveToolPath(root, path, ex)
}
// resolveToolPath: executor.IsRemote(ex) ? resolveContainerPath : resolveWorkspacePath
```

于是：

- 本地执行器：`EvalSymlinks` + `filepath.Rel`，符号链接逃逸被拒；
- docker/ssh 执行器：词法包含（宿主的符号链接说明不了容器里的文件系统）；
- 越界拒绝的文案来自 resolver，**只由请求路径决定**：同一个越界路径，文件在不在，
  回的是同一句话。客户端问不出「这个文件存不存在」。

测试里把这三条钉死了（`mcp/server_surface_test.go`）：

1. 越界路径先读一次（文件存在）→ 删掉再读一次 → 两次 error message **字符串相等**，
   且不含 `no such file` / `not exist` / `permission denied`；
2. 同一个路径交给 `read` 工具，工具返回的文案与资源层**字符串相等**；
3. 工作区内的符号链接指向外部 → 同样被拒（`outside the delegated workspace`），
   `file:///../../etc/hosts` 这种穿越也一样。

## prompts：skills 就是 prompts

- 枚举来源和系统提示、`/skill:name` 完全同源：`runtime.SkillList()` →
  `skills.Registry.Skills()`（项目目录优先、用户目录兜底，重名先到先得的那套规则不变）。
- 一个 skill 一个 prompt：`name` = skill 名（协议允许字符以外的替换成 `_`），
  `title` = skill 名，`description` = skill 的 description（也就是路由信号）。
- 参数只有一个 `args`（可选）：要套用这套指令的请求。
- `prompts/get` 返回**一条 user 消息**，内容是 `skill.Block()`——和 `/skill:name` 渲染的
  同一块：`<skill name=… location=…>`、相对路径基准、SKILL.md 正文（frontmatter 已剥离）；
  带了 `args` 就在后面追加 `The user's request, to apply these instructions to:` 与原文。
- 未知名字 → `-32602 unknown prompt: <name>`；SKILL.md 读不出来 → `-32603`（服务端问题）。
- `disable-model-invocation` 的 skill 也照常暴露：MCP prompt 是**宿主显式请求**，和
  `/skill:name` 同一性质；那个标记约束的是「模型自己挑技能」，不是「用户点名」。要不要
  自动调用由宿主决定，服务端不替它猜。

## list_changed：触发条件与诚实的边界

**没有 watcher，没有定时器，不轮询文件系统。** 理由：工作区文件不会「自己变化」得值得
通知——真正变的是人改了 skill 目录、或 reload 换了技能集；而把编辑器每次保存都变成协议
流量，既吵又仍然会漏掉真正需要通知的那一刻。

所以边界是：

- **列表内容永远实时**：每次 `resources/list` / `prompts/list` 都重新枚举，没有启动快照，
  也就没有陈旧列表；
- **`initialize` 只在启动时决定「有哪些能力」**（有没有 resources / prompts）；
- **`notifications/resources/list_changed` 与 `notifications/prompts/list_changed` 只在
  显式 reload 时发送**——目前唯一的接线是 `harness mcp-serve` 收到 `SIGHUP`，外加
  任何内部 reload 路径调用 `mcp.Server.NotifyResourcesListChanged()` /
  `NotifyPromptsListChanged()`。

实测（真二进制，stdio）：

```text
$ kill -HUP <mcp-serve pid>
{"jsonrpc":"2.0","method":"notifications/resources/list_changed"}
{"jsonrpc":"2.0","method":"notifications/prompts/list_changed"}
```

通知在没有对应 source 时不会发出（方法返回 `false`）：没有声明的能力不该被通知。

## 一个真实回合

下面是在 `/tmp/ah-mcp-smoke`（`README.md` + 一个 `.harness/skills/demo/SKILL.md`）上
跑真二进制的输出，删掉了中间的 instructions 字段：

```text
$ printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize",…}' \
    '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
    '{"jsonrpc":"2.0","id":2,"method":"resources/list"}' \
    '{"jsonrpc":"2.0","id":3,"method":"prompts/list"}' | harness mcp-serve -workdir /tmp/ah-mcp-smoke
{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18",
  "capabilities":{"prompts":{"listChanged":true},"resources":{"listChanged":true},"tools":{"listChanged":false}},
  "serverInfo":{"name":"auto-harness","title":"auto-harness tools","version":"0.1.6"}, …}}
{"jsonrpc":"2.0","id":2,"result":{"resources":[
  {"uri":"file:///tmp/ah-mcp-smoke/README.md","name":"README.md","mimeType":"text/markdown","size":34}]}}
{"jsonrpc":"2.0","id":3,"result":{"prompts":[
  {"name":"demo-skill","title":"demo-skill","description":"Demo skill for the smoke test.",
   "arguments":[{"name":"args","description":"Optional request to apply the skill's instructions to. …"}]}]}}
```

`prompts/get` 的 `content.text` 就是 `<skill name="demo-skill" location="…/SKILL.md">` … 那一块，
末尾接调用方给的 `args`。

## 权限

这个进程**没有终端**。需要确认的调用按「无人可问就拒绝」处理（与 RPC、eval、serve
的默认一致）。想放开就用权限规则（`permissions.json`）明确允许，或在配置里把该工具
设为 allow——不要靠对端模型「应该不会乱来」。

resources / prompts 都是只读盘点：读文件走的是 `executor.ReadFile`，读取范围被上面的
包含规则夹住；它们不会写、不会跑命令，也不额外申请权限。

## 兼容性验证

- **进程内原始 JSON-RPC 客户端**（`mcp/server_surface_test.go` 的 `wireClient`，管道 +
  真 `Serve`）：覆盖 `resources/list`、`resources/read`、`prompts/list`、`prompts/get`、
  两条 `list_changed` 通知、以及越界/符号链接/穿越/超大/二进制/未知 prompt 的报错码。
  之所以自己写而不用现成 client：`list_changed` 是带外消息，越界必须被看成 error。
- **harness 自己的 MCP 客户端连 harness 自己的服务端**（子进程 stdio）：
  `TestClientReadsWorkspaceResources` 用 `client.ListResources` / `ReadResource` 跑真回合，
  并与 `TestClientTalksToOurServer`（工具）一起守住两边各改一半的情况。
- **`harness mcp-serve` 真二进制 stdio 回放**：上面那一节就是。

## 已知边界

- 只支持 stdio：HTTP/SSE 传输的 server 端未实现。
<<<<<<< HEAD
- 单连接、串行调用；没有 `list_changed` 通知（工具集在启动时固定）。
- `ask_harness` 的预算跟随 `-timeout`（不再是固定的 10 分钟）；`-timeout <= 0` 时用
  2 分钟兜底。超时只能取消遵守 context 的运行，第三方代码硬忽略 context 时协程要等它
  自己返回。
=======
- 单连接、串行调用；`tools.listChanged` 固定 `false`，工具集在启动时固定。
- `sampling`、`logging`、`roots` 未实现；`resources/subscribe` 未实现也**不声明**。
- resources 只服务 UTF-8 文本：图片/二进制用 `read` 工具（它支持 PNG/JPEG/WebP/GIF）。
- 远端执行器（docker/ssh）下 `resources/list` 为空，只有 `resources/read` 可用。
- 隐藏文件/目录不暴露（`.git`、`.harness`、`.env`…）：刻意如此，凭据不该变成资源 URI。
- 越界拒绝的文案来自 `tools` 的 resolver，因此**继承它的既有边角**：如果越界路径的中段
  是一个文件而非目录（`/etc/hosts/x`），错误里会出现宿主文件系统的 `not a directory`
  文案。这不是资源层新增的通道——同一个 `read` 工具在默认白名单里，回的是同一句话；
  常规的「越界文件存在 / 不存在」两种情况仍然完全同文（有测试钉着）。
- `list_changed` 只由 SIGHUP / 内部 reload 触发，没有文件系统监听；工作区文件改动本身
  不发通知（列表本身实时，所以也不需要）。
- `ask_harness` 的预算固定 10 分钟，没有按调用传入的 timeout。
>>>>>>> origin/main
- 真实第三方宿主（Claude Desktop 等）未验证：验证手段是自己客户端 + 手工 stdio 回放。

## 测试

```bash
<<<<<<< HEAD
go test ./mcp/ -run 'TestServer|TestClientTalksToOurServer'
go test ./mcp/ -run 'Ask|Timeout' -v
go test ./cmd/harness/ -run 'TestSelectServerTools|TestAdaptTool'
=======
gofmt -l mcp/
go vet ./mcp/
go test ./mcp/ -run 'Resource|Prompt|Server' -v
go test ./mcp/ -count=1
>>>>>>> origin/main
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「MCP 服务端：把工具借给别的宿主（[mcp/server.go](../mcp/server.go)、[cmd/harness/mcp_cli.go](../cmd/harness/mcp_cli.go)、[docs/mcp-serve.md](mcp-serve.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### MCP 服务端：把工具借给别的宿主（[mcp/server.go](../mcp/server.go)、[cmd/harness/mcp_cli.go](../cmd/harness/mcp_cli.go)、[docs/mcp-serve.md](mcp-serve.md)）

```bash
harness mcp-serve                        # 默认暴露 read/grep/repo_map/webfetch/document/knowledge/memory 读类工具
harness mcp-serve -tools read,grep       # 精确白名单；名字不存在启动即报错
harness mcp-serve -agent                 # 追加 ask_harness：一句话驱动整个 agent
```

harness 之前一直是 MCP 客户端，这次是反方向：stdio 上的 JSON-RPC 2.0，`initialize` /
`notifications/initialized` / `tools/list` / `tools/call` / `ping`，stdout 只属于协议。
工具级失败（`IsError`）作为**结果**返回，协议错误才用 error；工具 panic 被接住变成
`-32603`。

默认只暴露读类工具，`bash`/`process`/`tool_forge` 必须 `-allow-shell`——把「谁能跑命令」
从「用户点同意」变成「对端模型决定」需要打字越过一道坎。这个进程没有终端，需要确认的
调用按「无人可问就拒绝」处理。**兼容性由一条端到端测试守着**：harness 自己的 MCP 客户端
连自己的服务端跑完整回合。细节见 [docs/mcp-serve.md](mcp-serve.md)。
