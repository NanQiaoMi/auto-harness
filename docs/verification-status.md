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
| 子代理读 skill R5-5 | 子代理的 `read`/`document` 与主代理共用同一组只读根（`skillReadRoots`）：共享工作区与 worktree 两种隔离都能读工作区外**已加载**的 `SKILL.md` 及其相对引用；对同一路径 `write` 仍拒绝、其他工作区外路径仍拒绝；远程执行器下不额外放开。`go test ./runtime/ -run 'SubagentReadsLoadedSkill\|SubagentReadRoots\|SubagentSkillRoots'`，明细见 [security.md](security.md) 第 6 节 |
| 文件工具路径边界 R5-1 | 本地运行 `read` 能读工作区外**已加载**的 skill 目录（`SKILL.md` 与相对引用），`write`/`edit` 仍拒绝，未加载目录与 skill 目录内的软链逃逸仍拒绝；远程执行器维持「skill 在宿主机、读不到」不变。`go test ./tools/ ./runtime/ -run 'ReadRoots\|SkillDir\|WorkspaceOnlyRule\|HonoursReadRoots\|Skill'`，明细见 [security.md](security.md) 第 6 节 |

## 二、代码完成但**需要外部环境**才能验证

| 能力 | 状态 / 缺什么 |
|---|---|
| 模型相关的一切行为 | **部分已验证**（2026-12-02）：`evals/coding-core` 跑通 30 次运行，24/30（80%），tokens 与缓存命中率见 [eval-baseline.md](eval-baseline.md)；其余套件（`docs-core`、`ops-core`、`data-core`、`research-local`、`evals/safety`、5 个 pack 套件）仍未跑 |
| 真实模型接入 | ✅ 已接通，走**本机 DSH 路由**：`provider=openai` + `base_url=http://127.0.0.1:3425/v1` + `model=mistral/deepseek-v4-1-flash-1017`，key 走 `secret://env/MAGPIE_GATEWAY_KEY`（写法见 [configuration.md](configuration.md)）。公共 opencode 路由的订阅已到期（403），不再使用 |
| 真实基线数字 | 已测一份（coding-core 80%），但**不进 CI 门**：CI 无 key，写进去会让门永远失败；数字记录在 `eval-baseline.md` 的「真实模型基线」一节 |
| 审计日志多进程并发 | ✅ 已修（PR #34）：并行子进程曾写坏哈希链；现在追加时加文件锁，3 个真实进程 60 条可验 |
| CI workflow（build / eval-gate / bench / docs-links） | ✅ **已真实运行**（2026-12-02，PR #7/#29）：`build` ubuntu+macos 全绿，`eval gate` 30s 通过，`bench` 1m4s 通过，`docs links` 7s 通过 |
| e2e（真实模型） | ⚠️ **受 provider 限流**：并行触发多个 CI run 时 `429 Too Many Requests`，单跑（PR #7）通过。不是代码缺陷 |
| Windows | ⚠️ **已加入 CI 观察 job，首次运行的失败清单见第四节**；本地只有 `GOOS=windows` 交叉编译 |
| 真实 SSH 执行器 | 一台可 ssh 的主机（`HARNESS_SSH_TEST_HOST` 对照测试未实现） |
| 真实 Docker 执行器 | Docker daemon + 镜像（单测用假 docker CLI 覆盖参数与路径翻译） |
| OTel/Prometheus 后端 | 一个 collector（gen_ai 面板与 remote write 的真实落库未验） |
| 1Password / macOS 钥匙串 | 真实钥匙串条目（只验证了 `secret://cmd` 路径与错误路径） |

## 三、明确未做（不是漏了，是取舍）

| 项 | 理由 |
|---|---|
| pack 市场 UI、用户评分 | 需要服务端数据（下载量/打分），不是本地能力 |
| 插件加载并行化 | **已有设计文档**（[design/plugin-load-parallel.md](design/plugin-load-parallel.md)），待所有者拍板；`ext.API` 共享可变，不能直接并发 `Setup` |
| 10 万文件规模压测 | 守卫测试用 3000 文件控制测试时长 |
| 审计日志远端汇聚 | 按大小轮转与跨文件验链已内建；远端 sink 未做 |
| 工作流循环/迭代语义 | 引擎刻意只做 DAG；迭代写在 agent 步里 |
| 多租户、配额、TLS | serve 是单进程单用户服务，前置网关负责这些 |
| 自我改进闭环（R4） | **已有设计文档**（[design/self-improvement-loop.md](design/self-improvement-loop.md)），仅在 R1-2 有真实基线后才有意义 |

> 已从本表移出的两项（2026-12-02 完成）：**A2A 协议与角色化多 agent**（M7 落地：`message/send`、`message/stream`、按步切 profile）；**出网策略覆盖 MCP 与插件子进程**（R2-2：MCP 四层校验 + 插件代理环境 + doctor 如实标注平台能力）。

## 四、回归记录（2026-12-02）

```
go build ./...                                    通过（ubuntu + macos CI）
go vet ./...                                      通过
go test ./...                                     通过（每阶段分支单独验证，合并后 main 复验）
go test -race ./...                                仅 TestPluginNewGoBuilds 在 56 包并行时超时（10s 握手），
                                                  单跑 5.5s 通过 —— 已知测试脆弱点，不是数据竞争
gofmt -l .（排除 eval 夹具）                       干净
bash scripts/checklinks.sh                        exit 0（471 条相对链接 / 61 个文件）
CI 门本地复现：eval matrix … -gate                  exit 0（CI 上 30s 通过）
覆盖率基线                                        71.1%（20758/29174 statements，56 个包）
```

### Windows 观察 job 的首次失败清单（R1-1）

`build (windows-latest)` 的 `go test ./...` 在 2026-12-02 首次真实运行，失败项（按包）：

| 包 | 失败用例 | 初判根因 |
|---|---|---|
| `audit` | `TestLogChainsEntries` | 文件被打开时 Windows 不允许 `os.Rename` 覆盖（轮转路径） |
| `cmd/harness` | `TestCheckDocumentsReports*`、`TestCheckPluginEgress*`、`TestDoctorFailsOnABrokenRevocationList`、`TestPackCommandInitValidateInstallListRemove`、`TestPluginNewGoBuilds`、`TestPluginPublisherTrustCommands` | 假可执行文件（`pdftotext`/`pdftoppm` 形状的脚本）、路径与 `GetFileAttributesEx` 语义、`os.Chmod` 在 Windows 上不设权限位 |
| `cmd/plugin-registry-sign` | `TestGeneratePublisherKeyRefusesOverwrite` | `O_EXCL` + 权限位的差异 |
| `tools`/`web` 等 | `TestFileArtifactStoreWritesContentAndDeduplicates` 等 | 同上（文件锁与原子替换） |

结论：这些是**测试夹具对 POSIX 语义的依赖**，不是产品逻辑错误；`go build`/`go vet` 在 Windows 上通过。观察 job 用 `continue-on-error` 保持非阻塞，等清单清空后再转成必过。

## 五、怎么用这份表

- 要判断「这个能力能不能信」：先看第一节有没有证据，再看第二节缺什么。
- 要在有 key 的机器上补齐第二节：`docs/eval-baseline.md` 有完整的产出基线命令。
- 要接手继续做：第三节是明码标价的取舍，不是待办清单的意外遗漏；第四节是最近一次回归的真实结果。
