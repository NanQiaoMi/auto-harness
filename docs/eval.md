# 评测（Eval）

评测是 harness 的度量层：没有可复现的任务集，就无法回答「这次改动让成功率变高还是变低」。`-eval` 用真实 `harness` 二进制的 JSON 模式跑任务，在工作区上执行程序化检查，产出 JSON/Markdown 报表。

## 快速开始

```bash
# 构建
go build -o bin/harness ./cmd/harness

# 跑编码基线套件（每个任务重复 3 次）
HARNESS_MODEL=claude-sonnet-5-5 ./bin/harness -eval ./evals -eval-parallel 2

# 只跑一个任务
./bin/harness -eval ./evals -eval-filter off-by-one

# 同时生成 Markdown 报表
./bin/harness -eval ./evals -eval-report eval-report.json -eval-markdown eval-report.md

# 开启验证闭环：每个子运行按项目类型自动探测检查命令
./bin/harness -eval ./evals -eval-verify
```

出口码：全部通过为 0，有失败为 1，套件本身出错为 1（stderr 说明原因）。进度写在 stderr，报表写文件，stdout 不承载协议。

当前 20 个任务的清单、真实模型基线状态和复现命令见 [eval-baseline.md](eval-baseline.md)。

## 任务格式

一个套件是若干目录，每个目录一个 `task.json` 和一个 fixture 工作区：

```text
evals/
├── coding-core/       10 个编码任务
├── research-local/     5 个本地文档综合任务
├── ops-core/           3 个运维任务
└── data-core/          2 个数据任务

evals/coding-core/fix-off-by-one/
├── task.json
└── workspace/
    ├── go.mod
    ├── pagination.go
    └── pagination_test.go
```

`task.json`：

```json
{
  "schema_version": 1,
  "id": "fix-off-by-one",
  "name": "Fix the pagination off-by-one",
  "suite": "coding-core",
  "domain": "coding",
  "prompt": "The Go tests in this repository fail. Find the root cause and fix it.",
  "workspace": "workspace",
  "setup": ["git init -q", "git add -A", "git commit -qm base"],
  "profile": "coding",
  "model": "claude-sonnet-5-5",
  "provider": "anthropic",
  "base_url": "",
  "limits": {
    "max_turns": 30,
    "timeout_seconds": 600,
    "max_usd": 1.0
  },
  "checks": [
    {"type": "command", "command": "go test ./...", "expect_exit": 0}
  ],
  "repeats": 3,
  "tags": ["bugfix", "go"]
}
```

字段说明：

| 字段 | 必填 | 说明 |
|------|------|------|
| `id` | 是 | 套件内唯一；报表按它聚合 |
| `prompt` | 是 | 发给 agent 的任务描述 |
| `workspace` | 否 | 相对任务文件的 fixture 目录，默认 `workspace`；不存在则用空目录 |
| `setup` | 否 | 在 fixture 复制之后、agent 运行之前执行的 shell 命令 |
| `profile` | 否 | 传给子进程的 `-profile` |
| `model` / `provider` / `base_url` | 否 | 覆盖子进程的模型与端点；省略则用 harness 默认值或 `HARNESS_MODEL` |
| `limits.max_turns` | 否 | 传给子进程的 `-max-turns` |
| `limits.timeout_seconds` | 否 | 单次运行上限，默认 600 |
| `limits.max_usd` | 否 | 超过后只标记 `over_budget`，不推翻检查结果 |
| `checks` | 是 | 至少一个检查 |
| `repeats` | 否 | 默认 1；`-eval-repeats` 可整体覆盖 |

未知字段会被拒绝：任务文件是数据，拼写错误不应该静默变成「没有检查」。

`model_allowlist` 非空时，子进程的隔离配置会继承白名单：任务不写 `model`、也没设 `HARNESS_MODEL`，子进程会在启动前
报错，而不是去调默认模型；judge 检查的 `check.model` / `task.model` 同样受白名单约束（越界直接判失败，不发请求）。

## 检查类型

| 类型 | 字段 | 说明 |
|------|------|------|
| `command` | `command`、`expect_exit`、`pattern`、`timeout_seconds` | 在工作区跑命令；退出码必须匹配，`pattern` 是输出上的正则 |
| `file_exists` | `path` | 文件必须存在 |
| `file_contains` | `path`、`pattern` | 文件内容必须匹配正则 |
| `file_not_contains` | `path`、`pattern` | 文件内容必须不匹配正则 |
| `judge` | `rubric`、`model` | 用模型按 rubric 打分，返回 JSON `{pass, reason}` |

路径必须是工作区内的相对路径；符号链接逃逸会被拒绝。

`judge` 适合开放式答案（研究、文档），成本更高，建议只在没有程序化检查可用时使用。
judge 的模型优先级是 `check.model` > `task.model` > 当前 harness 配置的
`routing.utility_model`；三者都没有时检查失败而不是偷偷用默认模型。详见
[routing.md](routing.md)。

judge 使用结构化输出：provider 原生 JSON schema（Anthropic 为强制工具调用），
解析或校验失败自动修复一次，两次都失败才判为检查失败；网关不支持原生字段时退回
提示词约束。schema、降级与修复语义见 [structured-output.md](structured-output.md)。

## 隔离与权限

每次运行：

- 在临时目录复制 fixture，任务之间互不影响；
- 设置独立的 `HARNESS_SESSION_DIR`，会话和 artifact 不污染用户目录；
- 默认写入一份临时 `HARNESS_CONFIG`：默认动作 `allow`，并显式放行 `bash`、`write`、`edit`、`git`、`checkpoint`。只写默认 `allow` 是不够的——内置规则会对这些工具先返回 `ask`，而一次性子进程没有人能确认；显式放行规则排在它们前面。内置 deny 底线（`rm -rf`、`sudo`、凭据目录等）仍然优先判定，不会被放行规则覆盖；
- 父进程的 API key / base URL 通过环境变量传给子进程（`providerEnv`），不写进任务文件；
- 运行守卫在子运行里默认开启；临时配置可写 `{"guard":{"enabled":false}}` 做对照实验，任务文件本身不能改守卫配置；
- `-eval-verify` 会在临时配置里加 `{"verification":{"auto_detect":true}}`，子运行按项目类型自动探测检查命令。命令来自评测环境配置，不来自模型；反馈格式和触发条件见 [verification.md](verification.md)。

想复用用户的完整配置（插件、MCP、模型目录等），加 `-eval-user-config`。代价是评测结果会受用户环境影响，可复现性下降。

## 录制与回放

录制一次真实运行，之后离线回放：

```bash
# 录制（文件包含 prompt 和 completion，权限 0600，不要提交）
./bin/harness -record run.jsonl -print "fix the tests"

# 回放：请求必须与录制时一致
./bin/harness -replay run.jsonl -print "fix the tests"
```

录制包装了 registry 构建的每一个 provider，所以摘要器、子代理的请求也会被记录。回放的键是 `model + system + messages + tools` 的 SHA-256；同一个请求重复出现时按录制顺序依次返回。

限制：回放要求请求完全一致，因此它最适合固定 prompt、固定 fixture 的回归场景；会话压缩、动态时间等会让请求变化。录制文件含敏感内容，默认权限 0600，按会话文件同等级别管理。

## 报表与成本

报表字段：

- 每次运行：任务、重复序号、成功与否、退出码、是否 settle、`stop_reason`、轮数、工具调用/错误、清单更新数（`todo_updates`）、守卫提醒数（`guard_reminders`）、守卫终止数（`guard_stops`）、重试（`retries`）、模型降级次数与目标（`fallbacks` / `fallback_models`）、压缩次数、token 用量（含缓存读/写）、缓存命中率（`cache_hit_rate`）、缓存估算节省（`cache_savings_usd` / `cache_savings_known`）、估算费用、耗时、失败检查详情、子进程 stderr 摘要；
- 每次运行（`-eval-verify` 时）：验证轮数（`verification_runs`）、失败轮数（`verification_failures`）、结束时是否处于验证通过状态（`verified`）；
- 每个任务：运行数、通过数、通过率、平均轮数/耗时/费用、输入/输出与缓存读/写 token、缓存命中率/节省、使用过清单的运行数（`planned_runs`）、守卫提醒/终止数与 `stopped_runs`、验证轮数/失败数与结束已验证的运行数（`verified_runs`）；
- 可追溯（R6-3 起）：每次重复的行带 `run_id`（形如 `eval-<task>-<n>`，工作流任务直接把它传给 `harness workflow run -run-id`），每个任务把失败那几次的 id 收进 `failed_run_ids`。这两个字段可选：旧报告没有，读的一方必须按「缺字段」处理。两份报告的逐任务回归对比见 [eval-matrix.md](eval-matrix.md#eval-compare逐任务翻转表) 的 `harness eval compare`；
- 失败现场（R6-9 起）：有 `-eval-report` 时，失败那几次运行的事件流（子进程 `--mode json` 的输出）写到 `<报告目录>/traces/<run_id>.jsonl`（文件 0600，目录 0700），路径记在该次运行的 `trace_path` 和任务的 `failed_traces`（`run_id → 路径`）里，**相对报告目录**，所以报告和 `traces/` 一起挪不会断。写盘前过 `skilldraft` 的 redactor（按 JSON 字符串逐个脱敏，行仍是合法 JSON）；`-eval-traces all` 连通过的也存，`none` 一个都不存。工作流任务暂不保存（它的事件在工作流状态目录里）。两个字段同样可选；`harness skill draft --from-report` 会优先读记录的路径；
- 总结：总通过率、总估算费用、输入/输出与缓存读/写 token、缓存命中率/节省（`cache_savings_known_runs` 标记有价格可算的运行数）、超时数、未知价格运行数、清单使用情况、守卫统计、验证闭环统计。

`stop_reason` 是 `completed` / `max_turns` / `budget` / `loop` / `stalled` / `aborted` / `error` 之一。守卫默认开启（可用临时配置或 profile 的 `"guard":{"enabled":false}` 关闭），它的提醒和终止会计入 `guard_reminders` / `guard_stops`，`loop` 与 `stalled` 计入 `stopped_runs`；`loop` 也可能来自 settle 续跑达到上限，需结合 `guard_stops` 判断是不是守卫终止。守卫终止不直接判任务失败：任务是否成功仍由检查决定，这样可以区分「检查通过但过程失控」和「检查失败」。要衡量守卫节省了多少浪费，用同一模型和任务集分别跑默认配置与关闭守卫的配置，比较轮数、token 与费用。行为细节见 [guard.md](guard.md)。

`verified` 只表示最后一次验证命令通过。它可能为 true 而任务检查仍失败（检查覆盖不到问题），也可能为 false 而任务检查通过（项目没有可探测的测试，或验证被配置关闭）。这两个维度要分开看。

费用是**估算**：`llm/pricing.go` 内置一份价格表，`config.json` 的 `model_prices` 可以覆盖：

```json
{
  "model_prices": {
    "my-gateway-model": {"input_per_mtok": 0.5, "output_per_mtok": 1.5}
  }
}
```

没有价格的模型不会伪造 0 成本，报表记 `cost_known: false`。缓存节省同样只在该模型
配置了 `cache_read_per_mtok` 时给出；公式会减去缓存写入溢价，所以只有写入、还没
有读取的运行可能显示负数。命中率的分母是输入侧 token（普通输入 + 缓存读 + 缓存
写），不包含输出。要验证缓存收益，用同一模型和任务集分别跑默认配置与
`"prompt_cache":{"enabled":false}`，比较命中率、节省和通过率。

费用按任务配置的模型价格估算。发生模型降级时实际服务模型可能不同，这个估算会偏离；
`fallbacks` 与 `fallback_models` 至少让偏离可见，精确成本以 provider 账单为准。

## 写任务的建议

1. **一个任务只考一件事**：修一个 bug、加一个参数、写一个测试。
2. **检查程序化**：能用 `go test`、退出码、文件断言的，不用 judge。
3. **fixture 自包含**：不依赖网络、不依赖机器上的缓存；`setup` 里初始化 git 等状态。
4. **留 held-out 集**：调提示词用一套，验收用另一套，避免过拟合。
5. **重复 3 次**：单次通过可能是运气，pass@3 更能反映稳定性。
6. **记录失败现场**：失败运行的事件流默认存在报告旁边的 `traces/`（见上文「失败现场」）；`-eval-keep` 再保留临时工作区，报表里有子进程 stderr。

## 已知边界

- 子进程模式，单任务有进程与超时开销；`runtime/` 已经抽出，下一步可以加进程内模式。
- 默认不启用 OS 沙箱（Go 构建缓存会写工作区之外）；需要强隔离时用容器执行器（阶段 2）。
- `judge` 需要可用的模型和 key；没有时检查失败而不是跳过。
- 录制回放对请求变化敏感；它不是「任意轨迹重放」，是「同请求确定性重放」。
- 守卫的「浪费下降」是相对量：默认值可能与某些任务的合理重复检查冲突，调阈值时要同时看通过率和 token，不能只看 `guard_stops`。
