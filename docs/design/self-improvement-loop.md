# 设计文档：自我改进闭环（评测失败 → skill 草案 → 人工审 → 回归对比）

> 状态：**已实施（R6-3 ~ R6-5、R6-9）**：方案 C 于 2026-12-03 拍板，§8 四个问题均按建议定；`eval compare`（R6-3）、`skill draft --from-report`（R6-4）、评测保存失败轨迹（R6-9）、目录约定与文档（R6-5）都已落地，见 §6。**需要真实 key 的闭环实验尚未跑**（依赖 R1-2）
> 日期：2026-12-02　作者：lead
> 前置：[eval-matrix.md](../eval-matrix.md)、[self-authoring.md](../self-authoring.md)、[eval-baseline.md](../eval-baseline.md)

---

## 1. 问题

现在的度量是**单向**的：跑评测 → 拿到分数 → 人看图改代码。中间那一跳（"这条轨迹说明 agent 缺了什么"）完全靠人读 trace。于是：

- 每次评测失败都要重新读几十条轨迹，读完的结论没有沉淀；
- `harness skill draft` 已经能从一条运行轨迹生成 SKILL.md 草案，但它和评测系统是断开的——要人手工把轨迹喂进去；
- 改完 prompt / skill 之后，**没有任何机制回答"这次改动到底让哪个任务变好、哪个变差"**，只能整体重跑看总分。

一句话：度量闭环缺了"从失败到可执行的改进单元"这一段。

## 2. 现状积木（已合入 / 待合入）

| 积木 | 位置 | 能力 | 缺什么 |
|---|---|---|---|
| 评测套件 | `eval/run.go`、`evals/`、`packs/*/evals/` | 单任务 JSON 报告，含轨迹 | — |
| 评测矩阵 | `eval/matrix.go` | task × profile × repeat，聚合报告 + 基线对比 + `-gate` | 逐任务明细与 `run_id`：R6-3 已补（可选字段），`eval compare` 可用 |
| 榜单 | `eval/board.go` | 多份报告横向排名 | 只排总分 |
| skill 草案 | `skilldraft/` | 从一条轨迹生成保守的 SKILL.md 草案，**不自动安装** | 输入要手工给，输出没有回评测 |
| 打包 | `pack/index.go` | pack 索引 | — |

## 3. 方案对比

### 方案 A：自动生成并自动安装 skill（不推荐）

评测失败 → 生成 skill → 直接写进 `~/.harness/skills` → 重跑。

- 优点：全自动。
- 缺点：**不可接受**。skill 是给模型的指令，未审的生成指令等于让模型自学一段没人读过的话；一次坏草案会污染后续所有运行，且难以归因。安全性上直接违反仓库既有的 "draft 永不自动安装" 原则（`skilldraft` 包的注释已经把这条写死了）。

### 方案 B：人读 trace 手写 skill（现状的加强版，不推荐作为闭环）

- 优点：零新代码。
- 缺点：没有沉淀、没有对比、没有度量；正是当前痛点。

### 方案 C：**半自动闭环**（推荐）

三件事，每件都可独立验收：

1. **失败 → 草案，批量且可追溯**：`harness eval matrix` 的报告里，每个失败任务带 `run_id` / 轨迹文件路径 / 失败原因分类；`harness skill draft --from-report <report.json> --failed` 一次性为每个失败任务生成草案，草案 frontmatter 带来源三元组 `(pack, task, run_id)` 与 `generated_at`。
   已落地（R6-3）：`run_id` 与 `failed_run_ids`；仍未落地（PR2）：轨迹文件路径、失败原因分类。
2. **草案必须人工审**：草案写到 `docs/skill-drafts/<slug>/SKILL.md`（仓库内、可 diff 的位置），**不写** skill 安装目录。review 通过后由人手工移到 pack 的 `skills/` 或 `~/.harness/skills`。
3. **回归对比**：`harness eval compare <before.json> <after.json> --per-task`，输出**逐任务**的通过/失败翻转表（新增通过 / 新增失败 / 仍失败 / 仍通过），并把这些 skill 变更关联到它应该改善的任务集合上（草案 frontmatter 里记录了 `target_tasks`）。

关键取舍：**人永远是闭环里的执行器**。系统负责"把证据整理成可决策的形状"，不负责决策。

## 4. 数据契约

### 4.1 草案 frontmatter（新增字段，向后兼容）

```yaml
---
name: fix-json-parse-error
description: 当 JSON 解析失败且错误指向列号时，先打印上下文再改
# 新增：来源与目标，供回归对比使用
generated_from:
  pack: coding
  task: fix-parse
  run_id: run-20261202-183012-ab12
  report: eval-matrix.json
  generated_at: "2026-12-02T18:30:12Z"
target_tasks:
  - coding/fix-parse
  - coding/fix-count
---
```

`target_tasks` 允许为空（人补）。空表示"不知道该改善哪个任务"，此时 `compare` 仍能给出全局差异，但不做归因。

### 4.2 `eval compare` 输出

```json
{
  "before": "...", "after": "...",
  "per_task": [
    {"task":"coding/fix-parse","before":"fail","after":"pass","flip":"fixed"},
    {"task":"coding/fix-count","before":"pass","after":"fail","flip":"regressed"}
  ],
  "summary": {"fixed":3,"regressed":1,"still_failing":2,"still_passing":40}
}
```

退出码：`--gate` 时 `regressed > 0` 返回 1，`fixed > 0 && regressed == 0` 返回 0；旧报告缺逐任务明细时 `per_task` 为 `null` 并给 `notice`，此时 `--gate` 也返回 1（fail-closed，不拿没有的证据放行）。

实现与上文契约的对照（R6-3）：每行另带 `suite` / `held_out` / `before_runs` / `after_runs` / `before_pass_rate` / `after_pass_rate` / `before_failed_run_ids` / `after_failed_run_ids`；文档级另有 `before_totals` / `after_totals`、`per_task_available`、`summary.tasks`、`summary.added` / `removed` / `not_comparable` / `repeat_mismatch`，全部为附加字段，契约示例里的字段名与含义未改。

## 5. 对既有约束的影响

| 约束 | 影响 |
|---|---|
| 零外部依赖 | 无新增依赖：报告是 JSON，草案是文本，对比是纯计算 |
| 安全默认值 | 草案只写到仓库内的 `docs/skill-drafts/`，不触碰安装目录；CLI 不提供"直接安装"开关（要装就人手 copy）。生成内容进 redactor（草案正文来自轨迹，轨迹可能含密钥） |
| fail-closed | 报告缺 `run_id` 时不生成草案，报错并说明缺什么，而不是生成一份来源不明的草案 |
| 数据格式兼容 | 报告新增字段为可选；旧报告 `compare` 仍可用（缺 per-task 明细时退化为只比总分并明确提示）。R6-3 已实现：`per_task` 为 `null` + `notice`，不打印空表 |
| 可复现 | 草案 frontmatter 记录 report 路径与 run_id，任何人可回到原始轨迹 |

## 6. 分步实施（三个 PR，各自可验收）

| PR | 内容 | 验收 |
|---|---|---|
| 1 ✅ 已实施（R6-3，2026-12-03） | `eval compare --per-task`（纯计算 + 退出码）；报告补可选 `run_id` / `failed_run_ids` / 矩阵 `tasks` 明细 | 两份夹具报告的翻转表正确；`regressed>0` 时退出码 1 |
| 2 ✅ 已实施（R6-4，#57） | `skill draft --from-report --failed`（批量、带 provenance） | 3 个失败任务生成 3 份草案；缺 run_id 时拒绝生成；草案不落安装目录（测试断言） |
| 2b ✅ 已实施（R6-9） | `eval` 把失败运行的事件流脱敏后存到报告旁 `traces/`，路径记进报告（`trace_path` / `failed_traces`，可选字段） | 一过一挂只存 1 份；`skill draft --from-report` 不加参数端到端可用；假密钥被替换；矩阵同 id 任务不互相覆盖；`-traces none` 不写 |
| 3 ✅ 已实施（R6-5） | 文档 + `docs/skill-drafts/` 目录约定 + README/roadmap 勾选 | `docs/` 链接可达；`docs/verification-status.md` 记录"需要真实 key 的对比尚未跑" |

PR1 的落地细节（证据见 `eval/compare_test.go`、`cmd/harness/eval_compare_test.go`、
`docs/eval-matrix.md` 的 `eval compare` 一节）：

- 报告里原本**只有逐任务通过率**，没有任何运行级 id。补的是三个**可选**字段（全部
  `omitempty`，旧报告照旧能读）：`runs[].run_id`（形如 `eval-<task>-<n>`，工作流任务
  直接把它传给 `workflow run -run-id`）、`tasks[].failed_run_ids`（失败那几次的 id）、
  矩阵报告的 `tasks`（逐任务明细，`suite` 是 pack 名）。
- `harness eval compare` 读单套件报告或矩阵报告；判定用二元口径（**所有重复都通过**才算
  `pass`），所以 repeat 数不同的任务不需要特殊处理，`summary.repeat_mismatch` 只作提示。
- 旧报告没有逐任务明细时：`per_task` 为 `null` + `notice` 明说「缺逐任务数据」，只比总分；
  `--gate` 在该情形下 fail-closed（退出码 1），不给「没数据就算通过」的口子。
- **未验证**：一次真实「基线 → 改 → 复测」的对比仍需要 provider key（R1-2），本 PR 只证明
  离线可验的部分。

PR2 落地后发现缺一环：评测会删掉每次运行的临时工作区，报告里只有 `run_id`，草案找不到
轨迹。R6-9 补上：子进程的事件流本来就在内存里（用来算统计），失败的那几次脱敏后写到报告旁，
默认只存失败的，不加报告就不存。§2 表里「单任务 JSON 报告，含轨迹」在此之前并不成立。

第 2、3 步之后才能做真正的闭环实验：跑一次基线 → 按草案人工改 → 再跑 → `compare`。这一步需要 provider key（R1-2），**未就绪前保持"未验证"**。

## 7. 验收（整体）

- 离线可验：翻转表、草案生成、拒绝路径、目录约定、退出码；
- 需要 key：一次真实"基线 → 改 → 复测"的对比，结果写进 `docs/eval-baseline.json` 与 `verification-status.md`；
- 人工环节不可省：任何路径都不得让草案自动进入 skill 安装目录（用测试锁死）。

## 8. 需要所有者拍板的点（2026-12-03 已决定：四项均按建议）

1. 是否采用方案 C（半自动闭环）？
2. 草案落地位置：`docs/skill-drafts/`（仓库内）还是 `~/.harness/skill-drafts/`（用户目录）？建议前者，可 diff 可审。
3. `target_tasks` 由谁填：生成时从报告推断（同 pack 内失败任务）还是留空交给人？建议生成时推断 + 人可改。
4. 是否需要 `harness eval compare` 也支持跨 profile 对比（同一任务在不同 agent profile 下的翻转）？建议先不做，等有真实基线后再看。
