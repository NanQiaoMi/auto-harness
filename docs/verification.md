# 验证闭环（Verification）

验证闭环回答一个模型自己回答不了的问题：**这次运行结束时，项目真的还是好的吗？**

模型可以声称「已完成」，但声称不等于事实。验证闭环在 agent 准备结束运行（settle）之前，由 harness 自己运行项目检查；检查失败就把有界输出交回模型继续修，修不动则明确警告，而不是让运行安静地以成功收场。

这是运行时内核能力，不是扩展：模型无法通过调用工具关闭或绕过它，检查命令也永远不会来自模型生成的参数。

## 开启方式

默认关闭。在 `~/.harness/config.json` 或 agent profile 里加一段：

```json
{
  "verification": {
    "mode": "before_settle",
    "commands": [
      {"name": "test", "command": "go test ./...", "timeout_seconds": 300},
      {"name": "vet", "command": "go vet ./...", "timeout_seconds": 120}
    ],
    "max_attempts": 2,
    "on_failure": "continue"
  }
}
```

只想自动探测、不写命令时：

```json
{
  "verification": {
    "auto_detect": true
  }
}
```

字段说明：

| 字段 | 默认值 | 含义 |
| --- | --- | --- |
| `enabled` | 出现即 `true` | 显式 `false` 可关掉 profile 继承来的配置。 |
| `mode` | `before_settle` | `before_settle`：只在运行即将结束时检查；`each_turn`：每回合有修改时也检查。 |
| `commands` | 空 | 检查命令列表；为空时必须有 `auto_detect`。 |
| `auto_detect` | `false` | 没有显式命令时，按项目类型探测一条检查命令。 |
| `max_attempts` | `2` | 失败反馈预算（1–5）。用完后只给最终警告，不再继续。 |
| `on_failure` | `continue` | `continue`：失败后继续让模型修；`report`：只报告，不打断运行。 |

每条命令的 `timeout_seconds` 默认 300，范围 1–3600。命令名必须唯一且非空。

配置非法会在启动时直接报错，而不是悄悄降级：拼错字段、未知模式、空命令、重复名字都会让运行起不来。

## 自动探测

只探测一种生态，按以下优先级取第一条可用的：

| 项目标志 | 检查命令 |
| --- | --- |
| `go.mod` | `go test ./...` |
| `package.json` 且 `scripts.test` 非空 | `npm test` |
| `pyproject.toml` / `pytest.ini` / `tox.ini` / `setup.cfg` / `tests/` / 根目录 `test_*.py` | `python3 -m pytest -q` |
| `Makefile` 含 `test:` 目标 | `make test` |

探测不到时验证自动关闭，并在 stderr 打一行说明。多语言仓库请显式写 `commands`，探测不会猜测组合。

## 触发与状态机

验证只在**本次运行真的改过工作区**时运行。判断依据是工具执行结束事件：只读工具（`read`、`grep` 等注册为 `ReadOnly` 的工具）不计数；未知工具、委派出去的工具按保守方式计数。

一轮运行的生命周期：

1. `before_agent_start`：重置本轮状态（修改计数、尝试次数、最终警告标记）。
2. 模型工作。每次修改型工具结束，修改计数 +1。
3. `before_settle`（`before_settle` 模式）或 `turn_end`（`each_turn` 模式）：
   - 修改计数为 0：什么都不做，纯问答运行不会跑项目测试；
   - 修改计数和上次检查相同：不重复跑同一批命令；
   - 否则运行全部检查命令，顺序执行，单条失败不阻止后面的命令。
4. 检查结果：
   - 全部通过：运行正常结束；失败预算清零。
   - 有失败且 `on_failure=continue` 且预算未用完：把失败输出作为一条用户消息注入，设置 `Continue`，模型继续修；上限是 `max_attempts` 轮反馈。
   - 预算用完：再给一次最终警告（`Final: true`），然后放行，不再继续。
   - 同一批修改再次 settle 且上次失败：不再重复跑命令，只给一次最终警告，并发出 `phase: "final"` 的报告。这能避免「同一失败反复注入」的死循环，也让事件消费者能明确看到「这次运行带着失败结束」。
5. 最终警告会明确写「不要声称任务完成」，让模型在最后一轮忠实报告失败原因，而不是假装成功。

`on_failure=report` 时，失败只体现在事件和报表里，不注入消息、不继续运行。适合观察型评测或非阻塞检查。

## 反馈格式

失败反馈是一条 `user` 角色消息（不是 `tool` 消息：Anthropic / OpenAI 都要求 tool 消息对应一个真实的工具调用，单独注入会被协议拒绝），带固定标签：

````text
<verification_result>
Verification failed (attempt 1).
...
```
FAIL example.test ...
```
Do not claim the task is complete while verification fails. Fix the cause, or report the failure honestly.
</verification_result>
````

边界：

- 单条命令输出只保留末尾 3000 字节；
- 整条注入消息上限 7000 字节，失败命令多时均分预算；
- 截断按 UTF-8 字符边界安全处理，并且永远保留闭合标签；
- 命令超时输出 `[command timed out after ...]`，运行被取消输出 `[verification cancelled]`。

反馈消息进入对话历史，因此模型后续轮次能看到自己上次失败在哪里。

## 沙箱与权限边界

- 检查命令只来自可信配置：全局 `config.json` 或显式/受信项目加载的 agent profile。模型无法提供、修改或替换将要执行的命令。
- 项目 profile 和其他项目资源一样受项目信任决定约束；未受信项目不会加载它的 profile，也就不会注入检查命令。
- 验证命令不经过交互式权限确认——一次性运行没有人在旁边点确认。这是有意的设计取舍；安全边界是「命令来自用户配置」，不是「每次执行前再问一遍」。
- 启用 OS 沙箱时，验证命令与 `bash` 工具使用同一个 `SandboxRunner`；沙箱不可用时命令不受限执行，并在输出里明确标注 `[no sandbox available: the command ran unrestricted]`。
- 运行取消（`context` 取消）会终止当前命令并跳过反馈注入。
- 子代理的运行不单独验证；父运行在 settle 前统一检查工作区，因此子代理留下的修改仍会被覆盖。

## 事件与协议

验证开始和结束各发一个 `verification` 事件，`Data.verification` 是 `verify.Report`：

```json
{
  "phase": "end",
  "trigger": "settle",
  "attempt": 1,
  "passed": false,
  "final": false,
  "duration_ms": 4210,
  "commands": [
    {"name": "go test", "command": "go test ./...", "exit_code": 1, "duration_ms": 4180, "passed": false, "output": "..."}
  ]
}
```

- `phase`：`start` / `end` / `final`。`final` 不是又跑了一轮检查，而是「停止并保留上次失败结果」的终止报告；
- `trigger`：`settle` / `turn_end` / `no_progress`（`final` 报告专用）；
- `final`：失败且不再继续时为 `true`；
- JSON 输出模式：`{"type":"verification","verification":{...}}`；
- RPC 模式：事件名 `verification`；
- SDK schema：`jsonout.v1` / `rpc.v1` 的事件枚举都包含 `verification`。

评测（`-eval-verify`）会把自动探测的验证注入每个子运行，并在报表里统计 `verification_runs`、`verification_failures`、`verified_runs`。详细字段见 [eval.md](eval.md)。

## 已知边界

- 只判断「工作区改过」，不区分改了哪个文件；每次有效修改后都会跑全部命令。命令应尽量快，慢检查请单独用 `each_turn` 以外的模式或放在 CI。
- 没有增量/缓存：同一项目重复验证会重复付出测试时间。
- 自动探测只覆盖四种常见生态，且一次只选一条命令；复杂项目请显式配置。
- 反馈预算是每轮运行重置的；跨会话恢复不会继承上次的失败计数。
- 验证通过不等于任务做对了，它只证明检查命令通过。任务正确性仍要靠评测和检查设计。

## 验证方式

确定性回归（不依赖真实模型）：

```bash
go test ./verify ./agent ./runtime -run 'Verif' -count=1
```

`agent/verification_test.go` 用假 provider 完整走一遍：模型写入文件并声称完成 → 检查失败 → 注入 `<verification_result>` → 模型看到失败后写入修复 → 检查通过 → 运行结束；断言两条 end 报告（一失败一通过）和最终答案。

真实模型验收（需要 key，本地未执行）：故意留一个失败测试，确认 agent 在 settle 前发现并修复；修不动时确认最终输出报告真实失败原因。
