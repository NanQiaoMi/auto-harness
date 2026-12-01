# 验证状态总账

这份表回答一个问题：**哪些结论是这台机器上真的跑出来的**。每一条都指向可复现的命令或
文档；没有证据的一律写「未验证」，不写成「已完成」。

环境：macOS（darwin/amd64）、Go 1.26.7、无模型 API key、无 Docker daemon、无 SSH 远端、
无 Windows 机器、无 GitHub runner。

## 一、本机已验证（有命令、有输出）

| 能力 | 证据 |
|---|---|
| 构建 / 静态检查 | `go build ./...`、`go vet ./...` 全绿 |
| 全量测试 | `go test ./...` 全绿（含 `-race` 覆盖 serve/audit/traceview/perm/runtime 的并发部分） |
| 环境探测 M1 | `harness env`、`harness -doctor`；`envprobe` 假环境测试（容器/CI/离线/worktree/Windows） |
| 声明式工具 M2 | `harness tool new/validate/test/list`；`toolspec` 测试（argv 不经 shell、占位符声明、三种输出） |
| 插件脚手架 M2 | `harness plugin new -lang python\|node\|go` → `plugin test` 真实握手（三语言） |
| 自编写自验证 M3 | `tool_forge` 五动作；`toolsmith` 原子安装 + 回滚；权限 `ask`/`list` 放行 |
| 执行器 M4/M12 | local 全绿；`executor.ShellFor` 平台解析；SSH 用假 `ssh`/`rsync` 覆盖命令构造、引号、路径包含、push/pull |
| HTTP 服务 M5 | 真机 `harness serve`：healthz/401/列表/指标/UI/起运行/SSE；运行生命周期与审批 fail-closed 有回归测试 |
| HTTP 服务续跑会话 R2-1 | `POST /v1/sessions/{id}/runs` 走 CLI 的 `runtime.Options.SessionID` 载入路径；`go test ./serve/ -run Session` 覆盖历史入上下文、404/409/400/501；`TestServeResumesASavedSession` 用假 provider 驱动真 runtime：续跑时发给模型的消息里有第一轮问答，会话文件从 2 条增长到 4 条 |
| MCP 服务端 M6 | 自带客户端连自带服务端端到端；`harness mcp-serve` 手工 stdio 回放 |
| 工作流 M7 | CLI 全命令；`POST /v1/workflows` + 审批门真机 curl 跑通（批准后 `result.text` 逐步骤）；HTTP 起的运行可 CLI resume |
| 工作流即评测任务 M7 | `evals/workflow-core` 离线跑通（`eval matrix` 100%）；`TestWorkflowTaskRunsOffline` 真构建二进制 |
| 可观测/审计 M8 | `gen_ai.*` 与 `pi.harness.*` 并存（schema 测试）；`harness trace` 生成 HTML；审计哈希链 + `audit verify` 端到端 |
| 出网策略 M9 | 策略单测 + 请求前拦截（服务器零命中） |
| 密钥 M9 | `secret://cmd` 真机解析（provider 返回 invalid-key 而非 missing）；审计里密钥出现次数 0 |
| SBOM / 吊销 / 防回滚 M9 | `harness plugin sbom`；吊销（版本/整插件/密钥）与降级拒绝均有安装测试；doctor 对坏 `revoked.json` 报 fail |
| 红队套件 M9 | `evals/safety` 4 个任务定义校验；检查全部程序化、无 judge |
| 评测矩阵 M10 | 两种布局发现、held-out 切分、门（成功率/成本/套件失败）单测；`eval matrix` 真机跑 workflow-core 100% |
| 每 pack 5 任务 M10 | 25 个 pack 任务全部通过定义校验与 fixture 存在断言 |
| 离线基线 + CI 门 M10 | `docs/eval-baseline.json`；本机复现 `-gate` 退出码 0 |
| 榜单 / skill 草案 M11 | `eval board` 排序、`skill draft` 从轨迹生成草案（含注入安全断言） |
| pack 发现 M11 | `pack index packs` → 5 条；`pack search` 排序/过滤/json |
| 平台可移植 M12 | `ShellFor` 三种平台；envprobe Windows 假环境；沙箱缺失时三处如实标注 |
| 性能基线 M12 | `scripts/bench.sh` 12 项实测记录；3000 文件 `repo_map`/`grep` 守卫（0.74s） |
| 并发 M12 | MCP 连接并发（barrier 证明）；serve 5 并发运行 + 审批隔离（`-race`） |

## 二、代码完成但**需要外部环境**才能验证

| 能力 | 缺什么 |
|---|---|
| 模型相关的一切行为 | **provider key**：pack 套件、`evals/safety`、`evals/*-core` 的成功率与成本数字 |
| 真实基线数字 | 同上；仓库只提交了离线基线，模型套件数字**故意空缺**（写 0% 会污染门） |
| 真实 SSH 执行器 | 一台可 ssh 的主机（`HARNESS_SSH_TEST_HOST` 对照测试未实现） |
| 真实 Docker 执行器 | Docker daemon + 镜像（单测用假 docker CLI 覆盖参数与路径翻译） |
| Windows | 一台 Windows 机器（目前全部是 `GOOS=windows` 假环境；`cmd /C` 语义未验证） |
| CI workflow | GitHub runner：`.github/workflows/ci.yml` 的 `eval-gate` 与 `bench` job **未在真实 runner 上执行过** |
| OTel/Prometheus 后端 | 一个 collector（gen_ai 面板与 remote write 的真实落库未验） |
| 1Password / macOS 钥匙串 | 真实钥匙串条目（只验证了 `secret://cmd` 路径与错误路径） |

## 三、明确未做（不是漏了，是取舍）

| 项 | 理由 |
|---|---|
| A2A 协议、角色化多 agent 团队 | 协议面大、收益低于收尾其它缺口 |
| pack 市场 UI、用户评分 | 需要服务端数据（下载量/打分），不是本地能力 |
| 插件加载并行化 | `ext.Manager` 的 scope 是栈，并发 `Setup` 会互相 undo，需改接口；理由见 [portability.md](portability.md) |
| 10 万文件规模压测 | 守卫测试用 3000 文件控制测试时长 |
| 出网策略覆盖 MCP/插件子进程 | 插件网络由 `sandbox.allow_network` 管，MCP 未接 |
| 审计日志远端汇聚 | 按大小轮转已内建（`max_file_bytes`/`keep_files`，跨文件验链）；远端 sink 未做 |
| 工作流循环/迭代语义 | 引擎刻意只做 DAG；迭代写在 agent 步里 |
| 多租户、配额、TLS | serve 是单进程单用户服务，前置网关负责这些 |

## 四、最终回归（2026-12-01）

```
go build ./...                                   通过
go vet ./...                                     通过
go test ./...                                    全绿
go test -race ./serve/ ./audit/ ./workflow/ ./runtime/ ./tools/   通过
gofmt -l .（排除 eval 夹具）                      干净
scripts/bench.sh 1 /tmp/final-bench.txt          12 条测量
CI 门本地复现：eval matrix -suite evals/workflow-core -baseline docs/eval-baseline.json -gate   exit 0
```

一处 CI 隐患顺手修掉：`ci.yml` 的 gofmt 检查会扫到 eval 夹具（`packs/*/evals/*/workspace`），
一个「故意未格式化」的夹具会把 CI 判红。现在夹具被显式排除，并写明了理由。

## 五、怎么用这份表

- 要判断「这个能力能不能信」：先看第一节有没有证据，再看第二节缺什么。
- 要在有 key 的机器上补齐第二节：`docs/eval-baseline.md` 有完整的产出基线命令。
- 要接手继续做：第三节是明码标价的取舍，不是待办清单的意外遗漏。
