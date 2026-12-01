# 工作流：把「计划」变成引擎拥有的东西

一句话提示是**请求**，工作流是**计划**。差别在门（gate）：跑测试、失败就停、上线前问
一句、然后再评审。模型可以用任务清单模仿这件事，但它也可能跳步、忘掉门、或者在崩溃
之后从头再来。

`workflow/` 是一个小引擎：一个有向无环图，每个节点是三种之一——**agent 提示**、
**命令**、**审批门**。每次状态迁移**先落盘再执行下一步**，所以死掉的运行从最后一个完成
的步骤继续，而不是从第一句提示重来。

```bash
harness workflow validate flow.json      # 结构 + 依赖 + 环
harness workflow run flow.json -dir /tmp/wf -run-id r1
harness workflow show -dir /tmp/wf r1    # 完整状态 JSON
harness workflow list -dir /tmp/wf
harness workflow resume r1 -dir /tmp/wf  # 只重跑没成功的步骤
harness workflow templates               # 三个内置模板
```

## 定义

```json
{
  "schema_version": 1,
  "name": "fix-until-green",
  "description": "诊断 → 修 → 证明",
  "steps": [
    {"id": "diagnose", "kind": "command", "command": "go test ./...",
     "continue_on_error": true, "timeout_seconds": 600},
    {"id": "fix", "kind": "agent", "prompt": "读上一步的失败输出，找根因并修复，不许削弱测试。",
     "depends_on": ["diagnose"], "timeout_seconds": 1800, "retries": 1},
    {"id": "prove", "kind": "command", "command": "go test ./...", "depends_on": ["fix"]}
  ],
  "limits": {"max_parallel": 1, "timeout_seconds": 3600}
}
```

| 字段 | 含义 |
|---|---|
| `id` | `^[a-z][a-z0-9_-]{0,47}$`，事件与状态里用它引用 |
| `kind` | `agent`（提示）/ `command`（命令）/ `approval`（审批门） |
| `depends_on` | 依赖；全部成功才开始 |
| `timeout_seconds` | 单步预算，超时算失败 |
| `retries` | 额外尝试次数（0–10） |
| `continue_on_error` | 这一步失败不判整个运行失败；依赖它的步骤仍然跳过 |
| `profile` | 这一步用哪个 agent profile 跑（角色）。runner 不支持切换时报错，不降级 |
| `limits.max_parallel` | 并发步数，默认 **1**（agent 步共享工作区，两个同时改文件很少是作者本意） |
| `limits.timeout_seconds` | 整轮预算 |

未知字段、重复 id、未知依赖、环、自依赖、越界重试次数都在 `validate` 阶段拒绝。

## 调度语义

1. **就绪**：状态 `pending` 且所有依赖 `succeeded`。
2. **阻塞**：依赖里有 `failed` / `skipped` → 该步标 `skipped`，错误写「a dependency did not succeed」。
3. **重试**：`retries` 次额外尝试；**运行被取消时不再重试**（继续重试等于无视用户）。
4. **取消**：`Cancel` 取消运行上下文，运行中的步立刻收到 ctx 取消；终态 `cancelled` 并带原因。
5. **终态**：有失败步且未 `continue_on_error` → `failed`；否则 `succeeded`；被取消 → `cancelled`。
   结束时仍未跑的步统一标 `skipped` 并写明原因，不留下暧昧的 `pending`。

## 持久化与恢复

每次迁移写两个文件（目录 `0700`、文件 `0600`）：

```text
<dir>/<run-id>/state.json       运行与每一步状态、尝试次数、输出、错误、时间
<dir>/<run-id>/definition.json  定义副本：恢复不依赖当初那个文件
<dir>/<run-id>/events.jsonl     追加写的事件流
```

`state.json` 用「临时文件 + rename」原子写，进程在写一半时死掉不会留下半个状态。

**恢复规则**：`New` 载入已有状态后，把**所有非 `succeeded`** 的步骤重置为 `pending`——
崩溃时正在跑的步（结果未知）、失败的步（值得再试一次）、被跳过的步（依赖可能已经修好）。
`succeeded` 的步骤永不重跑：它们就是检查点。这一条有专门的测试
（`TestResumeReRunsOnlyWhatFailed`）。

## 信任边界

- `command` 来自**定义文件**，是用户的输入，不是模型输出。它通过 bash 工具执行，因此
  走同一套执行器与 OS 沙箱；但**不经过权限守卫**（守卫挂在 agent 的 tool_call 钩子上，
  工作流是直接调用工具）。谁写的定义文件，就是谁同意跑这些命令。
- `prompt` 进入 agent，agent 的工具调用仍然受权限、守卫、验证闭环约束。
- 审批门没有审批人时**判否**，不是放行。

## 内置模板

| 模板 | 形状 |
|---|---|
| `plan-execute-verify` | 计划 → 实现 → `go test ./...` 当门 |
| `fix-until-green` | 诊断命令（`continue_on_error`）→ 修 → 同一个命令证明 |
| `review-and-ship` | `go vet` → 审批门 → 写变更记录 |

用 `harness workflow templates <name>` 打印完整 JSON 再改。

## 实测

```text
$ harness workflow validate flow.json
ok smoke-flow (3 steps)
  one              command
  two              command   after one
  gate             approval  after two

$ harness workflow run flow.json -dir /tmp/wf -run-id smoke1 -yes
[wf smoke1] run_finished succeeded
run smoke1 (smoke-flow): succeeded
  one              succeeded
  two              succeeded
  gate             succeeded

$ harness workflow list -dir /tmp/wf
smoke1   succeeded   smoke-flow   2026-11-30T20:24:36Z
```

## 已知边界

- **没有循环/迭代**：不能对文件列表 map-reduce，也不能「直到绿为止」地重复一组步骤。
  需要迭代就在 agent 步里做，或者把定义展开。
- **步骤之间没有输入映射**：后一步看不到前一步的输出变量（agent 步能看到对话历史）。
- **作为评测任务**：`task.json` 里写 `"workflow": "flow.json"` 即走工作流路径（评测器执行
  `workflow run … -yes -json`，用 `run_finished` 当 settled）。`evals/workflow-core/command-only`
  是一个**离线可跑**的例子，`TestWorkflowTaskRunsOffline` 会真的构建二进制并跑它。
- ~~HTTP 未接~~：`serve` 现在有 `POST /v1/workflows`、`GET /v1/workflows/{id}[/events]`、
  `POST /v1/workflows/{id}/abort`，定义内联、审批门走 `/v1/approvals`（见 [serve.md](serve.md)）。
  仍未做：工作流作为 `eval` 任务。
- **评测未接**：`eval` 还不能把工作流当任务跑。
- **真实模型未验证**：本机无 key，验证覆盖命令步、审批门、重试、超时、取消、恢复与持久化。

## 测试

```bash
go test ./workflow/...                      # 校验/拓扑/顺序/阻塞/重试/超时/审批/取消/并发/恢复/持久化
go test ./cmd/harness/ -run 'TestWorkflow|TestParseWorkflowFlags'
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「工作流：把计划交给引擎（[workflow/](../workflow/)、[docs/workflow.md](workflow.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 工作流：把计划交给引擎（[workflow/](../workflow/)、[docs/workflow.md](workflow.md)）

```bash
harness workflow run flow.json -dir /tmp/wf -run-id r1
harness workflow resume r1 -dir /tmp/wf     # 只重跑没成功的步骤
```

一个有向无环图：每步是 **agent 提示**、**命令**或**审批门**。每次状态迁移**先落盘再执行
下一步**（`state.json` 原子写 + `definition.json` 副本 + `events.jsonl`），所以死掉的运行
从最后一个完成的步骤继续。恢复规则只有一条：**非 `succeeded` 的步骤重置为 pending，
succeeded 永不重跑**——它们就是检查点。

依赖失败会级联跳过（并写明原因），`continue_on_error` 让单步失败不判整轮失败但依赖它的
步骤仍跳过；运行取消时不再重试（继续重试等于无视用户）；没有审批人时审批门**判否**。
命令步来自**定义文件**（用户输入，不是模型输出），通过 bash 工具走同一套执行器与沙箱，
但不经过权限守卫——这是文档写死的信任边界。细节见 [docs/workflow.md](workflow.md)。
