# serve：把 harness 变成服务

CLI、RPC、JSON 三种模式都假设「有人坐在 agent 旁边」。服务不能这样假设：它要能**发起
一次运行、跟着看事件、替用户回答审批问题、再取回结果**，而且这些都要在网络上完成，
同时还有其他运行在跑。

`harness serve` 用零依赖的标准库 HTTP 实现了这四件事，事件流**直接复用 `--mode json`
的记录**——Web 客户端不该为了看运行进度去学第二套词汇。

```bash
harness serve -addr 127.0.0.1:8080 -token "$HARNESS_SERVE_TOKEN"
```

## 端点

| 方法 | 路径 | 作用 |
|---|---|---|
| POST | `/v1/runs` | 起一次运行：`{"prompt": "...", "model"?, "profile"?, "pack"?, "images"?}` → `202 {id, session_id, events}` |
| POST | `/v1/sessions/{id}/runs` | 在已有会话上续跑，body 与 `/v1/runs` 相同；会话不存在 404、正被别的运行占用 409 |
| GET | `/v1/runs` | 本服务知道的运行 |
| GET | `/v1/runs/{id}` | 单次运行：是否结束、结果文本、StopReason、错误、记录数 |
| GET | `/v1/runs/{id}/events` | SSE：记录流，`?from=N` 从第 N 条重放；结束时发 `event: end` |
| POST | `/v1/runs/{id}/abort` | 停止运行，并把它挂着的审批问题全部判否 |
| POST | `/v1/runs/{id}/prompt` | 往同一会话追加一条消息（跑完后返回 409） |
| GET | `/v1/sessions` | 运行写过的会话（每个会话一行，`busy` 表示正有运行在写它） |
| GET | `/v1/approvals` | 等待回答的权限问题 |
| POST | `/v1/approvals/{id}` | 回答一个：`{"allow": true|false, "reason"?}` |
| GET | `/healthz` | 存活探针，**唯一不需要 token 的端点** |
| GET | `/metrics` | Prometheus 文本：运行计数、事件数、在线运行、待审批数、运行时长 |
| GET | `/openapi.json` | OpenAPI 3.1 文档（手写，端点变了就改它） |
| GET | `/` | 单页 Web 客户端 |

**工作流**（定义内联，见下）：

| 方法 | 路径 | 作用 |
|---|---|---|
| POST | `/v1/workflows` | 起一个工作流：`{"definition": {...}}` → `202 {id, events, state}` |
| GET | `/v1/workflows` | 本服务起过的工作流（按 `wf-` 前缀区分于普通运行） |
| GET | `/v1/workflows/{id}` | 状态与结果（`result.text` 是一行一个步骤的摘要） |
| GET | `/v1/workflows/{id}/events` | 同一个 SSE 流 |
| POST | `/v1/workflows/{id}/abort` | 停止（取消运行上下文） |

## 鉴权

- `-token`（或 `HARNESS_SERVE_TOKEN`）设置 Bearer；缺省不设置时会在 stderr 警告
  「任何本地进程都能驱动这个服务」。
- 用 `subtle.ConstantTimeCompare` 比较，避免时序侧信道。
- 默认监听 `127.0.0.1:8080`：一个会改文件的服

  务不应该意外暴露在网络上。
- **没有 TLS**：跨机器部署请放在反向代理后面。

## 事件流：为什么不是 EventSource

SSE 的标准客户端 `EventSource` **不能带 Authorization 头**。把 token 塞进查询串又会
写进每一条访问日志。所以内置 Web 客户端用 `fetch()` + 流式 reader 自己解析
`data:` 帧；任何其他客户端也能这么做（或者用能设头的 SSE 库）。

记录是 `--mode json` 的同一批记录：`session` 头、`agent_start`、
`tool_execution_start/end`、`message_update`（只带增量）、`agent_settled` 等。

## 审批：HTTP 版的 fail-closed

权限守卫问「这个调用允许吗」时，`serve` 把它变成一个待回答的问题：

```text
guard → serve.Approver → approvalStore（悬挂的 channel）→ POST /v1/approvals/{id}
```

- **超时即拒绝**（默认 2 分钟，`Options.ApprovalTimeout`），与「无交互会话就拒绝」同一条
  规则。
- **运行结束/中止/服务关闭**时，它挂着的所有问题一并判否——死掉的运行给出的问题永远
  不会有有用的答案。
- **传输失败也判否**：`httpApprover` 把错误翻成「不允许」而不是「运行失败」，一个断掉的
  审批通道不该毁掉整次运行。

运行时侧新增 `Options.Approver`：注入了就代替终端提示或非交互拒绝。这个钩子对嵌入方
（IDE、自家 UI）同样可用。

## 运行的生命周期

**运行属于服务，不属于发起它的那个 POST。** 这是实测踩过的坑：把 `r.Context()` 交给
`Build`，客户端一收到 202 就断开，运行立刻被取消（表现是 `stop_reason: "aborted"`、
错误 `context canceled`）。现在服务持有一个 `base context`，`Close`/停机时才取消，
并有专门的回归测试盯着。

每个 HTTP 运行都有**自己的 runtime**：独立会话、工具注册表、agent 和事件总线。运行之间
不共享状态；要共享就共享工作区（由 Git 检查点兜底）。

## 接到真实 runtime 上

`serve` 包不知道 runtime 存在，它只认三个接口（`SessionBackend` 是可选的）：

```go
type Backend interface { Start(ctx, StartRequest, Approver, runID) (Run, error) }
type SessionBackend interface {
    Backend
    StartSession(ctx, sessionID string, StartRequest, Approver, runID) (Run, error)
}
type Run interface {
    ID() / SessionID() / Records() <-chan string / Prompt() / Abort() / Result() / Done() / Close()
}
```

后端没实现 `SessionBackend` 时，续跑端点答 501 而不是悄悄开一个新会话：客户端以为
自己接上了旧对话、模型却没看到历史，正是这个功能要防的事。`StartSession` 用
`serve.ErrSessionNotFound` 报告「没有这个会话」，端点据此回 404。

`cmd/harness/serve_cli.go` 里的 `runtimeBackend` 是唯一知道两边的地方：它每跑一次就
`runtime.Build`，把 `jsonout` 的 JSONL 拆成记录（`recordWriter`），把审批接到
`httpApprover`，`Abort` 取消该运行的 context。所以换了传输（WebSocket、gRPC）只要换
一层壳。

## 已知边界

- **续跑复用 CLI 的载入路径**：`POST /v1/sessions/{id}/runs` 只把 id 交给
  `runtime.Options.SessionID`，由 `session.Load` 读历史——和 `harness -session <id>`
  同一段代码，没有第二套会话读取逻辑。会话不存在是 404，文件损坏仍是 502。
- **占用判定只看本进程**：409 的依据是服务自己的运行表（会话 id → 活着的运行），
  覆盖的是「同一个服务被两个客户端同时续跑」。另开一个 `harness` 进程或手工编辑会话
  文件不在保护范围内。
- **会话 id 从路径来**：只接受不含路径分隔符与 `..` 的 id（会话名是时间戳），
  转义的分隔符（`..%2F..%2Fx`）到不了会话目录。
- **单进程**：没有多租户、配额或用户体系；要这些请在前面加一层网关。
- **事件环形缓冲 4096 条**：超出后最早的记录被丢弃，`?from=` 得到的起点会比请求的晚
  （客户端按收到的第一条记录对齐即可）。
- **没有持久化**：服务重启后运行与待审批全部丢失；会话文件仍在 `~/.harness/sessions`。
- **慢客户端会丢事件**：记录通道满时丢弃而不阻塞 agent，需要完整历史请读会话文件。
- **真实模型未验证**：本机没有 key，端到端验证停在「provider 返回 401，运行以
  `stop_reason: error` 正确结束」这一步。

## 实测一次

```bash
harness serve -addr 127.0.0.1:18083 -token smoke &
curl -s http://127.0.0.1:18083/healthz                       # {"ok":true,"runs":0}
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18083/v1/runs   # 401
curl -s -H 'Authorization: Bearer smoke' http://127.0.0.1:18083/v1/runs    # {"runs":[]}
curl -s -X POST -H 'Authorization: Bearer smoke' -H 'Content-Type: application/json' \
     -d '{"prompt":"say hi"}' http://127.0.0.1:18083/v1/runs
# → 202 {"id":"…","session_id":"…","events":"/v1/runs/…/events"}
curl -sN -H 'Authorization: Bearer smoke' http://127.0.0.1:18083/v1/runs/<id>/events
# → retry / session 头 / agent_start / … / event: end

# 续跑同一会话：body 与 /v1/runs 一致，历史进入上下文
curl -s -X POST -H 'Authorization: Bearer smoke' -H 'Content-Type: application/json' \
     -d '{"prompt":"and now the other one"}' \
     http://127.0.0.1:18083/v1/sessions/<session_id>/runs
# → 202 {id, session_id, events}；同一个会话上已有运行在跑 → 409；id 不存在 → 404
```

## 测试

```bash
go test ./serve/...                       # 假 backend：启动、SSE、重放、审批、超时拒绝、中止、指标、UI、OpenAPI
go test ./cmd/harness/ -run TestServe     # 记录切分、审批映射与 fail-closed、真实服务端点
```
