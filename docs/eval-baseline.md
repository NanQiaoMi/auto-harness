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
