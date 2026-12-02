# 评测基线

## 已提交的基线：`docs/eval-baseline.json`

**范围**：`evals/workflow-core`（1 个任务，纯命令工作流，不需要模型）。

| 套件 | 任务 | 通过 | 通过率 | 成本 |
|---|---:|---:|---:|---:|
| workflow-core | 1 | 1 | 100% | $0 |

它存在的理由不是这个数字有多重要，而是让 CI 的 `eval-gate` 有东西可比：

```bash
harness eval matrix -suite evals/workflow-core -baseline docs/eval-baseline.json -gate
# → gate: passed
```

文件里的 `note` 与 `scope` 字段写明了它**只覆盖离线可跑的部分**：
`coding-core`、`research-local`、`ops-core`、`data-core`、`docs-core`、`evals/safety`、
以及五个 pack 套件都需要 provider key，**没有提交数字**。

## 为什么没有别的数字

本仓库的验证环境没有模型 key。评测器在无 key 时会让子进程失败、任务记为 FAIL——这是
正确的信号，但如果把它当成基线提交，就会把「没有模型」写成「成功率 0%」，进而让门永远
不可能通过。所以这里只提交能诚实测出来的部分。

## 怎么产出完整基线（有 key 的机器）

```bash
export ANTHROPIC_API_KEY=…            # 或 OPENAI_API_KEY
go build -o bin/harness ./cmd/harness

# 1) 第一次：出基线
./bin/harness eval matrix -root evals -root packs \
  -report /tmp/baseline.json -markdown /tmp/baseline.md

# 2) 评审这份数字，然后提交
cp /tmp/baseline.json docs/eval-baseline.json

# 3) 之后的每次改动
./bin/harness eval matrix -root evals -root packs \
  -baseline docs/eval-baseline.json -gate \
  -report /tmp/current.json -markdown /tmp/current.md
```

门默认允许成功率掉 5 个百分点、成本涨 25%（`eval.DefaultTolerance`）。held-out 任务只报数、
不参与门的比较——理由见 [eval-matrix.md](eval-matrix.md)。

## 已知限制

- 基线只代表产出它的机器与模型；换模型或换机器必须重测。
- `eval-baseline.json` 里的 `dir` 字段已改成相对路径，但 `generated_at` 是提交时的真实时间。
- live 评测需要网络与配额。CI 的 `eval-gate` job **现在无条件运行**：它跑的是离线基线
  （workflow-core），不需要 key；模型套件在同 job 里 `continue-on-error` 跑，只产报告不判。
- `.github/workflows/ci.yml` 未在本机执行过（没有 GitHub runner 环境），YAML 结构靠人工核对。

## 真实模型基线（本机，2026-12-02，需要 key，**不进 CI 门**）

第一次在有 provider key 的机器上跑出来的数字。它回答的是「这套评测在真实模型上到底测出了什么」，
而不是「CI 该比什么」——CI 上没有 key，把模型数字写进门只会让门永远失败。

**环境**：`provider=openai`、`base_url=https://opencode.ai/inference/go/openai/v1`、
`model=deepseek-v4.1-flash`，`-eval-parallel 3 -eval-repeats 3`（10 个任务 × 3 次 = 30 次运行）。

```bash
export OPENCODE_API_KEY=…                     # 只走环境变量，写进文件的是 secret://env/OPENCODE_API_KEY
harness -eval evals/coding-core -eval-user-config -eval-parallel 3 -eval-repeats 3 \
  -eval-report /tmp/r12-coding-3x.json
```

| 任务 | 通过 / 次数 | 平均轮次 | 平均耗时 |
|---|---:|---:|---:|
| add-csv-totals | 3/3 | 14.3 | 124s |
| add-name-flag | 2/3 | 5.7 | 37s |
| add-tag-normalizer | 2/3 | 7.3 | 60s |
| fix-context-cancel | **1/3** | 4.3 | 38s |
| fix-http-timeout | 3/3 | 9.0 | 57s |
| fix-json-tag | 2/3 | 3.7 | 25s |
| fix-nil-map-panic | 3/3 | 12.3 | 77s |
| fix-off-by-one | 3/3 | 9.3 | 58s |
| fix-race-counter | 3/3 | 12.0 | 112s |
| implement-lru-cache | 2/3 | 8.7 | 49s |
| **合计** | **24/30（80%）** | — | 平均 64s |

tokens：输入 293,920 / 输出 79,376（3 次重复合计），prompt cache 命中率 85.3%。

**读法**：这不是「模型行不行」的结论，是一次可复现的观测。`fix-context-cancel` 1/3 是最弱的一条，
值得单独看它的失败轨迹；其余任务都在 2/3 以上。要变成门，需要固定模型 + 固定 key + 稳定预算，
那属于 R1-2 的后续决定，不在这份文档里替所有者做。

> 干扰项：并行跑评测会同时打开多个 `~/.harness/audit/audit.jsonl`，此前会让审计链出现重复
> `seq`（见 [observability.md](observability.md)），修复前请把旧日志挪开再跑。
