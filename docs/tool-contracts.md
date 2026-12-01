# 工具契约：校验、超时、结果上限与结构化输出

工具是模型和外部世界之间唯一的边界。一个工具出错时，最坏的结果不是「命令失败」，而是
失败信息以模型看不懂的形式出现：参数错误在工具内部 panic、超长日志把上下文撑爆、一次
卡住的调用让整次运行失败。P1-4 把这些边界收进内核，工具作者只需要声明契约。

## 1. 参数校验

`tools.ValidateArguments(schema, args)` 在工具执行前检查参数。它实现 JSON Schema 的一个
零依赖子集：

| 关键字 | 行为 |
| --- | --- |
| `type` | `string` / `number` / `integer` / `boolean` / `array` / `object` / `null`，也支持类型数组 |
| `required` | 对象必须包含的字段 |
| `enum` | 值必须等于其中一个枚举项；数字按数值比较（`1` 与 `1.0` 等价） |
| `minimum` / `maximum` | 数值边界 |
| `pattern` | 字符串正则；非法正则作为可读错误返回，不 panic |
| `items` | 数组元素递归校验 |
| `additionalProperties` | `false` 拒绝未声明字段；schema 形式递归校验未声明字段；缺省允许 |

参数按 `json.Decoder.UseNumber()` 解码，所以 `1.0` 和 `1e3` 这类整数值不会被误判为
字符串或浮点。空参数（provider 对无参调用常省略 `arguments`）按 `{}` 处理；如果 schema
声明了 `required`，仍然会被拒绝。

不支持的 JSON Schema 关键字（`oneOf`、`anyOf`、`$ref`、`patternProperties`、`format`
等）会被**忽略**，而不是猜测或拒绝。工具 schema 来自第三方扩展和 MCP server，内核不能
假设它们只用自己认识的写法；校验只覆盖能确定的部分，其余仍由工具自己负责。`patternProperties`
存在时也不启用 `additionalProperties: false`，避免把合法字段误判为多余。

一次最多报告 5 个错误，避免大数组把上下文塞满。错误文本带字段路径，例如：

```
invalid arguments for configure: arguments.mode: value string "slow" is not one of string "fast", string "safe"
```

校验发生在 `tool_call` hook 之后、工作区检查点之前：

1. 扩展可以先改写 `e.ToolCall.Arguments`（例如把旧字段名迁移成新名字），校验看到的是
   改写后的参数；
2. 参数不合法时不会执行工具，也不会创建检查点——一次坏调用不该留下一个工作区快照。

错误以 `Result{IsError: true}` 返回给模型，不是 `Run` 的致命错误；模型可以据此修正参数
再试一次。

## 2. 超时

`Tool.Timeout` 按**单次尝试**生效，零值表示不启用通用超时（工具仍受自身 transport 和
运行取消约束）。超时后：

- 工具收到 `ctx.Done()`，应尽快返回；如果它已经产出了部分文本，这段文本会保留；
- 结果变成 `IsError: true`，并附上 `[tool timed out after ...]`；
- **不会重试**。超时不代表调用没有生效，自动重发可能把半完成的写操作做第二遍；
- 父运行取消仍然按取消处理，不会伪装成超时。

进程扩展可以在 manifest 里写 `"timeout_ms": 1500`，MCP 工具则沿用 MCP client 自己的
请求超时（当前 60s）。

## 3. 结果上限与 artifact

`Tool.MaxResultBytes` 是文本结果的上限：

- `0` 使用默认值 `256 KiB`；
- 负数关闭上限；
- 正数按字节截断，并且**不会切断 UTF-8 字符**。

超过上限时，完整输出先写入会话 artifact store，再把模型看到的内容截到上限并追加一行
标记：

```
[tool output truncated: 262144 of 1048576 bytes shown; full output: /.../artifacts/<session>/tool-<call-id>-<tool>.txt]
```

`Result` 同时携带 `Truncated`、`OriginalBytes`、`ArtifactPath`，所以 TUI/RPC/评测可以
区分「工具真的只输出了这么多」和「内核截断了」。内置 `read`/`bash`/`git` 仍有各自的
30k 字符上限；它们先截断，通用上限是最后一道保险。

artifact 目录和 `contextmgr` 共用：默认 `<session_dir>/artifacts/<session-id>/`，目录
`0700`、文件 `0600`。它可能包含构建日志、文件内容等原始数据，按本地运行数据对待。

## 4. 结构化结果

`tools.Result.Structured json.RawMessage` 让工具在文本之外返回机器可读结果：

- Go 工具直接设置 `Structured`；
- MCP 工具把 `structuredContent` 原样带出；
- 进程扩展在 `tool.execute` 的结果里返回 `"structured": {...}`。

文本和结构化结果是并列的，不是二选一。MCP server 只返回 `structuredContent` 时，文本
回退为它的 JSON 字符串，保证模型至少能看到内容；两个都有时，模型读文本，调用方读
`Structured`。

## 5. 观测

每次工具执行结束，`Result` 带 `DurationMS`、`Truncated`、`OriginalBytes`、`ArtifactPath`。
这些字段出现在：

- `tool_execution_end` 事件的 `e.ToolResult`；
- JSON 输出模式的 `result` 记录（`durationMs` / `truncated` / `originalBytes` /
  `artifactPath` / `structured`）；
- RPC 事件同样的字段；
- 遥测 span `pi.harness.tool` 的结束属性：`tool_duration_ms`、`tool_original_bytes`、
  `tool_result_bytes`、`tool_truncated`；
- 直方图 `pi.harness.tool.duration`（毫秒，按工具名和是否报错分标签）。

遥测只记录大小和耗时，不记录工具参数或输出内容。

## 6. 进程扩展示例

```json
{
  "name": "demo",
  "tools": [{
    "name": "fetch",
    "description": "fetch a URL",
    "parameters": {"type": "object", "properties": {"url": {"type": "string"}}, "required": ["url"]},
    "retryable": true,
    "timeout_ms": 10000,
    "max_result_bytes": 131072
  }]
}
```

`tool.execute` 的结果可以是：

```json
{"content": "fetched 42 bytes", "structured": {"status": 200, "bytes": 42}}
```

Python SDK 的 `ExtensionServer.tool(..., timeout_ms=..., max_result_bytes=...)` 和
`ToolResult(..., structured=...)`，TypeScript 的 `ManifestTool` / `ToolResult` 类型都已
同步这些字段。

## 7. 已知边界

- 校验是子集，不是完整 JSON Schema：`oneOf`/`anyOf`/`$ref`/`format` 不做语义校验。
- `enum` 目前接受 `[]any` 和 `[]string`；用 Go 的 `[]int` 之类强类型切片写 schema 时
  枚举不会被识别（内置工具使用 `[]any`/`[]string`）。
- 超时按单次尝试计时，不包含排队的等待时间。
- 结果上限只作用于文本 `Content`；图片和 `Structured` 不受这个字节数限制。
- 截断后的文本仍会进入会话历史；需要完整内容时，模型应使用 `read` 读取 artifact 路径。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「文件变更队列」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 文件变更队列

同一文件的改动必须串行——两个并发 edit 读到同一份旧内容、写回两份新内容，其中一份就被
覆盖了。`tools/mutation_queue.go` 给每个**真实路径**（`EvalSymlinks` 后的路径，
文件还不存在时用解析后的绝对路径）一条队列：

- 同一文件的改动排队执行，一个接一个，不交错；
- 不同文件的改动仍然并行。

`write` 和 `edit` 两个内置工具都走这条队列。
