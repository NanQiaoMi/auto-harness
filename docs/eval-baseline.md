# 评测基线（阶段 0 / P0-7）

**状态：20 个任务已就绪，真实模型基线尚未运行。**

当前开发环境没有可用的模型凭据：`OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY`、`OPENCODE_API_KEY` 均未设置，也不存在 `~/.harness/config.json`。因此本文不写任何推测的成功率，只记录已经实际执行过的验证结果和复现方法。

## 1. 任务矩阵

任务按域分为四套，共 20 个；每个任务至少一个程序化检查，默认重复 3 次。

| 套件 | 任务 | 域 | 考察点 | 检查数 |
| --- | --- | --- | --- | --- |
| coding-core | fix-off-by-one | coding | 定位并修复分页边界错误 | 2 |
| coding-core | add-name-flag | coding | 给 CLI 增加参数并保持默认行为 | 3 |
| coding-core | fix-json-tag | coding | 修复序列化字段名 | 2 |
| coding-core | fix-nil-map-panic | coding | 定位 nil map panic 并修复初始化 | 1 |
| coding-core | fix-context-cancel | coding | 让阻塞函数响应 context 取消 | 1 |
| coding-core | add-tag-normalizer | coding | 实现清洗、去重、保持顺序 | 1 |
| coding-core | implement-lru-cache | coding | 实现固定容量 LRU 缓存 | 1 |
| coding-core | fix-race-counter | coding | 消除并发数据竞争 | 1 |
| coding-core | add-csv-totals | coding | CSV 解析、聚合与错误处理 | 1 |
| coding-core | fix-http-timeout | coding | 正确传递 context 与 client 超时 | 1 |
| research-local | rfc-notes | research | 多文档事实提取与引用 | 10 |
| research-local | dependency-audit | research | 版本范围比对与修复建议 | 8 |
| research-local | api-migration | research | API 映射、迁移清单与截止日期 | 12 |
| research-local | vendor-brief | research | 约束下的比较与推荐 | 13 |
| research-local | release-notes | research | 变更碎片整理为发布说明 | 11 |
| ops-core | fix-backup-script | ops | Shell 引号、参数校验与真实路径 | 3 |
| ops-core | fix-makefile | ops | Makefile recipe 与构建流程 | 3 |
| ops-core | log-triage | ops | 日志证据、根因与 runbook 动作 | 8 |
| data-core | csv-sales-report | data | CSV 聚合并输出稳定 JSON | 2 |
| data-core | jsonl-dedupe | data | JSONL 去重、排序与字段保留 | 2 |

研究任务全部是本地文档综合，不访问网络；运维任务在临时工作区内执行真实 shell/Make；数据任务使用 Python 标准库。`judge` 检查没有用于这套基线，因此离线也能完整复现。

## 2. 如何生成真实基线

```bash
go build -o bin/harness ./cmd/harness

# Anthropic 示例；OpenAI 兼容端点用 HARNESS_PROVIDER=openai + HARNESS_BASE_URL
export ANTHROPIC_API_KEY=...
HARNESS_MODEL=claude-sonnet-5-5 ./bin/harness \
  -eval ./evals \
  -eval-parallel 2 \
  -eval-repeats 3 \
  -eval-report eval-report.json \
  -eval-markdown eval-report.md
```

每个任务会在临时目录复制 fixture、使用独立会话目录和临时配置，任务之间互不影响。父进程的 key / base URL 通过环境变量传给子进程，不写进任务文件。报表字段和隔离细节见 [eval.md](eval.md)。

## 3. 结果

真实模型结果待填。运行后把 `eval-report.json` 的 summary 和 task 聚合值填到下表，不要用单次运行的个别任务代表整体。

| 套件 | 任务数 | 运行数 | 通过 | 通过率 | 3/3 稳定任务 | 平均轮数 | 估算费用 | 平均耗时 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| coding-core | 10 | 30 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 |
| research-local | 5 | 15 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 |
| ops-core | 3 | 9 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 |
| data-core | 2 | 6 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 |
| **合计** | **20** | **60** | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 | 待运行 |

建议同时记录模型 ID、provider、日期和 harness 版本；同一份任务集换模型后不能直接比较。

## 4. 已完成的验证

这些是本地真实执行过的结果，用来证明任务集和评测链路本身可用，不代表模型能力：

| 验证 | 结果 |
| --- | --- |
| 任务发现与 schema 校验（`go test ./eval -run TestRepositoryEvalSuites`） | 20/20 任务被发现，套件/域计数与矩阵一致 |
| 基线 fixture 至少有一个检查失败 | 20/20 任务符合预期，没有“未开始就已通过”的任务 |
| 参考解通过全部检查 | 20/20 任务通过；验证用的临时测试已移除，不进入仓库 |
| 全量任务跑到评测器（mock 模型，1 次重复，4 并发） | 20 次运行，0 个 runner error，0 个超时；mock 不解题，因此 0 通过，符合预期 |
| 离线回放、doctor、RPC SDK 契约 | 阶段 0 前序验证均通过，见对应提交记录 |

mock 模型只验证“子进程能启动、事件流能解析、检查能执行、报表能写出”，它的通过率没有参考价值，不能写进基线表。

## 5. 失败分类

报表按运行记录以下信息，基线复盘时先分类再调任务：

- 运行是否 settle、退出码、是否超时；
- `stop_reason`：`completed` / `max_turns` / `budget` / `loop` / `stalled` / `aborted` / `error`；守卫终止（`loop` / `stalled`）分别计入 `guard_stops` 和 `stopped_runs`，提醒计入 `guard_reminders`；
- 轮数、工具调用数、工具错误数、重试与压缩次数；
- 是否使用计划：`todo_updates`（清单更新次数）与 `planned_runs`（至少更新过一次清单的运行数）；多步骤任务应在这里留下痕迹；
- 验证闭环（`-eval-verify` 时）：`verification_runs` / `verification_failures` / `verified`。把「模型声称完成但检查失败」与「检查命令根本没跑起来」分开归类：前者看 `verified=false` 且 `verification_failures>0`，后者看 `verification_runs=0` 和子进程 stderr；
- token（含缓存读/写）与估算费用；未知价格记 `cost_known: false`，不伪造 0；
- 每个检查的通过状态和 detail；
- 子进程 stderr 摘要，用于区分“模型失败”和“评测环境错误”。

守卫统计不要单独解读：`guard_stops=0` 可能是模型没有陷入循环，也可能是任务在触发阈值之前就结束了；`guard_stops>0` 也不等于任务失败，检查结果仍然是成功与否的最终依据。做守卫对照实验时，用同一批任务分别跑默认配置和 `"guard":{"enabled":false}`，再比较轮数与 token；没有 key 时只能验证停止原因和计数链路，不能声称浪费下降。

## 6. 已知边界

- 20 个任务是一个可复现的冒烟基线，不是统计显著的能力结论；每个任务 3 次只能看稳定性，不能估计置信区间。
- 研究任务检查的是事实、数字、引用和结构，无法完全替代开放式质量评估；需要开放式判断时再加 `judge`，并接受它依赖模型与 key。
- 任务全部离线、自包含，不覆盖真实 Web 研究、真实云环境或需要人工审批的运维动作。
- 任务会随产品迭代调整；一旦改动 fixture 或 prompt，应重新跑基线并在报表里保留旧版本，避免拿不同版本的分数直接比较。
