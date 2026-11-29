# AGENTS.md — auto-harness

## 项目定位

`auto-harness` 是一个基于 Go 构建的通用 AI Agent 运行时与工具链底座，提供多模型统一调用（OpenAI / Anthropic）、工具执行循环、多 Agent 编排与子代理委托、OS 级沙箱隔离（macOS Seatbelt / Linux Landlock+seccomp）、Git 工作区检查点、MCP 客户端、可签名插件系统、差分渲染 TUI，以及 Python / TypeScript 跨语言 SDK 契约。

## 技术栈与约束

- **核心语言**：Go（版本以 `go.mod` 为准，当前 `go 1.26.7`），纯标准库为主的模块化多包结构
- **跨语言 SDK**：`sdk/python`（Python 3.12+ `unittest`）、`sdk/typescript`（Node.js 22+ `--experimental-strip-types --test`）
- **CI 门禁**：`.github/workflows/ci.yml` 包含 `build`（`ubuntu-latest` / `macos-latest` 全量编译、`go vet`、`go test`、`go test -race`、`gofmt -l`）、`sdk-contract` 与可选 `e2e`

## 目录结构

```text
auto-harness/
├── cmd/
│   ├── harness/                # 主 CLI / REPL / TUI / RPC / 插件与信任管理入口
│   ├── mockllm/                # 本地 Mock LLM 服务（用于离线测试与 SDK 契约验证）
│   └── plugin-registry-sign/   # 插件仓库索引签名工具
├── agent/                      # 核心 Agent 循环、消息历史与工具调用执行
├── agentprofile/               # Agent 环境 Profile 解析与加载
├── config/                     # 运行时配置与模型供应商参数
├── contextmgr/                 # 上下文窗口预算与压缩治理
├── llm/                        # OpenAI / Anthropic 适配器与流式响应
├── tools/                      # 内置工具集（文件读写、Shell、搜索等）
├── perm/                       # 权限决策与策略校验
├── sandbox/                    # OS 级沙箱（macOS / Linux）
├── plugins/ & ext/ & shellext/ # 托管插件、扩展加载与最小权限策略
├── mcp/                        # Model Context Protocol 客户端
├── orchestrator/               # 多 Agent 编排与子代理调度
├── gitkit/                     # Git 工作区自动检查点与回滚
├── session/                    # 会话持久化与恢复
├── tui/ & jsonout/ & rpc/      # 差分渲染 TUI、JSON 事件流与 RPC 模式
├── sdk/                        # Python 与 TypeScript SDK 及契约测试
├── telemetry*/                 # 遥测采集与后端导出
├── docs/                       # 专题设计文档（Profile/上下文/检查点/子代理/架构/CLI）
└── e2e/                        # 端到端测试（-tags e2e）
```

## 常用命令

```bash
# 全量构建、静态检查、格式化检查与单元测试
go build ./...
go vet ./...
go test ./...
go test -race ./...
gofmt -l .

# 运行 SDK 契约测试
mkdir -p bin
go build -o bin/harness ./cmd/harness
go build -o bin/mockllm ./cmd/mockllm
HARNESS_BIN="$(pwd)/bin/harness" MOCKLLM_BIN="$(pwd)/bin/mockllm" python3 -m unittest discover -s sdk/python/tests -v
HARNESS_BIN="$(pwd)/bin/harness" MOCKLLM_BIN="$(pwd)/bin/mockllm" node --experimental-strip-types --test sdk/typescript/test/contract.test.ts
```

## 项目禁忌与安全红线

1. **严禁提交未格式化代码或绕过测试**：所有 Go 文件必须通过 `gofmt -l .` 与 `go test -race ./...`。
2. **严禁硬编码 API Key**：不得在代码、测试或文档中写入 `OPENCODE_API_KEY` / `OPENAI_API_KEY` 等真实密钥；离线测试统一使用 `cmd/mockllm`。
3. **沙箱与插件权限不可默认放宽**：修改 `sandbox/`、`perm/` 或 `plugins/` 时必须保持最小权限原则并补齐对应单测。
4. **文档同步更新**：新增 CLI 参数、子系统或调整运行契约时，必须在同一个 PR 内同步更新 `AGENTS.md`、`docs/ARCHITECTURE.md` 与 `docs/CLI_REFERENCE.md`。
