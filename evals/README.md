# Eval suites

这是 harness 的评测任务集。每个目录一个 `task.json`，fixture 放在 `workspace/`。

```text
evals/
└── coding-core/
    ├── fix-off-by-one/   修一个分页 off-by-one
    ├── add-name-flag/    给 CLI 加一个 -name 参数
    └── fix-json-tag/     修正错误的 JSON tag
```

运行：

```bash
go build -o bin/harness ./cmd/harness
HARNESS_MODEL=claude-sonnet-5-5 ./bin/harness -eval ./evals
```

任务格式、检查类型、隔离策略、录制回放和报表说明见 [docs/eval.md](../docs/eval.md)。

当前三个任务都是自包含的 Go fixture，检查全部程序化（`go test`、命令输出、文件内容），不依赖网络。
