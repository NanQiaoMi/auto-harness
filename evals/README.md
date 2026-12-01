# Eval suites

这是 harness 的评测任务集。每个目录一个 `task.json`，fixture 放在 `workspace/`。当前共 22 个任务，覆盖编码、研究、运维、数据和文档五类场景。

```text
evals/
├── coding-core/       10 个：缺陷修复、功能实现、并发、HTTP、CSV
├── research-local/     5 个：本地文档综合、审计、迁移、比较、发布说明
├── ops-core/           3 个：Shell、Makefile、日志排障
├── data-core/          2 个：CSV 聚合、JSONL 去重
└── docs-core/          2 个：PDF 提取、DOCX 提取
```

所有任务都是自包含 fixture，检查全部程序化（`go test`、命令退出码/输出、文件内容），不依赖网络，也不用 `judge`。`docs-core` 的 PDF 任务需要本机有 `pdftotext` 或 `mutool`，缺失时 setup 会直接失败并说明安装方式；DOCX 任务纯 Go 解析，不需要外部工具。每个任务默认重复 3 次；基线生成方法和结果表见 [docs/eval-baseline.md](../docs/eval-baseline.md)。

运行：

```bash
go build -o bin/harness ./cmd/harness
HARNESS_MODEL=claude-sonnet-5-5 ./bin/harness -eval ./evals -eval-parallel 2 -eval-repeats 3
```

只跑某类任务：

```bash
./bin/harness -eval ./evals -eval-filter coding-core
./bin/harness -eval ./evals -eval-filter research
```

任务格式、检查类型、隔离策略、录制回放和报表说明见 [docs/eval.md](../docs/eval.md)。
