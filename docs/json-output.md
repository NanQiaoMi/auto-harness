# 一次性运行的完整事件流（JSON 输出模式）

`--mode json` 的完整事件流：会话头、事件序列、增量与整条消息的分工、`agent_settled` 作为结束信号。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「JSON 输出模式（[jsonout/](../jsonout/)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## JSON 输出模式（[jsonout/](../jsonout/)）

`-print` 给的是答案，`--mode json` 给的是**整次运行**。

```bash
./bin/harness --mode json "解释一下这个项目的结构"
```

```json
{"type":"session","version":2,"id":"20261112-124721.536716000","timestamp":"2026-11-12T12:47:21.536Z","cwd":"/work"}
{"type":"agent_start"}
{"type":"turn_start"}
{"type":"request_start","request":{"provider":"openai","model":"deepseek-v4.1-flash","tools":5}}
{"type":"message_start"}
{"type":"message_update","text":"解释"}
{"type":"message_update","text":"一下"}
{"type":"message_end","message":{"role":"assistant","content":"解释一下……"}}
{"type":"turn_end"}
{"type":"agent_end","usage":{"inputTokens":969,"outputTokens":4,"cacheReadTokens":2048,"cacheWriteTokens":0}}
{"type":"agent_settled"}
```

**第一行是会话头**：消费者看到任何事件之前就知道这是哪个会话的——事件流可以存成
文件，靠头找回会话。**最后一行是 `agent_settled`**：这一行之前没有更多自动工作了，
读到它就可以停。

和 RPC 模式的区别：RPC 模式是**被驱动**的（stdin 收命令，可以来来回回），JSON 模式是
**一次性**的（给一句提示，跑完，退出）。两者共用 JSONL 分帧，但记录的形状不同——
RPC 的记录是「响应 + 事件」，JSON 模式只有「事件」。

事件名就是 harness 自己的事件名，消费者不用学第二套词汇。几个要点：

- **`message_update` 只带增量**，不带整条消息——消息本身在 `message_start` 和
  `message_end` 里。增量多了，整条消息就跟着膨胀。
- **推理的增量带 `"thinking": true`**，和答案的增量分开标记，否则同一个流里分不清
  哪段是模型在想、哪段是它在答。
- **工具调用带 `toolCall`**，工具结果带 `result`（含 `isError`）——渲染一次运行需要
  知道跑了什么、结果如何。
- **token 用量在 `agent_end` 的 `usage` 里**。
- **`retry` 记录**带 `reason` / `attempt` / `maxAttempts` / `delayMs`，工具重试另带
  `tool`，所以一次运行里的抖动是看得见的，而不是一段静默的等待。
- **`agent_settled` 是空闲信号**，`agent_end` 不是：`agent_end` 之后可能还有重试、
  排队消息或 `agent_before_settle` 的续跑，那些都会再发一次 `agent_start`。
  `agent_settled` 带 `"aborted": true` 时表示是被中止的，不是跑完的。

stdout 归事件流所有：模型文本、工具提示、诊断全走 stderr。退出码报告这次运行成功
没有，脚本不用解析流就知道该不该继续。
