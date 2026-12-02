# 测试、CI 与自检怎么做

`go test` / race / fuzz / bench、真实模型 e2e、CI 三个 job、`-eval` 与 `-doctor`。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「测试」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 测试

```bash
go vet ./...
go test ./...            # 单元 + 离线集成（不联网）
```

### 真实模型端到端测试

[e2e/](../e2e/live_test.go) 里的测试打真实网关，模型固定为 `deepseek-v4.1-flash`（OpenCode Go 路由）。它们用 `e2e` build tag 隔离，默认 `go test ./...` 不会执行：

```bash
export E2E_API_KEY=<你的 key>        # 或 MAGPIE_GATEWAY_KEY（本机路由）
export E2E_BASE_URL=http://127.0.0.1:3425/v1
export E2E_MODEL=mistral/deepseek-v4-1-flash-1017
go test -tags e2e -timeout 600s -v ./e2e/
```

覆盖：文本补全、bash 工具调用闭环、文件工具读写改往返、会话持久化与恢复、请求级上下文预算与自动摘要（保留最新用户意图、tool call/result 不悬空、摘要分块合并、失败回退、会话重载一致）、上下文压缩后信息保真、推理流透传且不污染转录、工具失败后的恢复、上下文超时中止、进程扩展工具、进程扩展否决工具调用（`event.consult` 反向通道：否决、答不上来拦下、没声明就不问）、进程扩展改写 prompt（`input` 反向通道：改写后的话真的到了模型那里）、MCP 工具、MCP resources、会话分叉与分支、权限拦截与放行、遥测落盘、OTLP 投递、Prometheus remote write 投递、工具渲染器接管呈现、`!` 快捷（含 `!!` 不进上下文）、文件变更队列串行化、Prompt 模板参数替换、项目上下文文件（AGENTS.md / SYSTEM.md）、Skills（渐进披露、模型自己读 SKILL.md、`/skill:name` 显式调用、参数传递、`disable-model-invocation` 隐藏、skill 不能自己执行命令）、RPC 模式（子进程协议：prompt 出答案、状态与历史、bash 命令与退出码、未知命令不毁会话、skill 走 RPC 也生效、关掉 stdin 后仍等运行结束）、JSON 输出模式（会话头在前、事件流完整、增量拼出答案、工具调用与结果在流上、非法模式值报错）、Git 内置工具与工作区检查点（工作树/index/HEAD、跨分支与 detached HEAD、refs/tag/远程 ref、stash 栈、merge 冲突 index、忽略文件与空目录边界、跨 worktree 保护、连续回退不向前跳、失败 fail-closed）。

离线测试还覆盖 profile 的严格 schema、未知字段拒绝、环境变量展开、配置覆盖优先级、
显式空工具集、插件与 MCP 白名单、Skills/Prompt 选择、旧插件兼容、`plugin.json`
的 `cwd`/symlink 逃逸拒绝、能力授权、plugin registry 的 semver/依赖回溯、Ed25519
签名与协议域、篡改/未信任 key 拒绝、发布者信任库、远程未签名默认拒绝、归档逃逸、
SHA-256 与树摘要、升级/卸载事务、lockfile v1→v2 兼容和来源校验、进程重启的生命周期
计数与 manifest 不变性、重启空窗期的 fail-closed，以及未持久信任的项目 profile 不加载。

未设置 key 时这些测试自动跳过（`t.Skip`），所以 CI 上安全。

### CI

[.github/workflows/ci.yml](../.github/workflows/ci.yml) 跑三个 job：

- **build**：`ubuntu-latest` 和 `macos-latest` 两个平台上跑 `go build ./...`、`go vet ./...`、`go test ./...`、`go test -race ./...`，外加一个 gofmt 检查。工具链跟着 `go.mod` 走（`go-version-file: go.mod`），所以 CI 用的版本就是模块声明的那个。Linux 能跑是因为终端代码按平台拆开了：`tui/term_bsd.go` 用 BSD 的 termios 布局，`tui/term_linux.go` 用 Linux 的（控制字符在前，标志位在后，顺序相反）。**tag 上也会跑**（`tags: ["v*"]`）。
- **sdk-contract**：编译真实 `harness` 与 `mockllm` 二进制，分别跑 Python 与 TypeScript SDK 的跨语言黑盒契约测试（覆盖 RPC 文本/多模态问答与进程扩展工具/命令/`event.consult`）。
- **e2e**：真实模型的端到端测试。路由由仓库变量 `E2E_BASE_URL` / `E2E_MODEL` 与 secret `E2E_API_KEY` 决定，**没有配齐时这一步跳过而不是失败**（`if: env.E2E_BASE_URL != '' && env.E2E_API_KEY != ''`）——所以公开仓库克隆下来、或者换一把新 key 的过程中都不会红。本地默认值指到本机路由（`http://127.0.0.1:3425/v1`、`mistral/deepseek-v4-1-flash-1017`）。

### 评测与自检（[eval/](../eval/)、[docs/eval.md](eval.md)）

`-eval` 用真实 `harness` 二进制跑一组 `task.json`，每个任务在独立临时工作区里执行，跑完用命令退出码、文件内容或模型 rubric 检查结果，最后产出 JSON/Markdown 报表：成功率、pass@k、轮数、token（含缓存读/写）、估算费用、耗时和失败详情。

```bash
go build -o bin/harness ./cmd/harness
HARNESS_MODEL=claude-sonnet-5-5 ./bin/harness -eval ./evals -eval-parallel 2
```

隔离规则：每次运行复制 fixture、使用独立会话目录、默认写一份临时配置，显式放行 `bash` / `write` / `edit` / `git` / `checkpoint`（内置 deny 底线仍优先判定），父进程的 key/base URL 通过环境传给子进程。`-eval-user-config` 复用用户完整配置。任务格式、检查类型、`judge`、`-record`/`-replay`、报表字段和已知边界见 [docs/eval.md](eval.md)。

`-doctor` 是只读自检：Go 版本、配置文件、密钥是否存在（只报告存在性，不打印值）、会话目录可写性、沙箱后端、MCP 配置、托管插件、当前工作区是否为 Git 仓库。`-doctor-json` 输出机器可读结果（同时隐含 `-doctor`，不会误入 REPL）。

关键路径的基准与解析器模糊测试：

```bash
go test -run '^$' -bench . -benchmem ./contextmgr ./eval ./rpc ./plugins ./telemetrybackend/snappy ./telemetrybackend/prompb
go test -run '^$' -fuzz '^FuzzDecode$' -fuzztime=30s ./telemetrybackend/snappy
```

benchmark 覆盖上下文估算、压缩、JSONL 事件流解析、RPC 分帧、插件归档解包、snappy 与 prompb；fuzz 覆盖 RPC 命令、会话 JSONL、frontmatter、envsubst、插件归档、snappy 与 prompb。CI 的 `go test ./...` 会跑种子语料，完整 fuzz 由每周定时任务执行（[.github/workflows/fuzz.yml](../.github/workflows/fuzz.yml)）。
