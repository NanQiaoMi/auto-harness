# 验证状态总账

这份表回答一个问题：**哪些结论是这台机器上真的跑出来的**。每一条都指向可复现的命令或
文档；没有证据的一律写「未验证」，不写成「已完成」。

环境：macOS（darwin/amd64）、Go 1.26.7、无模型 API key、无 Docker daemon、无 SSH 远端、
无 Windows 本机机器。Windows 只有 CI 的 `build (windows-latest)` 观察 job —— 它的真实失败清单
（106 用例 / 24 包）在第四节，别把 job 的绿色当成通过。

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
| 失败轨迹保存 R6-9 | 假 harness 一过一挂只存 1 份、路径进报告；`-traces all/none`、无报告不写；假密钥与 `password=` 被替换且每行仍是合法 JSON；矩阵两套件同 id 任务各存一份，`skill draft --from-report` 只靠记录路径生成 2 份草案。`go test ./eval/ -run 'Trace\|RedactStream' ./skilldraft/ -run Recorded`；Windows 上这些用例因假 harness 是 sh 脚本而跳过 |
| pack 发现 M11 | `pack index packs` → 5 条；`pack search` 排序/过滤/json |
| 远端路径 POSIX 化 R6-10 | 容器 / SSH 路径的映射与包含判断只用 `path`：反斜杠、`..` 逃逸、同前缀兄弟目录、盘符路径、根为 `/` 的表驱动用例在 macOS/Linux 上就能跑，不依赖 Windows runner。`go test ./executor -run 'Remote\|ContainerPath' ./tools -run 'ContainerPath\|RejectHostPaths'`；新增用例在旧代码上失败。用假 `docker` CLI 的 7 个用例在 Windows 上跳过：假容器靠 sh 执行 `cat`/`sleep`，属于夹具限制 |
| 插件可执行判断 R6-11 | Windows 规则（PATHEXT 扩展名、补 `.exe`、去后缀得插件名）是纯函数，在 macOS/Linux 上就能跑。`go test ./ext -run 'Executable\|ResolveFor'`；发现类用例的夹具在 Windows 上写 `.exe` 文件名，home 隔离同时设置 `HOME` 与 `USERPROFILE` |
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
| Windows | ⚠️ **观察 job 真实失败：106 个用例 / 24 个包**（2026-12-03，run 47105834806，清单与归类见第四节）；本地只有 `GOOS=windows` 交叉编译。`build`/`vet` 通过，`go test` 不是 |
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
| 自我改进闭环实验（R4） | 工具链已落地（R6-3 ~ R6-5、R6-9：`eval compare`、`skill draft --from-report`、失败轨迹保存，流程见 [skill-drafts/README.md](skill-drafts/README.md)）；**需要真实 key 的「基线 → 按草案改 → 复测 → compare」实验尚未跑**，依赖 R1-2 |

> 已从本表移出的两项（2026-12-02 完成）：**A2A 协议与角色化多 agent**（M7 落地：`message/send`、`message/stream`、按步切 profile）；**出网策略覆盖 MCP 与插件子进程**（R2-2：MCP 四层校验 + 插件代理环境 + doctor 如实标注平台能力）。

## 四、回归记录（2026-12-02；Windows 清单更新于 2026-12-03）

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

### Windows 观察 job 的真实失败清单（2026-12-03，R6-7 第一步）

**日志来源**：`gh run list --branch main --limit 5` → run `47105834806`（Merge PR #51，
commit `8997247`）→ `build (windows-latest)` job `144251273140`。前一次 run `47100657132`
（commit `8f9a132`）的失败集合与它**逐条相同**（106 条、24 包、测试名完全一致），说明这不是抖动。
抓取与分析命令：

```bash
gh run view 47105834806 --job 144251273140 --log > win.log
# gh 每行带 "job<TAB>step<TAB>timestampZ " 前缀，不洗掉的话 ^--- FAIL 一条都匹配不到
perl -pe 's/^\x{FEFF}//; s/^.*?\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z ?//' win.log > win.clean.log
grep -c '^--- FAIL' win.clean.log                                                    # 106
grep -E '^FAIL[[:space:]]+github' win.clean.log | awk '{print $2}' | sort -u | wc -l  # 24
```

**统计当时这个 job 在 GitHub 上是绿的，但「绿」不是证据**：`build (windows-latest)` 的 `build` / `vet` /
`test` 三步当时都带 `continue-on-error: ${{ matrix.os == 'windows-latest' }}`（`.github/workflows/ci.yml`），
所以完整日志的最后一行是 `##[error]Process completed with exit code 1`，job 结论仍是 success。
要判断 Windows 的真实状态只能读日志里的 `--- FAIL` 行。R6-18 已去掉这三处 `continue-on-error`，
现在 Windows job 和 macOS、Linux 一样是门禁：绿就是真绿。

**进展**：以 R6-10 开工前的 72 条为起点，#62 → 59、#63 → 45、#64 → 41、#65 → 31、#66 → 25、#67 → 13；#68（R6-16）清掉 12 条夹具问题后只剩 `TestGuardNormalizesPaths`，这是产品问题：权限规则里用 `/` 写的路径在 Windows 上匹配不到，连内置的受保护路径拒绝也失效。#69（R6-17）修复后为 **0**，R6-18 随即把 Windows job 转为必过。下面的表格保留首次统计时的样子，作为基线。

**数字**：**106 个失败用例，分布在 24 个包**；`go build ./...` 与 `go vet ./...` 通过，失败全部在
`go test ./...`。按根因归类（逐条，106 条无遗漏）：

| 归类 | 条数 | 含义 |
|---|---|---|
| **产品问题** | **45** | 真实用户在 Windows 上会遇到，改代码才能消掉 |
| **测试夹具** | **50** | 断言依赖 POSIX 语义：`chmod`、符号链接、shell 脚本当可执行文件、`/tmp`、`HOME`、路径分隔符 |
| **应改成 `t.Skip`** | **10** | runner 上没有 poppler/mutool、`rg`、`ctags`，用例失败是因为工具缺席 |
| **未归类** | **1** | 证据不足，保留在清单里等复查 |

**按包**：

| 包 | 失败数 | 代表用例 | 归类 | 处置 |
|---|---|---|---|---|
| `executor` | 26 | `TestDockerExecutorRoundTrip`、`TestLocalProcessOutlivesStartContext`、`TestSSHRunAndFiles` | 产品 12 / 夹具 14 | 12 条改代码（`filepath` 校验容器路径 9、无进程组 2、权限位 1）；14 条换夹具（假 `ssh` 脚本 11、`printf`/`pwd`/POSIX 语法 3） |
| `tools` | 25 | `TestExecutorFileToolsUseContainerPaths`、`TestDocumentRenderPDFPages`、`TestReadWriteEditRoundtrip` | 产品 6 / 夹具 10 / 应 skip 8 / 未归类 1 | 6 条改代码（容器路径 4、进程组 1、句柄 1）；8 条加 `t.Skip`；10 条换夹具 |
| `runtime` | 12 | `TestManagedPluginDirectoryIsDiscovered`、`TestToolDirsOrder`、`TestForkCanBeCancelled` | 产品 6 / 夹具 6 | 6 条改代码（可执行位 3、句柄 2、容器路径 1）；6 条换夹具（`/proc`、`/tmp`、`HOME`、POSIX 字面量） |
| `cmd/harness` | 7 | `TestDoctorFailsOnABrokenRevocationList`、`TestCheckDocumentsReportsAvailableTools`、`TestPackCommandInitValidateInstallListRemove` | 产品 2 / 夹具 3 / 应 skip 2 | 2 条改代码（插件发现、插件启动无 `.exe`）；2 条加 `t.Skip`；3 条换夹具（`HOME`、Unix 出网文案） |
| `mcp` | 4 | `TestServerResourceListAndRead`、`TestClientReadsWorkspaceResources` | 产品 4 | `file://` URI 往返 3 条 + 路径二次转义 1 条，改代码 |
| `audit` | 3 | `TestRotationWithConcurrentLoggersKeepsTheChain` | 产品 3 | 轮转 `rename` 2 条 + 权限位 1 条，改代码（关闭句柄后再 rename / 用 ACL） |
| `session` | 3 | `TestForkCreatesIndependentSession`、`TestSessionImageBlobPersistenceAndReload` | 产品 2 / 夹具 1 | 会话 ID 撞车 1、权限位 1 改代码；`chmod 0500` 那条换夹具 |
| `plugins` | 3 | `TestManifestExtensionAndDiscovery`、`TestBuildSBOM` | 产品 3 | 可执行位 2 + 权限位 1，改代码 |
| `verify` | 3 | `TestRunCommandsBoundsOutput`、`TestRunCommandsTimesOut` | 夹具 3 | 用例里 `printf` / `tr` / `sleep` 是 POSIX 命令，`cmd.exe` 没有 |
| `eval` | 3 | `TestRunSuitePassesAndWritesReports`、`TestExtraArgsReachChildRuns` | 夹具 3 | 套件任务与假模型都是 POSIX 脚本 |
| `perm` | 2 | `TestNormalizePath`、`TestGuardNormalizesPaths` | 夹具 2 | 断言 `/repo/…`、`/etc/` 字面量；`NormalizePath` 用 `filepath` 会把它们变成 `\repo\…` |
| `envprobe` | 2 | `TestProbeGitWorktreeFile`、`TestProbeLinuxContainerCI` | 夹具 2 | 假环境铺的是 `/repo`、`/bin/bash` 这类 POSIX 路径 |
| `telemetrybackend/prompb` | 2 | `TestMarshalMatchesTheReference` | 夹具 2 | 参考实现是 `oracle` 脚本（假可执行文件） |
| `ext` | 1 | `TestDiscoverFindsExecutables` | 产品 1 | 扩展发现按可执行位判定，Windows 上永远为空 |
| `knowledge` | 1 | `TestIngestFileIncrementalAndRemove` | 产品 1 | 权限位 0600 |
| `contextmgr` | 1 | `TestFileArtifactStoreWritesContentAndDeduplicates` | 产品 1 | 权限位 0600 |
| `telemetry` | 1 | `TestFileExporterCreatesAPrivateFile` | 产品 1 | 权限位 0600 |
| `rpc` | 1 | `TestNewSessionSwitchesCurrentSession` | 产品 1 | 会话文件句柄未释放，`TempDir` 清理失败 |
| `workflow` | 1 | `TestRunExecutesInDependencyOrder` | 产品 1 | 状态文件权限位 0600 → 666 |
| `secret` | 1 | `TestResolveCommand` | 夹具 1 | 假 `/bin/sh` 是脚本，Windows 不能直接执行 |
| `sandbox` | 1 | `TestResolveExpandsSymlinks` | 夹具 1 | `resolve("/tmp")` 在 Windows 上落到当前盘的 `D:\tmp` |
| `telemetrybackend` | 1 | `TestPrometheusBodyMatchesTheReferenceDecoder` | 夹具 1 | 假 `decoder` 是可执行脚本 |
| `telemetrybackend/snappy` | 1 | `TestEncodeMatchesTheReference` | 夹具 1 | 同上 |
| `cmd/plugin-registry-sign` | 1 | `TestGeneratePublisherKeyRefusesOverwrite` | 产品 1 | 私钥权限位 0600 → 666，且覆盖保护依赖权限位 |

#### 45 条产品问题按根因分组

| 根因 | 条数 | 证据（日志原文） | 为什么是产品问题 |
|---|---|---|---|
| **容器路径用 `filepath` 校验 POSIX 路径**（R6-10：7 条纯函数 / 工具用例由产品修复消掉；另 7 条 `TestDocker*` 修完后暴露出假 `docker` 是 sh 脚本，归为夹具、Windows 上跳过） | 14 | `executor: workspace "/workspace" must be an absolute container path`；`containerPath("/workspace/a") = "\\workspace\\workspace\\a"` | `filepath.IsAbs("/workspace")` 在 Windows 上是 **false**（Windows 认为绝对路径必须有盘符），于是 `executor/docker.go` 的配置校验直接拒绝所有 Docker 后端；`containerPath` 又用 `filepath.Join` 把容器内的 `/workspace` 拼成 `\workspace\workspace\a`。容器路径按定义就是 POSIX 的，这里该用 `path` 而不是 `filepath`。与 runner 有没有 Docker 无关：`TestConfigNormalizeAndValidate`、`TestDockerContainerPathRejectsEscape` 是纯函数用例，同样失败 |
| **文件权限位（0600 / 0700）**（R6-15：文档写明尽力而为，Windows 上跳过该断言） | 9 | `mode = 666, want 0600`；`blobs dir perm = 777, want 0700` | 见本节末「Windows 权限位」：代码按 0600/0700 写「私有」文件，Windows 上不生效。测试只是把这个事实暴露出来 |
| **按可执行位判定「是不是插件」**（R6-11 已修，#63） | 7 | `found = [], want [...\one]`；`managed plugins = 0, want 1`；`candidates = 1, want 2` | `ext.isExecutableFile` 判 `mode&0111`，Windows 的文件 mode 恒为 0666，于是**扩展、插件、MCP server 候选永远发现不到**。真实后果：Windows 用户装了插件也加载不出来 |
| **文件句柄未释放 / 清理失败**（R6-14 修复 RPC 会话句柄） | 4 | `TempDir RemoveAll cleanup: unlinkat …: The process cannot access the file` | Windows 不允许删除仍被打开的文件。测试只是在清理阶段炸，但它说明会话/进程表在关闭后仍持有句柄——真实用户看到的是「删不掉旧会话」「换会话时文件被占用」 |
| **`file://` URI 往返**（R6-12 已修，#64） | 3 | `invalid resource URI "file://C:/Users/...": a file URI must not name a host` | `mcp.ResourceURI` 输出 `file://C:/…`，`ParseResourceURI` 再把 `C:` 当 host 拒绝。**MCP 客户端在 Windows 上列出来的资源读不回来**（自己的输出自己都不接受） |
| **进程组语义缺失**（已修，#65：Windows 用 Job Object） | 3 | `background process 1556 did not stop`；`exit code = 1, want -1 for a killed process` | `executor/proc_other.go` 里 `setProcessGroup` / `configureProcessGroup` / `signalGroup` 全是空实现或只杀直接子进程（注释里写明了）。后果：Windows 上取消/超时/`process stop` 杀不掉子进程树 |
| **审计轮转 `rename`** | 2 | `rotate to …audit.000001.jsonl: rename …: The process cannot access the file because it is being used by another process` | Windows 不允许重命名已打开的文件。审计写入器在持有句柄时轮转，**轮转在 Windows 上必然失败**，链会在轮转点断掉 |
| **会话 ID 撞车** | 1 | `fork: open …20261203-115742.124821200.jsonl: The file exists.` | `session.New` 与 `session.Fork` 都用 `time.Now().UTC().Format("20060102-150405.000000000")` 当 ID，并配 `O_CREATE\|O_EXCL`。时间戳精度不足时同一进程内两次生成同一个 ID，fork 直接失败 |
| **MCP prompt 路径二次转义**（R6-12 已修，#64） | 1 | `location="C:\\Users\\RUNNER~1\\…\\SKILL.md"` | skill 的 `<location>` 属性在 Windows 上被转了两次，模型读到的是 `C:\\Users\\…` |
| **插件启动不带 `.exe`**（R6-11 已修，#63） | 1 | `ext: …\demo\demo: start: exe…` | Go 在 Windows 上产出 `demo.exe`，加载器仍按 `demo` 启动。`harness plugin new/test` 在 Windows 上走不通 |

#### Windows 权限位：0600 ≠ 私有（产品事实，不是夹具问题）

9 条权限位断言失败（`mode = 666, want 0600`、`777, want 0700` 一类）指向同一个事实，这里单独写清楚，因为它不是「测试写法不对」：

- Go 的 `os.OpenFile(..., 0o600)` / `os.MkdirAll(..., 0o700)` 在 Windows 上**不设置 ACL**，
  `os.Chmod` 只能翻转只读位，`Stat().Mode().Perm()` 恒为 `0666` / `0777`。
- 于是本项目里所有「私有文件」的承诺在 Windows 上都不成立：审计日志、会话 `.jsonl` 与 blobs、
  `secret` 材料、SBOM、插件私钥（`cmd/plugin-registry-sign`）、工作流状态文件、知识库分块缓存。
  这些文件在**同一台机器上的其他账户**面前是可读的。
- 受影响路径靠的是「目录默认 ACL」而不是代码：换句话说，隐私性来自用户把家目录放哪，
  而不是来自这行权限位。

处置有两条路，**R6-15 已选第 1 条**，事实与决定写在 [security.md](security.md) 第 7 节：

1. **文档写明**（成本≈0）：承认 Windows 上 0600 只是「尽力」，需要真正的私有请用 NTFS ACL 或
   加密卷；测试改成 `runtime.GOOS == "windows"` 时跳过权限位断言。
2. **改用 ACL**（成本高）：Windows 上用 `golang.org/x/sys/windows` 设置仅当前用户 + SYSTEM 的
   DACL，其余平台维持 POSIX mode；测试按平台分支断言。这需要新增依赖，且要处理继承 ACE 的清理。

建议先走 1、把 2 记成后续卡：1 让「文档说的」和「代码做的」一致；2 是真正的修复，但属于跨平台
权限抽象，值得单独一个 PR 而不是塞进 R6-7。

#### 10 条应改成 `t.Skip`

都在 `tools`（8）与 `cmd/harness`（2）。它们失败的原因是**外部工具缺席**，不是代码或夹具错：

- poppler / mupdf-tools：`TestDocumentExtractPDFWithPdftotext`、`TestDocumentExtractPDFWithMutoolFallback`、
  `TestDocumentEmptyPDFTextMentionsOCR`、`TestDocumentRenderPDFPages`、`TestDocumentRenderWithMutool`、
  `TestCheckDocumentsReportsAvailableTools`、`TestCheckDocumentsReportsPartialTools`；
- `rg`：`TestGrepRipgrepJSON`、`TestRepoMapRipgrepBackend`；
- `ctags`：`TestRepoMapCtagsBackend`。

这些用例应当先用 `exec.LookPath` 探测，缺席时 `t.Skip("poppler/mutool 未安装")`。现在它们把
「runner 没装工具」记成了失败，污染了这张表。

#### 1 条未归类

- `tools/TestGrepTextBackend` — `grep_test.go:143: context line was not parsed`，日志里
  `./a.go-2-` / `./a.go:3-` 这段输出看起来符合上下文行的格式，但断言仍判失败。到底是
  CRLF、`-` 分隔符还是路径前缀的问题，本轮证据不足，**保留为未归类**，不猜。

#### 下一步（按包拆 PR，不在本轮做）

1. 先做「低成本、高确定性」的一批：10 条 `t.Skip`、11 条假 `ssh` 脚本（testdata 换成 `.exe` 或改
   `RunArgv`）、3 条 `pwd`/`printf` 断言。
2. 再做产品问题的代码改动，按包拆：`executor`（容器路径 + 进程组）、`mcp`（URI）、`ext`/`plugins`/`runtime`
   （可执行位）、`audit`（轮转句柄）、`session`（ID + 句柄）。
3. 清单清空后再把 `continue-on-error` 从 Windows 那三步上摘掉，让它重新成为门禁。（R6-18 已完成）

> 本节只记录事实与归类，**不含任何代码改动**；修复按包单独提交。

## 五、怎么用这份表

- 要判断「这个能力能不能信」：先看第一节有没有证据，再看第二节缺什么。
- 要在有 key 的机器上补齐第二节：`docs/eval-baseline.md` 有完整的产出基线命令。
- 要接手继续做：第三节是明码标价的取舍，不是待办清单的意外遗漏；第四节是最近一次回归的真实结果。
