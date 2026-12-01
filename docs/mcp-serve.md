# mcp-serve：把 harness 的工具暴露给别的宿主

harness 一直是 MCP 的**客户端**：连数据库、浏览器、文件系统那些 server。这个包是
反方向——harness 变成 server，让编辑器、桌面客户端、另一个 agent 调用它已有的工具。

```bash
harness mcp-serve                      # 默认只暴露读类工具
harness mcp-serve -tools read,grep     # 显式白名单
harness mcp-serve -tools all -allow-shell   # 把 bash 也放出去（危险）
harness mcp-serve -agent               # 额外暴露 ask_harness
```

协议走 stdio：一行一个 JSON-RPC 2.0，**stdout 只属于协议**，诊断全在 stderr。

## 暴露面

| 选项 | 暴露 |
|---|---|
| 默认 | `read`、`grep`、`repo_map`、`webfetch`、`websearch`、`document`、`knowledge_search`、`knowledge_list`、`memory_search`（本 build 缺的自动略过） |
| `-tools a,b` | 精确白名单；名字不存在 → 启动就报错（不是悄悄少一个工具） |
| `-tools all` | 注册表里全部工具，但 `bash`/`process`/`tool_forge` 仍需 `-allow-shell` |
| `-agent` | 追加 `ask_harness`：一句话驱动整个 agent，返回最终回答；可选 `timeout_seconds`，上限是 `-timeout` |

**为什么默认是读类**：`bash`、`process`、`tool_forge` 能跑用户能跑的任何东西。把它们
暴露给另一个 agent，等于把「谁的权限」这个问题从「用户点同意」变成「对端模型决定」。
显式 `-allow-shell` 是一个需要打字才能越过的坎。

**为什么显式名单里的未知名字要报错**：客户端看不到它以为存在的工具时会静默降级，
排查成本远高于启动失败。

## 协议实现

| 方法 | 行为 |
|---|---|
| `initialize` | 回 `protocolVersion`（客户端版本一致就回同一版本，否则回我们支持的）、`capabilities.tools`、`serverInfo`、`instructions` |
| `notifications/initialized` | 不回应（通知没有 id） |
| `tools/list` | 白名单工具的 `name`/`title`/`description`/`inputSchema`（直接复用工具的 JSON Schema） |
| `tools/call` | 调工具；工具级失败（`IsError`）作为**结果**返回，协议错误才用 error |
| `ping` | `{}` |
| 其它 | `-32601 method not found` |
| 坏 JSON | `-32700 parse error`（无 id，按规范用 null/0） |

工具内部 panic 会被 `safeCall` 接住并变成 `-32603`：一个坏工具不该带走整个 server。
调用是**串行**的——这些工具共享一个工作区，客户端想要并行可以开多个连接。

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

```bash
$ printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read","arguments":{"path":"greeting.txt"}}}' \
  | harness mcp-serve
{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18", …}}
{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"read", …}, …]}}
{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"     1\thello\n"}]}}
```

本机实测：8 个工具（`websearch` 因没配搜索 provider 被自动略过）、`read` 返回带行号的
文件内容、stderr 只有两行诊断。

## 权限

这个进程**没有终端**。需要确认的调用按「无人可问就拒绝」处理（与 RPC、eval、serve
的默认一致）。想放开就用权限规则（`permissions.json`）明确允许，或在配置里把该工具
设为 allow——不要靠对端模型「应该不会乱来」。

## 兼容性验证

`mcp/server_test.go` 里有一条端到端测试：**harness 自己的客户端连 harness 自己的
server**（把测试二进制当子进程跑 `Serve(os.Stdin, os.Stdout)`），覆盖握手、工具发现、
真实调用、未知工具报错。客户端与服务端各改一半也能被这条测试抓住。

## 已知边界

- 只实现 `tools` 能力：`resources`/`prompts`/`sampling` 都没做，`resources/list` 会
  返回 `-32601`（客户端应该在 capabilities 里看到只有 tools 就不调用）。
- 只支持 stdio：HTTP/SSE 传输的 server 端未实现。
- 单连接、串行调用；没有 `list_changed` 通知（工具集在启动时固定）。
- `ask_harness` 的预算跟随 `-timeout`（不再是固定的 10 分钟）；`-timeout <= 0` 时用
  2 分钟兜底。超时只能取消遵守 context 的运行，第三方代码硬忽略 context 时协程要等它
  自己返回。
- 真实第三方宿主（Claude Desktop 等）未验证：验证手段是自己客户端 + 手工 stdio 回放。

## 测试

```bash
go test ./mcp/ -run 'TestServer|TestClientTalksToOurServer'
go test ./mcp/ -run 'Ask|Timeout' -v
go test ./cmd/harness/ -run 'TestSelectServerTools|TestAdaptTool'
```
