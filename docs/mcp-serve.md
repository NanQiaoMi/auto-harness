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
| `-agent` | 追加 `ask_harness`：一句话驱动整个 agent，返回最终回答 |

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
- `ask_harness` 的预算固定 10 分钟，没有按调用传入的 timeout。
- 真实第三方宿主（Claude Desktop 等）未验证：验证手段是自己客户端 + 手工 stdio 回放。

## 测试

```bash
go test ./mcp/ -run 'TestServer|TestClientTalksToOurServer'
go test ./cmd/harness/ -run 'TestSelectServerTools|TestAdaptTool'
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
