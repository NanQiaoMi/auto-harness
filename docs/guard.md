# 运行守卫（Guard）

运行守卫负责回答一个成本问题：**这次运行是在推进任务，还是在原地打转？**

模型可能反复调用同一个工具、反复读同一份没有变化的内容，或者在多轮里既不修改文件也不获得新信息。没有守卫时，这些运行只能等到 `MaxTurns` 或 token 预算耗尽，用户看到的是一个更贵、更慢、最终仍然失败的答案。守卫在运行时内检测这两类情况，先提醒模型换策略，仍然无效就停止，并记录真实的停止原因。

守卫是运行时内核能力，不是扩展：模型无法通过工具关闭它。

## 开启方式

运行时默认开启，阈值是 `3 / 4`：

```json
{
  "guard": {
    "enabled": true,
    "repeat_window": 8,
    "repeat_threshold": 3,
    "stall_turns": 4
  }
}
```

字段说明：

| 字段 | 默认值 | 含义 |
| --- | --- | --- |
| `enabled` | `true` | 显式 `false` 可关闭；profile 可用它覆盖全局默认。 |
| `repeat_window` | `8` | 在最近多少次工具调用里查找重复。 |
| `repeat_threshold` | `3` | 同一调用（工具名 + 规范化参数 + 结果）在窗口内出现多少次后介入。最小 2。 |
| `stall_turns` | `4` | 连续多少个“无修改、无新信息”的回合后介入。最小 2。 |

配置非法会在启动时直接报错。`agent` 包被直接嵌入时守卫默认关闭，由调用方显式传入 `Guard`；`runtime` 负责生产环境的默认开启，因此现有单元测试和第三方嵌入不会被悄悄改变。

## 重复调用检测

守卫对每次工具调用计算一个签名：

```text
sha256(工具名 + 规范化参数 + 是否报错 + 结果内容)
```

参数会先解析成 JSON 再重新编码，键顺序和空白不同但语义相同的参数视为同一次调用。签名保存在滑动窗口里。

- 同一签名在窗口内出现 `repeat_threshold` 次 → 注入一次 `<guard_reminder>` 用户消息，告诉模型重复不会改变结果，要求换策略。
- 模型看到提醒后，同一签名再次出现 → 以 `StopReason=loop` 终止运行。
- 如果某一回合没有触发重复，提醒标记会重置；之后再次陷入循环会重新提醒一次，而不是永久失去警告机会。
- 提醒不会和终止发生在同一回合：模型必须先看到提醒，守卫才会在下一次重复时停止，避免“模型还没收到警告就被杀”。

## 无进展检测

每个有工具调用的回合会被判定为“有进展”或“无进展”：

- **有进展**：至少一个成功的修改型工具执行（`ReadOnly=false`）；或者出现本运行从未见过的工具输出内容。
- **无进展**：没有成功修改，也没有新的输出内容。重复读到同一份文件、重复拿到同样的错误、反复执行同样的检查，都属于这一类。

连续 `stall_turns` 个无进展回合 → 提醒一次；如果下一个回合仍然无进展 → 以 `StopReason=stalled` 终止。用户发来的新消息、验证闭环注入的失败反馈等外部输入会重置停滞计数，因为它们可能改变模型接下来该做什么。

工具报错也参与检测：第一次出现的新错误算“新信息”，重复的同一错误不算；修改型工具只有成功执行才计为进展，因为失败的写入可能没有真正改变工作区。

## 提醒格式

提醒是一条持久化的 `user` 消息，在工具结果之后、下一次模型请求之前进入对话历史，因此不会破坏 `tool_call` / `tool_result` 的顺序，模型后续回合也能看到：

```text
<guard_reminder>
The same read call, with the same arguments and the same result, appeared 3 times in the last 8 tool calls. Repeating it will not change the outcome.
Change approach: inspect the actual failure, edit the relevant file, or explain what blocks you and what you need. If it repeats again, the harness will stop this run.
</guard_reminder>
```

## 停止原因

每次 `Run` 都会在 `Result.StopReason` 里给出一个确定的停止原因，`agent_settled` 事件也携带 `stopReason`：

| 值 | 含义 |
| --- | --- |
| `completed` | 正常结束：最后一轮不再请求工具，settle 也没有再要求续跑。 |
| `max_turns` | 用完了 `MaxTurns`。 |
| `budget` | 用完了 `MaxRunTokens`，同时返回 `ErrBudgetExceeded`。 |
| `loop` | 守卫检测到重复调用并终止；settle 续跑达到 8 轮上限时也归入这一类。 |
| `stalled` | 守卫检测到连续无进展并终止。 |
| `aborted` | 用户取消、上下文取消，或 `input` 钩子取消了这次运行。 |
| `error` | 模型请求或流式响应失败。 |

守卫终止返回 `Result` 而不是 error：这是主动止损，不是运行崩溃。`agent_settled.Aborted` 仍只表示取消。

## 事件与协议

守卫触发时发出 `guard_triggered` 事件，payload 是一个 `GuardReport`：

```json
{
  "reason": "repeat",
  "action": "remind",
  "tool": "read",
  "count": 3,
  "message": "repeated the read call and result 3 times in the last 8 tool calls"
}
```

- `reason`：`repeat` / `stall`；
- `action`：`remind` / `stop`；
- `stop` 时 `stopReason` 是 `loop` / `stalled`；
- JSON 输出模式：`{"type":"guard_triggered","guard":{...}}`；
- RPC 模式：事件名 `guard_triggered`，`data.guard` 是同形对象；
- `agent_settled` 在 JSON 记录里带 `stopReason`，RPC 的 `data.stopReason` 同样携带；
- SDK schema 的 `jsonout.v1` / `rpc.v1` 均包含 `guard_triggered` 和对应字段；
- TUI、普通 REPL 和 `-print` 模式显示一行 `guard: ...` 提示（JSON/RPC 以事件为准），子代理的守卫事件不会写入主对话。

## 与验证闭环、子代理的关系

- 验证闭环注入的失败反馈会被视为外部输入，重置停滞计数；验证自己的重试预算仍然独立生效。
- 子代理继承父代理的守卫配置，并在自己的运行里独立计数；子代理的 `guard_triggered` 事件带委派元数据，不会混入主对话的 UI。
- 守卫只在有工具调用的回合计数；一次普通的问答不会触发它。
- 守卫不替代 `MaxTurns`、token 预算和权限边界：它是更早、更便宜的一层止损。

## 评测

评测报表新增：

- 每次运行：`stop_reason`、`guard_reminders`、`guard_stops`；
- 每个任务/总结：`guard_reminders`、`guard_stops`、`stopped_runs`。

守卫停止不直接判任务失败：任务是否成功仍由检查决定，但 `stop_reason` 和守卫计数会保留，便于区分“检查通过但过程失控”和“检查失败”。要看守卫是否减少浪费，应比较同一模型、同一任务集在 `enabled:false` 与默认配置下的 `turns`、token 和费用。

## 已知边界

- 重复检测包含结果内容；如果工具输出每次都不同（例如带时间戳），它不会触发重复判定，但无进展检测仍可能触发。
- “新信息”按内容哈希判断，相同内容换一个文件名不算新信息；这是有意保守。
- 停滞检测按回合计数，不按 token；一个回合可能包含多次工具调用。
- 守卫提示会占用上下文；阈值过小可能误伤合理的重复检查，建议先用默认值并在评测里观察。
- 真实模型下的“浪费 token 下降”需要 key 和基线运行；当前环境没有 key，确定性测试只能证明停止原因和有界回合正确。

## 验证方式

```bash
go test ./agent -run 'Guard|StopReason' -count=1
go test ./runtime ./config ./agentprofile ./jsonout ./rpc ./eval -run 'Guard|StopReason' -count=1
```

`agent/guard_test.go` 覆盖：重复提醒/终止、参数键顺序归一化、不同结果不误报、停滞提醒/终止、进展重置、外部输入重置，以及完整 agent 循环中的 `StopReason=loop` 和 `agent_settled.stopReason`。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「运行守卫（[agent/guard.go](../agent/guard.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 运行守卫（[agent/guard.go](../agent/guard.go)）

守卫回答的是成本问题：这次运行是在推进任务，还是在原地打转？没有它，模型反复读同一份
文件、反复拿到同一个错误时，只能等到 `max_turns` 或 token 预算耗尽。

运行时默认开启，两套检测共用一次运行的状态：

- **重复调用**：对「工具名 + 规范化参数 + 是否报错 + 结果内容」算签名，放进 8 次调用
  的滑动窗口。同一签名出现 3 次 → 注入一条 `<guard_reminder>` 用户消息；模型看到提醒
  后再次重复 → 以 `StopReason=loop` 终止。
- **无进展**：一个回合既没有成功的修改型工具，也没有出现新内容，记为无进展。连续 4 轮
  → 提醒一次；下一轮仍然无进展 → 以 `StopReason=stalled` 终止。用户新消息、验证闭环的
  失败反馈会重置停滞计数。

提醒在工具结果之后、下一次模型请求之前进入历史，不会破坏 `tool_call` / `tool_result`
的顺序。守卫终止返回 `Result` 而不是 error：这是主动止损，不是崩溃。每次运行都有确定的
`Result.StopReason`（`completed` / `max_turns` / `budget` / `loop` / `stalled` /
`aborted` / `error`），`agent_settled` 也携带 `stopReason`；触发时发出
`guard_triggered` 事件，JSON/RPC 都转发 `guard` 对象。

阈值可在 `config.json` 或 profile 里覆盖，`"enabled": false` 关闭；直接嵌入 `agent`
包时守卫默认关闭，由调用方显式传入 `Guard`。评测报表记录 `stop_reason`、
`guard_reminders`、`guard_stops` 和 `stopped_runs`。完整语义、事件字段和已知边界见
[docs/guard.md](guard.md)。
