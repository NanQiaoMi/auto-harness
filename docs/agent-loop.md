# 一次 Run 的内部：重试、排队与 settle 边界

一次 Run 与一次补全的差别：请求重试、工具级重试、预算闸门、排队、`agent_before_settle` / `agent_settled`。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「重试、排队与 settle 边界（[agent/retry.go](../agent/retry.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 重试、排队与 settle 边界（[agent/retry.go](../agent/retry.go)）

一次 Run 的边界比「一次补全」长得多：模型可能在跑的过程中被你插一句话，网络可能抖
一下，扩展可能想在收尾前再补一件事。这三件事各自有独立的机制，共用一条时间线：

```text
input → before_agent_start → agent_start → turns → agent_end
   → 队列非空？            → 再跑一次（agent_start 又发一遍）
   → agent_before_settle   → 有 Continue / 注入消息？→ 再跑一次
   → agent_settled         ← 这才是「真的空闲了」
```

**重试**只针对一次模型请求。判定照抄 pi 的思路，但用一张正则表而不是错误类型：
**不可重试的判定优先**——额度耗尽、账单、鉴权失败、模型不存在、上下文超长这些
再试一次也是同样的结果；其余命中限流（429 / overloaded）、服务端故障（5xx）、传输
中断（ECONNRESET / 裸 `EOF` / unexpected EOF / 流被打断）的才重试——裸 `EOF` 是网关
在响应之前把连接掐了，`net/http` 报成 `Post "…": EOF`，和正常结束流不是一回事（正常
结束在 `streamOnce` 里是 `io.EOF`，算成功，到不了分类器）。普通故障的退避是
`base * 2^(attempt-1)` 并封顶（默认 1s 起、60s 封顶），`max_retries` 为负即关闭。
429/限流是单独一档：优先按响应头 `Retry-After` 等待，没有头时从 5s 起翻倍并加
jitter，次数默认 6 次（`rate_limit_retries`），一次请求等限流的总时长受
`rate_limit_retry_budget_ms`（默认 120s）和 ctx 双重约束。
一个关键约束：**只有一段内容都没流出去时才重试**。一旦 delta 已经开始进转录，第二
次尝试会把同一句话打印两遍，所以中途断流直接报错而不是重试。每次尝试都会发
`request_start`，重试前发 `retry` 事件（原因、第几次、退避毫秒数、`kind` 标明
`transient` 还是 `rate_limit`），所以观测者既能算出总耗时也能显示「正在重试」。

**工具级重试**是另一层，解决的是「一次 `bash` 超时、一次网络工具失败，模型得自己
再发一次调用」。工具用 `Retryable` 声明自己的失败是暂时的，agent 就用同一套退避重跑
这次调用（`tool_max_retries` 默认 1，负数关闭；`tool_retry_delay_ms` 默认 500ms 起、
翻倍、封顶 `retry_max_delay_ms`）。边界只有一条，但很关键：**只有 `error` 返回会
重试，`Result{IsError: true}` 不会**——后者是工具的答案（命令退出码非零、文件不存在），
重跑一遍只会得到同样的答案，那是模型该看到的信息，不是基础设施故障。进程扩展的
`tool.execute` 传输失败返回 `error` 而不是 `IsError`，所以进程重启后可以再试一次。
声明 `Retryable` 的工具必须**幂等**：agent 用同样的参数重发，半途生效的写操作会被
做第二遍。重试前发同一个 `retry` 事件，`e.Data["tool"]` 说明是哪个工具，`attempt` /
`maxAttempts` / `delayMs` 语义与模型请求一致。运行被中止时退避立即中断，不会让用户
等满一个退避周期。

**工具契约**在调用真正发生前兜底。参数先按工具声明的 JSON Schema 子集校验（`type` /
`required` / `enum` / `minimum` / `maximum` / `pattern` / `items` /
`additionalProperties`），错误带字段路径，作为 `IsError` 结果回到模型而不是终止运行；校验
发生在 `tool_call` hook 之后，所以扩展仍可改写参数，也发生在工作区检查点之前，坏调用不会
留下快照。声明了 `Timeout` 的工具按单次尝试计时，超时变成一条可读的工具错误且不重试；
`MaxResultBytes` 默认 256 KiB，超出时完整输出写入会话 artifact，模型只看到截断文本和
artifact 路径。工具还可以返回 `Structured` JSON，MCP 的 `structuredContent` 和进程扩展的
`structured` 都会原样带到 `Result`。耗时、原始字节数、是否截断和 artifact 路径会进入
`tool_execution_end`、JSON/RPC 输出和遥测（`pi.harness.tool.duration` 直方图）。细节见
[docs/tool-contracts.md](tool-contracts.md)。

**预算闸门**给一次运行一个 token 上限（`max_run_tokens`，或 CLI `-max-run-tokens`）。
计数是 `input + output + cacheRead + cacheWrite`——缓存命中的 token 也是 provider 处理
过的，不算进去的话一次缓存命中率高的运行看起来像免费的。检查发生在**每轮之间**，所以
一次运行最多超支一个请求：下一个请求多大只有构造出来才知道，而构造本身就是大头。到
点后历史原样保留、`Result.BudgetExceeded` 置位、返回 `ErrBudgetExceeded`，并且
`agent_settled{aborted:false}` 照常发出——这是「按预算停下」，不是用户中止，扩展不该
以为出了故障。

**排队**解决的是「模型还在干活，你又敲了一句话」。这句话不会被拒绝，也不会打断当前
轮：它进队列，由正在跑的这次 Run 在**安全的位置**取走——`turn_end` 之后（助手消息
和工具结果都已落进历史，绝不会插在工具调用和它的结果之间），以及每次底层 run 结束
之后。`Enqueue` 永远不因为「没有正在跑」而报错，所以「RPC 已接受这次运行」和「运行
真的开始」之间那个小窗口不会丢输入；`Run` 入口也会先清一次队列。REPL 和 TUI 因此
把 `Run` 放到后台 goroutine，主循环继续读行：跑着的时候敲的行显示 `[queued: …]`
并入队，斜杠命令和 `!` 快捷照常可用（它们不碰模型）。RPC 的 `prompt` 同理，响应里
的 `disposition` 是 `started` 还是 `queued`。

**settle 边界**是扩展在自动工作结束前的最后决策点：`agent_before_settle` 的 handler
可以置 `e.Continue` 再跑一轮，或者往 `e.Messages` 里塞消息（塞了也会续跑）。它和
`turn_end` 的区别是层次：`turn_end` 在一轮之内，settle 在整次 run 之后。续跑有上限
（8 轮），否则一个每次都要求续跑的 handler 会让 agent 永远忙不完、提示符永远不回来。
**中止的运行不经过 settle 边界**，直接发 `agent_settled{aborted:true}`——用户按了
Ctrl+C 之后不该再有扩展把活接着干下去。

所以 `agent_end` 不是「跑完了」：它后面可能还跟着排队消息、一次重试或一次续跑。
真正可以当作空闲信号的是 `agent_settled`，这也是 RPC 客户端和 JSON 流消费者应该等
的那条记录。
