# 把 harness 当子进程驱动（RPC 模式）

把 harness 当长驻子进程驱动：JSONL 分帧、响应与事件共用一条流、命令清单、关机与权限语义。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「RPC 模式（[rpc/](../rpc/)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## RPC 模式（[rpc/](../rpc/)）

REPL 是给人用的。要把 harness 嵌进 IDE、脚本（任何语言）或者自制的 UI 里，
`-rpc` 让它变成一个**长驻子进程**：stdin 收 JSON 命令，stdout 吐 JSON 记录。

```bash
./bin/harness -rpc
```

```json
{"id":"r1","type":"prompt","message":"解释一下这个项目的结构"}
{"id":"r1","type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}
{"type":"agent_start","data":{"type":"agent_start"}}
{"type":"message_end","data":{"message":{"role":"assistant","content":"……"}}}
{"type":"agent_settled","data":{"aborted":false}}
```

**stdout 归协议所有**：RPC 模式下模型文本、工具提示、诊断全部走 stderr，stdout 上
只有 JSON 记录。一个读 stdout 的客户端永远不该看到别的东西。

分帧是严格的 JSONL：记录之间只隔一个 LF。记录里的字符串可以含 U+2028 / U+2029
（那在 JSON 里是普通字符），所以切分**只能**按 LF——按行切但也切 U+2028 的读法会把
一条记录劈成两半。CRLF 的客户端也接受。

**响应和事件共用一条流**，所以客户端要**按 ID 关联**，不能按顺序猜：

| 记录 | 形状 | 说明 |
|------|------|------|
| 响应 | `{"id":"…","type":"response","command":"…","success":true,"data":{…}}` | 回答一条命令；`error` 说明失败原因 |
| 事件 | `{"type":"…","data":{…}}` | 会话活动：`agent_start` / `turn_start` / `message_update` / `tool_execution_start` / `request_start` / `retry` / `agent_end` / `agent_before_settle` / `agent_settled` …；`reason` 说明原因（`retry` 是错误文本，会话事件是 `new` / `fork` / `reload`），`retry` 另带 `attempt` / `maxAttempts` / `delayMs` |

命令清单：

| 命令 | 参数 | 作用 |
|------|------|------|
| `prompt` | `message` | 发一句话给模型。**响应在运行开始时就回**，`data.disposition` 是 `started`，答案走事件流。**运行中再发**是 `queued`：消息进队列，由正在跑的那次运行在 `turn_end` 后取走 |
| `abort` | — | 停掉当前运行 |
| `new_session` | — | 开一个新会话 |
| `get_state` | — | 当前模型、会话 id、消息数、是否在跑 |
| `get_messages` | — | 对话历史 |
| `set_model` | `model` | 换模型 |
| `get_available_models` | — | 已知模型列表 |
| `set_thinking` | `enabled` | 开关思考模式 |
| `compact` | — | 压缩历史 |
| `bash` | `command` | 跑一条 shell 命令（走同一个 bash 工具，沙箱和权限照样生效） |
| `get_session_stats` | — | token 用量统计（含缓存读/写与降级次数） |
| `get_context` | — | 上下文窗口、prompt 预算、当前估算与最近一次自动压缩 |
| `get_entries` / `get_tree` | — | 会话树的 entry |
| `get_last_assistant_text` | — | 最后一条助手消息 |
| `set_session_name` | `name` | 给会话命名 |
| `get_commands` | — | harness 知道的斜杠命令（内置 + 模板 + skill） |
| `get_profile` | — | 当前 Agent 环境：profile 来源、选择模式、活跃工具、环境变量键（不返回值） |
| `get_plugins` | — | 已发现插件的名称、版本、路径、是否被 profile 选择和加载状态 |
| `get_checkpoints` | — | 工作区检查点，最新在前，带 `current` / `differs` 标记 |
| `create_checkpoint` | `label?` | 手动创建一个工作区检查点 |
| `rewind_checkpoint` | `checkpoint?`, `resetHead?`, `restoreContext?` | 恢复检查点；省略 `checkpoint` 时回退到上一个更旧状态，`resetHead` 默认 `true`；`restoreContext:true` 同时把会话移回该检查点的回合边界（与 `resetHead:false` 互斥）；运行中的 prompt 结束前拒绝恢复 |
| `fork` / `clone` | `entryId` | 分叉会话 |
| `get_agents` | — | 列出委派子代理任务 |
| `get_agent` | `agentId` | 查看一个委派任务 |
| `cancel_agent` | `agentId` | 取消任务及其后代 |

**`prompt` 是异步的**：响应只说明「收下了」，答案在事件流里。客户端要等
`agent_settled`（而不是 `agent_end`——一次运行后面可能还跟着重试）才知道跑完了。

一条坏记录不会毁掉会话：JSON 解析失败回一条
`{"type":"response","command":"parse","success":false,"error":…}`，流继续。
未知命令同理。

**关掉 stdin 是有序关机**：harness 会等在跑的那次运行结束再退出——所以「发完 prompt
立刻关 stdin」的客户端仍然能拿到答案。

权限层在 RPC 模式下**不弹窗**：stdin 归协议所有，审批提示会吃掉客户端的记录。
于是模型侧的调用走「无人可问就拒绝」，客户端自己发的 `bash` 走扩展的 `user_bash`
拦截——那是用户自己的命令，不是模型的。
