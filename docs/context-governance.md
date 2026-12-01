# Context governance

`contextmgr` keeps one provider request inside the model window without
throwing away the thread of work. It is a runtime service, not an
extension: every agent entry point (REPL, one-shot, JSON, RPC, prompt
template, skill) goes through the same `Builder`.

## Goals

- Never split an assistant tool call from its tool results.
- Preserve the latest user intent and the recent working set.
- Summarize older work into a faithful, dense capsule, keeping decisions,
  paths and the plan state across repeated compactions.
- Do not send information the model already has twice: repeated tool
  results become references, and an unchanged file read becomes a short
  marker.
- Move oversized tool output out of the prompt without losing it.
- Persist an automatic compaction so a reloaded session rebuilds the
  same context.
- Degrade deterministically when the summarizer is unavailable.
- Make every decision inspectable through `/context` and `get_context`.

## Non-goals

- Reproducing a provider's exact tokenizer. The default estimator is
  deliberately conservative; applications can supply an exact one.
- Summarizing an oversized system prompt or tool schema. Those are
  instructions and contracts, not transcript; the manager warns rather
  than silently rewriting them.
- Audio/video token accounting. Static images (`llm.Image`) are
  estimated by pixel budget (256..2048 tokens) and degraded to compact
  `[image: ...]` text placeholders when older turns are summarized.
- Encrypting local session or artifact files.

## Interfaces

```go
type Builder interface {
	Build(ctx context.Context, in Input) (Result, error)
}

type Estimator interface {
	EstimateText(string) int
	EstimateMessage(llm.Message) int
	EstimateMessages([]llm.Message) int
	EstimateTools([]llm.ToolDefinition) int
}

type Summarizer interface {
	Summarize(ctx context.Context, messages []llm.Message, maxTokens int) (string, error)
}

type ArtifactStore interface {
	Put(ctx context.Context, name, content string) (string, error)
}

// Optional: the agent reports the prompt tokens a provider billed for
// the request the builder produced.
type UsageObserver interface {
	ObserveUsage(promptTokens int)
}
```

`Input` also carries a transient `State` string (the current plan block).
It is not part of the transcript; the manager uses it when generating a
capsule and the agent still injects the live state into every request.

`Builder` is the policy seam. `Estimator`, `Summarizer` and
`ArtifactStore` are the component seams. A host can replace any of them
without changing the agent loop.

`Inspector` is an optional read-only capability:

```go
type Inspector interface {
	Status(in Input) Status
}
```

The default manager implements it. `/context` and the RPC
`get_context` command use it and never return message or summary text.

## Budget

```
prompt budget = context window - maximum output - safety reserve
compact at    = prompt budget * compact_at
recent budget = min(configured recent budget, prompt budget)
```

The context window comes from the model catalog for the model selected
on that turn. An explicit `context.window` or `max_tokens` wins over the
catalog. This is why switching `/model` is safe: the next request is
budgeted for the new model, not the model used at startup.

The default estimator counts ASCII at four characters per token and
non-ASCII runes at one token each, then applies a 1.10 safety factor.
That intentionally over-estimates CJK and code-heavy prompts.

The estimator is wrapped in an `AdaptiveEstimator`. After each successful
model turn the agent reports the real prompt size (`InputTokens +
CacheReadTokens + CacheWriteTokens`); the manager compares it with the
estimate it used and adjusts the correction factor by EWMA (`alpha=0.2`),
clamped to `[0.8, 1.6]`. Requests under 256 estimated tokens are ignored,
and `context.estimate_calibration: false` disables learning for
reproducible experiments. `/context` exposes `estimateScale` and
`estimateSamples`.

## Pipeline

1. **Deduplicate** the outgoing copy: a tool result identical to an
   earlier one (same tool name, not an error, at least 256 bytes) is
   replaced by a reference to the earlier call. The transcript keeps the
   full text, so compaction can never leave a reference dangling.
2. **Measure** the whole request: system prompt, tool schemas, messages,
   tool-call arguments and envelopes.
3. **Stop early** when the estimate is at or below the compaction
   threshold; messages are returned as deduplicated.
4. **Group** messages into units. An assistant message with tool calls
   and the following tool-result messages are one unit.
5. **Split** the units into old and recent. The recent set honors both
   `keep_recent_messages` and `keep_recent_tokens`; the latest user unit
   is forced into the recent set.
6. **Summarize** the old units. When the history starts with a capsule
   from an earlier compaction, that capsule is carried forward instead of
   being summarized again: only the newly dropped units are summarized,
   then merged with the old capsule. A single new chunk and the old
   capsule take one summarizer call and see the raw new messages. A
   provider failure is a warning, not a fatal request error.
7. **Fit** the new history. Oversized tool results become artifacts;
   only complete units are dropped; a final truncation pass is the last
   resort.
8. **Persist** the compaction entry on the current session branch. The
   matching is done against `Tree().Branch()`, never against every
   entry in the file, so an abandoned branch with identical text cannot
   steal the compaction point.
9. **Emit** `session_compact` with automatic, before/after token
   estimates, prompt budget, warnings and artifact paths.

## Repeated reads

The `read` tool keeps a per-range cache: key = absolute path + normalized
`offset`/`limit`, value = SHA-256 of the whole file. A repeated read whose
hash is unchanged returns

```
unchanged: <path> (content identical to your previous read; lines 1-2000 of 412, 12873 bytes; sha256=...)
```

instead of the line-numbered content. A touch without a content change
still counts as unchanged; a content change always returns the full
window. The agent clears this cache at the start of every run, after an
automatic compaction, and whenever the outgoing request was artifactized
or trimmed (`Result.Trimmed`, `Result.Artifacts`). Those are exactly the
moments when the earlier full result may no longer be in context.

## Capsule state

The summarizer receives the current plan block (`<todo_state>`) as part of
its input, and the capsule gets a deterministic snapshot under
`[Plan state at compaction]`. Before a later merge the snapshot is
removed from the old capsule, so a long session carries one current
snapshot rather than a history of stale ones. The live `<todo_state>` is
still appended to every request after compaction, so it remains
authoritative.

If a `context` hook rewrote the outgoing messages, the manager still
compacts the request but does not persist it. The hook's temporary
content must not become part of the durable transcript.

## Artifacts

`FileArtifactStore` uses the SHA-256 of the content in the filename and
an atomic rename. Repeated builds of the same request reuse the same
path. The directory is `0700`; files are `0600`. The prompt contains an
absolute path and a UTF-8-safe preview, so the model can read the full
output with the normal `read` tool.

Artifacts contain the same raw tool output the session already records.
They are local data, not a trust boundary. Do not commit the session
directory or artifact directory to a repository.

## Failure behavior

| Condition | Behavior |
|---|---|
| below threshold | return messages (deduplicated) unchanged |
| identical tool results | later copies sent as references; transcript keeps full text |
| summary provider fails | warning; continue to fit/drop path |
| no summarizer | warning; deterministic drop when over budget |
| old capsule present | summarize only newly dropped units; merge with the capsule |
| a single tool result is huge | artifactize it, then re-measure |
| artifact write fails | warning; fall back to clipping/dropping |
| system prompt + tools exceed budget | warning; trim what can be trimmed |
| context hook rewrites request | compact request only; no session write |
| session retained suffix not found | do not write a compaction entry |
| provider usage missing or tiny | skip calibration; keep the current factor |
| estimate far off | move the factor by EWMA within `[0.8, 1.6]` |

The last row is important: writing a compaction with an empty
`firstKeptEntryId` would replace the whole branch with a summary on
reload. Skipping persistence keeps the durable state safe.

## Testing

The unit tests cover:

- no-op below threshold;
- old-history summarization with latest-user preservation;
- recursive chunking and merging;
- incremental compaction: only new units are summarized and the old
  capsule is merged in one call; the stale plan snapshot is replaced;
- hard-trim fallback without a summarizer;
- artifact content, permissions, deduplication and readback;
- tool-result deduplication: same-tool repeats become references while
  errors, short results and different tool names stay intact; persisted
  history keeps the full text;
- tool-call/tool-result unit integrity;
- summary failure fallback;
- adaptive estimate: EWMA movement, clamps, sampling floor, disabled
  mode and concurrent observation;
- model-switch budget resolution and explicit overrides;
- automatic compaction persistence, reload and branch selection;
- no persistence when a context hook rewrites the request;
- RPC `get_context`.

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「上下文治理与自动压缩」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 上下文治理与自动压缩

上下文治理是运行时内核的一部分，不依赖扩展。每次请求 Provider 之前，`contextmgr`
都会重新估算一次完整请求（系统提示词 + 工具 schema + 消息 + 工具调用参数）：

```
可用窗口 = 模型上下文窗口 - 本次最大输出 - tokenizer 安全余量
压缩阈值 = 可用窗口 × 75%
```

低于阈值时请求原样发出；超过阈值时按以下顺序处理：

1. **先去掉重复**：相同工具、非错误、内容完全一致且不少于 256 字节的工具结果只保留
   第一份全文，后续发送为指向它的引用。去重只发生在发送副本上，会话与持久摘要始终
   保留全文，因此压缩后不会出现悬空引用；去重后已低于阈值就不再触发摘要。
2. **增量摘要旧消息**：历史以旧摘要开头时，只摘要新被淘汰的消息，再与旧摘要合并成
   新版胶囊（单块时一次调用）。摘要必须保留用户目标、约束、决策与理由、文件路径、
   命令与结果、错误、计划/待办状态和下一步；计划状态同时以快照形式写入胶囊，实时
   `<todo_state>` 每轮仍会注入并优先。
3. **保留近期单元**：默认至少保留最近 8 个消息单元，并受 `keep_recent_tokens`
   约束；最新一条用户消息永远保留。
4. **不拆工具调用**：assistant 的 tool calls 和其后的 tool results 是一个不可分割
   单元，压缩不会留下悬空的工具结果。
5. **大输出工件化**：超过阈值的工具输出写入会话 artifact 目录，prompt 只留下绝对
   路径和预览；模型需要细节时可以再用 `read` 读回原文件。
6. **确定性硬裁剪**：摘要器不可用或仍超预算时，从旧到新丢弃完整单元，最后才截断
   单条消息，并返回 warning。硬裁剪不会伪造摘要。

`read` 工具在同一次 run 内缓存每个路径与 offset/limit 的内容哈希。文件内容未变时，
重复读取返回一行 `unchanged: ...` 而不是整段文本；run 开始、自动压缩、或请求被
artifact/裁剪时会清空缓存，保证“未变化”只在上一次全文仍在上下文时成立。

自动压缩成功后，摘要写进当前会话分支的 `compaction` entry。重载会话时得到“摘要 +
保留消息”，不会把已压缩的原文重新塞回上下文；原始 entry 仍保留在 JSONL 文件里。
如果 `context` 事件 hook 改写了本次请求，压缩只影响这一次请求，不写回会话，避免把
扩展注入的临时内容持久化。`/model` 切换后，窗口和输出预留会按新模型的目录元数据
重新计算；显式配置的 `context.window` 和 `max_tokens` 优先。

默认估算器会在线学习一个修正系数（限制在 0.8–1.6）：每次请求成功后，用 provider
返回的真实 prompt token（输入 + 缓存读 + 缓存写）与本次估算比较，按 EWMA 调整；
`/context` 的 `estimateScale` / `estimateSamples` 可见。设置
`context.estimate_calibration: false` 可关闭，回到固定 1.10 的启发式。

`/context` 显示当前窗口、prompt 预算、估算占用、压缩阈值、artifact 目录和本进程最近
一次自动压缩；RPC 客户端用 `get_context` 读取同一份数据。诊断接口刻意不返回摘要
正文：它只报告“还剩多少空间”，不复制对话内容。

**隐私边界**：artifact 和会话文件都可能包含原始工具输出（例如构建日志、文件内容）。
默认 artifact 目录是 `<session_dir>/artifacts/<session-id>/`，目录权限 `0700`、文件
权限 `0600`。它们和会话 JSONL 一样属于本地运行数据，不应提交到仓库或上传到不受信
位置；定期清理由使用者负责。摘要和 artifact 都是数据，不会执行任何内容。

**已知边界**：默认估算器是保守启发式（ASCII 约 4 字符/token，非 ASCII 约 1
rune/token，再乘 1.10；图片按分辨率估算并封顶 2048 token/图），不是各厂商的精确 tokenizer；需要精确计费时可以实现并注入
自己的 `contextmgr.Estimator`。音频/视频暂未支持；触发上下文压缩时，被摘要的旧消息中的图片会自动降级为 `[image: ...]` 文字占位符。系统
提示词和工具 schema 本身超过预算时无法被摘要，只能告警并尽可能裁剪消息。

接口、预算公式、失败路径和测试矩阵见
[docs/context-governance.md](context-governance.md)。
