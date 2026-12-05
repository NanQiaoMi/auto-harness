# auto-harness 后续开发计划 v3（收口 → 实证 → 补缺 → 演进）

> 版本：v3.1　日期：2026-12-02（2026-12-03 补 R5、R6）
> 前置：[roadmap-v2.md](roadmap-v2.md)（M1–M12 已在本地落地）、[verification-status.md](verification-status.md)
> 分工：**开发 agent 按本文逐卡执行；审阅者（Claude 主会话）逐个 PR 审阅**；合并由仓库所有者确认。

---

## 0. 给开发 agent 的一页纸

1. **先做 R0，R0 没合进 main 之前不开任何新功能。** 现在 M1–M12 的大部分代码还没提交，任何新改动都会和它搅在一起，审不动也回滚不了。
2. 每张任务卡 = 一个分支 = 一个 PR（A 类随手改除外，见 §2）。分支从最新 `origin/main` 切出。
3. 每个 PR 必须附**本轮真实执行**的验证输出（§2.3 模板）。没跑过的写「未验证 + 缺什么」，不能写「通过」。
4. 不准：直推 main、合并 PR、force push、`reset --hard`、`--no-verify`、给 `go.mod` 加外部依赖（零依赖是硬约束）、把真实密钥写进任何文件。
5. 卡片标了「🔒需拍板」的，先停下来在 PR/对话里提问，等所有者决定，不要自己选方向。
6. 拿不准是 A 类还是 B 类 → 按 B 类处理。

---

## 0.5 执行状态（2026-12-02 更新）

> 本节由执行过程维护：每张卡落地时补 PR 号与验证证据的位置。

| 卡 | 状态 | PR | 备注 |
|---|---|---|---|
| R0-1 | ✅ 已合入 | #7 | 17 个提交 + web 代理豁免修复 + 仓库卫生 + 计划文档 |
| R0-2 | ✅ 已合入 | #8 #9 #10 #11 #12 #13 | 按包依赖拆的 6 个阶段，每阶段单独构建+测试 |
| R0-3 | ✅ 已合入 | #8 | 删除 16MB `harness`、`.gitignore` 加 `/harness` |
| R0-4 | ✅ 已合入 | #7 + 后续各卡 | 文档矛盾随对应卡修正；`verification-status` 已重写 |
| R1-1 | ✅ 已合入 | #29 | Windows 观察 job + docs-links + 覆盖率 artifact；失败清单见 verification-status §四 |
| R1-2 | ⏸ 未做 | — | 需要 provider key |
| R1-3 | ⏸ 未做 | — | 需要 Docker daemon 与可 ssh 主机 |
| R1-4 | ⏸ 未做（可选） | — | 需要 collector / 钥匙串条目 |
| R2-1 | ✅ 已合入 | #18 | `POST /v1/sessions/{id}/runs`，409 占用，501 不支持 |
| R2-2 | ✅ 已合入 | #19 | MCP 四层校验 + 插件代理环境 + doctor 平台标注；顺带修 `config.merge` 丢 `egress` |
| R2-3 | ✅ 已合入 | #14 | 按大小轮转 + 跨文件哈希链 |
| R2-4 | ✅ 已合入 | #24 | resources/prompts + SIGHUP list_changed |
| R2-5 | ✅ 已合入 | #23 | ControlMaster 复用 + 远端进程组清理 |
| R2-6 | ✅ 已合入 | #30 | `timeout_seconds`，上限受 `-timeout` 约束 |
| R2-7 | ✅ 已合入 | #25 | 运行元数据持久化，重启只读，未完成标 interrupted |
| R2-8 | ✅ 已拍板（2026-12-03） | #17 | 先测量再决定，执行见 R6-1 |
| R3-1 | ✅ 已合入 | #26 | README 2679 → 277 行，内容迁入 docs/，核对脚本证明未丢 |
| R3-2 | ✅ 已合入 | #20 | `scripts/checklinks.sh` + `docs/README.md` 索引 |
| R3-3 | ✅ 已合入 | #15 | 六平台发布脚本 + tag artifact job；顺带修好 Windows 构建（tui） |
| R3-4 | ✅ 已合入 | #22 | `CHANGELOG.md` + `docs/versioning.md`；首版号 2026-12-03 定为 `v0.3.0`，发版准备见 R6-2 |
| R3-5 | ✅ 已合入 | #28 | 配置/会话版本化，只读迁移 + `harness config migrate` |
| R3-6 | ✅ 已合入 | #21 | `docs/architecture-review.md`（只出报告） |
| R3-7 | ✅ 已合入 | #27 | 覆盖率基线 71.1%，不设门 |
| R4 | ✅ 已拍板（2026-12-03） | #16 | 采用方案 C（半自动闭环），执行见 R6-3 ~ R6-5 |
| （额外） | ✅ 已合入 | #31 | 插件握手预算可调，修 `go test ./...` 的本地必红 |
| R5-1 | ✅ 已合入 | #43 | 只读放开「本次实际加载的 skill 目录」，write/edit 仍锁工作区 |
| R5-2 | ✅ 已合入 | #45 | 删除前先写 prune 记录；无记录的历史缺口默认判失败，`-allow-legacy-prune` 显式放行 |
| R5-3 | ✅ 已合入 | #44 + #49 | v1 会话在**任何**写入前迁移成树格式，留 `.v1.bak`；第一轮只覆盖了 `Append` 等四个入口，`SetLeaf`/`Compaction`/`AddBranchSummary` 由 R5-4 补齐 |
| R5-4 | ✅ 已合入 | #49 | 所有写入口统一走 `appendEntry`；迁移改用副本构建，失败时内存与磁盘都不变 |
| R5-5 | ✅ 已合入 | #48 | 子代理沿用父代理的 skill 只读根（remote 仍不放开）；顺带收紧「目录必须有 skill 注册才成为只读根」 |
| R6-1 | ✅ 已合入 | #59 | 已测：典型 3–5 个插件热启动 25–256ms < 300ms，R2-8 关闭；数据见 `docs/design/plugin-load-parallel.md` §8 |
| R6-2 | ✅ 已合入 | #52 | 版本号收成 `version.Version`；`v0.3.0` tag 待所有者打 |
| R6-3 | ✅ 已合入 | #55 | `harness eval compare` 逐任务翻转表 + `--gate` |
| R6-4 | ✅ 已合入 | #57 | `skill draft --from-report --failed`；评测报告不保存轨迹，端到端由 R6-9 补上 |
| R6-5 | ✅ 已合入 | #61（随 R6-9） | R4-PR3：文档与 `docs/skill-drafts/` 约定 |
| R6-6 | ✅ 已合入 | #53、#60 | 会话 ID 撞车已修（#53）；审计轮转在 Windows 上用 `FILE_SHARE_DELETE` 打开（R6-6b，#60） |
| R6-7 | 🔄 进行中 | #54、#56 | 清单已重写（#54：106 条 / 24 包）；夹具第一批 36 条已合入（#56）；其余按根因拆 PR |
| R6-8 | ✅ 已合入 | #58 | （新增）`agent.Submit` 并发起两次 run、`session.Fork` 与写入的数据竞争；两个 CLI 盲审发现，先写复现测试再修 |
| R6-9 | ✅ 已合入 | #61 | （新增）`eval` 把失败运行的事件流脱敏后存到报告旁 `traces/`，路径记进报告；`-traces failed\|all\|none` |
| R6-10 | ✅ 已合入 | #62 | （新增，R6-7 产品问题第 1 组）容器 / SSH 路径统一走 `executor.ResolveRemotePath`（POSIX 规则，反斜杠转斜杠，拒绝盘符路径）；Windows 上 14 条：7 条由产品修复消掉，7 条假 `docker` 用例归夹具跳过 |
| R6-11 | ✅ 已合入 | #63 | （新增，R6-7 产品问题第 2 组）插件 / 扩展是否可执行改由 `ext.IsExecutable` 判断：Unix 看可执行位，Windows 按 PATHEXT 扩展名；`./demo` 在 Windows 上解析到 `demo.exe`，`plugin test` 构建时输出 `.exe`；测试的 home 隔离补上 `USERPROFILE` |
| R6-12 | ✅ 已合入 | #64 | （新增，R6-7 产品问题第 3 组）MCP 资源 URI 按 RFC 8089 写盘符：Windows 上 `C:\x` 输出 `file:///C:/x` 并能读回（旧的 `file://C:/x` 仍接受）；`/skill:` 块的 `location` 属性改用 XML 转义，不再被 Go 引号把反斜杠翻倍 |
| R6-13 | ✅ 已合入 | #65 | （新增，R6-7 产品问题第 4 组）Windows 上本地命令与后台进程放进 Job Object：超时、取消、`process stop` 结束整棵进程树（不再只杀 `cmd.exe` 外壳），被杀进程按接口约定报告退出码 -1；不设「harness 退出即杀」，与 Unix 一致。`cmd.exe` 跑不了的 POSIX 语法测试在 Windows 上跳过 |
| R6-14 | ✅ 已合入 | #66 | （新增，R6-7 产品问题第 5 组）RPC 的 `fork` 写完分叉会话后关闭它（只报告、不切换），`new_session` 打开的会话由 `Server.Close` 收尾，Windows 上不再占着文件删不掉；`session.List` 时间相同时按 ID 排序，结果固定；skilldraft 测试夹具同时设置 `HOME` 与 `USERPROFILE`，Windows 上不再把真实用户目录当成 home |
| R6-15 | ✅ 已合入 | #67 | （新增，R6-7 产品问题第 6 组）Windows 权限位按 `docs/security.md` §7 第 1 条处置：文档写明 0600/0700 只是尽力而为，权限位与可执行位断言在 Windows 上跳过，其余断言照跑；`TestLoadAuditHonoursTheSwitch` 不再借 `/proc`，改用「父路径是普通文件」这种各平台都写不进去的路径；`TestLegacyMigrationFailureKeepsTheFile` 在 Windows 上跳过（目录只读属性挡不住新建文件） |
| R6-16 | ✅ 已合入 | #68 | （新增，R6-7 收尾：测试夹具）12 条 Windows 失败全是测试写法：JSON 里直接拼路径（反斜杠成了转义）、POSIX 的 `;` 与 `pwd`、写死 `/` 分隔符、`/repo` `/work` 这类在 Windows 上不算绝对的字面量、只对 macOS Seatbelt 有意义的 `/tmp` 用例、编译出的测试二进制缺 `.exe`、doctor 断言没跟平台能力走。产品代码不动。剩下的 `TestGuardNormalizesPaths` 是真问题（权限规则里写 `/` 的路径在 Windows 上匹配不到），单独处理 |
| R6-17 | ✅ 已合入 | #69 | （新增，安全修复）权限规则的 `paths` 在 Windows 上同时按本地形式和 `/` 形式匹配：之前内置的「受保护路径」拒绝规则（`.git`、`.env`、`.ssh`、`.aws/credentials`）在 Windows 上匹配不到，模型写这些文件只会被询问、不会被拒绝；用户用 `/` 写的路径规则同样失效。macOS/Linux 行为不变 |
| R6-18 | ✅ 已合入 | #70 | （新增，R6-7 完成标志，CI 文件改动）Windows 失败清零（72 → 0，#62–#69）后，去掉 `build (windows-latest)` 的 `build` / `vet` / `test` 三步上的 `continue-on-error`，Windows job 重新成为门禁 |
| R6-19 | ✅ 已合入 | #71 | （新增，发版前修复）停止 Docker 后台进程时，容器侧先结束会让 docker CLI 以 128+信号自行退出，`Wait` 报 143/255 而不是 -1；main 的 `-race` 因此时好时坏。`Stop` 一开始就记下「正在停止」，无论哪侧先结束都报 -1 |

**R1-2/3/4 未完成的原因只有一类**：需要所有者提供资源（provider key、Docker/SSH 主机、collector）。R6 是 2026-12-03 拍板后新开的离线工作，见 §8.6。

## 1. 现状基线（2026-12-02 实测）

| 项 | 数值 / 状态 | 证据 |
|---|---|---|
| 当前分支 | `feat/phase0-eval-baseline`，比 `origin/main` **领先 17 个提交，均未推送** | `git rev-list --left-right --count origin/main...HEAD` → `0 17` |
| 未提交改动 | 56 个已跟踪文件修改（+2053/−306）+ 约 110 个未跟踪文件/目录（M1–M12 主体） | `git status --porcelain` |
| 仓库根目录误放二进制 | `./harness`（16MB Mach-O），`.gitignore` 只忽略了 `bin/` | `file harness` |
| Go 代码 | 521 文件 / 约 12.5 万行（不含评测夹具） | `find … \| xargs cat \| wc -l` |
| 测试函数 | 1465 个 | `grep -rho 'func Test'` |
| 顶层包 | 57 个 | `ls -d */` |
| 外部依赖 | 0 | `go.mod` |
| 构建 / vet | 通过 | `go build ./... && go vet ./...` |
| 全量测试 | 见 §1.1 | `go test ./...` |
| 模型相关验证 | **全部未验证**（本机无 provider key） | verification-status §二 |

### 1.1 本轮全量测试结果

2026-12-02 在当前工作区（含未提交改动）执行 `go test ./...`：过滤掉 `ok` 与 `no test files` 后**没有任何输出**，即全部包通过。
注意：这只证明「已提交 + 未提交」合在一起是绿的，**不代表 17 个已提交的提交单独是绿的**（R0-1 要单独验证），也没有跑 `-race`。

### 1.2 已发现的文档自相矛盾（R0-4 负责修）

- `verification-status.md` §三写「A2A 协议、角色化多 agent 团队：明确未做」，但 `roadmap-v2.md` M11 与 `ecosystem.md` 写的是 A2A 最小子集 + `message/stream` + 按步切 profile **已做**。
- `roadmap-v2.md` M7 勾选了「接入 serve / 接入 eval」，但同节证据行仍写「HTTP/eval 接入未做」。
- `roadmap-v2.md` §1 基线表、§1.2 阶段表仍是「P3/P4 未开始」，与文首「M1–M12 全部落地」冲突。

---

## 2. 协作协议（开发 agent ↔ 审阅者）

### 2.1 改动分级（沿用所有者全局规则）

| 类别 | 范围 | 做法 |
|---|---|---|
| **A 随手改** | 错别字、注释、文档措辞、与当前卡相关且不改变其他行为的小修 | 搭当前分支的车，不单开 PR，不单独等 CI；本地跑 lint+vet+相关测试 |
| **B 独立改动** | 新功能、跨包改动、影响已有行为的修复、重构 | 单独分支 + PR + CI 全绿 |
| **一律按 B** | `.github/workflows/*`、`go.mod`/`go.sum`、构建配置、鉴权/密钥/权限/沙箱/出网、会话/配置/审计/RPC 的数据格式 | 哪怕只改一行 |

### 2.2 分支与提交

- 分支名：`<type>/<卡号小写>-<短描述>`，如 `feat/r2-1-serve-session-resume`、`chore/r0-1-land-p0-p2`。
- 提交信息：Conventional Commits（与现有历史一致：`feat(scope): …`、`fix(…)`、`docs(…)`），正文说「为什么」。
- 一个 PR 只做一张卡；PR 超过约 1500 行有效改动（不含夹具/生成物）先拆。

### 2.3 PR 描述模板（审阅者按这个查）

```markdown
## 卡号与背景
R?-? —— 一句话说清为什么要做

## 变更
- 包/文件级要点（新增 / 修改 / 删除）

## 验证证据（本轮真实执行，贴命令和关键输出）
- go build ./... && go vet ./...
- go test ./<相关包>/... -count=1
- go test ./...（或说明为何只跑子集）
- gofmt -l .（排除 /evals/*/workspace/）
- 手工 smoke：命令 + 输出片段

## 未验证 / 需要外部环境
- 逐条列出，并同步更新 docs/verification-status.md

## 兼容性与风险
- 配置 / 会话 / RPC / 审计格式是否变化？旧数据怎么办？

## 回滚
- revert 本 PR 即可 / 需要额外步骤：…
```

### 2.4 审阅者会看什么（开发 agent 提交前自查）

1. 验收命令真的跑了吗？输出与 PR 描述一致吗？（审阅者会抽查重跑）
2. 失败路径有测试吗？（权限拒绝、超时、取消、坏输入、外部命令缺失）
3. 有没有引入外部依赖、全局状态、未受控的 goroutine？`-race` 过吗？
4. 安全默认值是否 fail-closed（审批、出网、密钥、插件信任）？
5. 文档：对应 `docs/*.md` 更新了吗？`verification-status.md` 同步了吗？README 需要动吗？
6. 有没有把「未验证」写成「已完成」？

### 2.5 审阅结论的三种状态

- **通过** → 审阅者告诉所有者「可合并」，由所有者合并。
- **需修改** → 审阅者在 PR 上留具体意见，开发 agent 在同一分支追加提交（不 force push）。
- **退回** → 方向不对或范围失控，关 PR 重做；审阅者说明理由。

---

## 3. 阶段总览

```text
R0 收口入库（阻塞一切） ──> R1 真实环境实证 ──┐
                         └─> R2 已知缺口补齐 ──┼─> R4 演进方向（🔒需拍板）
                         └─> R3 可维护性     ──┘
```

| 阶段 | 目标 | 预估 | 能否离线完成 |
|---|---|---|---|
| R0 | 把 M1–M12 拆成可审的 PR 合进 main，修文档矛盾 | 2–3 天 | ✅ |
| R1 | 用真实 key / runner / 主机把「未验证」变成数字 | 1 周（视资源） | ❌ 需所有者提供资源 |
| R2 | 补 v2 里明确标注「未做」但值得做的缺口 | 2 周 | ✅ |
| R3 | 降低维护成本：README 拆分、发布流程、配置迁移、包边界 | 1 周 | ✅ |
| R4 | 新能力方向，先出设计文档再动手 | 持续 | 视项目 |

---

## 4. R0 收口入库（最高优先级）

### R0-1 推送并合入 P0–P2 的 17 个本地提交　[B · M]

- **背景**：`a114b7a`…`34d6c9a` 共 17 个提交只在本地，`origin/main` 停在 `a39e8cb`。
- **做法**：
  1. 先把工作区未提交改动 `git stash -u`（或另存补丁到 scratch），确保只推已提交内容。
  2. 在已提交的 HEAD 上跑 `go build ./... && go vet ./... && go test ./...`，确认这 17 个提交**自身**是绿的（未提交改动可能修过其中的问题，要单独验证）。
  3. 若绿：按主题拆成 2–3 个 PR（建议 P0 评测基线 / P1 成功率内核 / P2 通用能力），用 `git branch` 在对应提交上建分支依次 PR（后一个基于前一个）。若某段单独不绿：只在新分支上追加修复提交，**不改写历史**。
- **不做**：不合并未提交的 M1–M12。
- **验收**：PR 的 CI（build ubuntu+macos、race、gofmt）全绿；`git log origin/main` 含这 17 个提交。

### R0-2 M1–M12 拆分提交与 PR　[B · L]

- **背景**：约 110 个未跟踪文件 + 56 个修改文件跨 12 个里程碑，不可能一次审完。
- **拆分建议**（按依赖顺序，每个一个 PR，后一个基于前一个分支）：

| PR | 内容 | 主要路径 |
|---|---|---|
| 1 | M1 环境探测 | `envprobe/`、`config/environment.go`、`runtime/environment.go`、`cmd/harness/env_cli.go`、doctor 接入、`docs/environment.md` |
| 2 | M2+M3 声明式工具 + 脚手架 + 自编写 | `toolspec/`、`toolsmith/`、`toolforge/`、`runtime/declarative_tools.go`、`cmd/harness/{tool,plugin}_cli.go`、`plugin_templates.go`、`tools/toolforge_prompt.go` |
| 3 | M4+M12 执行器（ssh/能力矩阵/ShellFor）+ 可移植性 + bench | `executor/{ssh,capabilities,shell}.go`、`scripts/`、`tools/scale_test.go`、`docs/{ssh-executor,portability,bench-baseline}.md` |
| 4 | M8+M9 可观测/审计/密钥/出网/供应链 | `audit/`、`secret/`、`egress/`、`traceview/`、`telemetry/genai.go`、`plugins/{sbom,supply}.go`、`config/{audit,egress}.go`、`runtime/{audit,egress}.go` |
| 5 | M5+M6+M7 serve / mcp-serve / workflow（含 A2A） | `serve/`、`mcp/server.go`、`workflow/`、`cmd/harness/{serve,mcp,workflow}_*.go`、`examples/workflows/` |
| 6 | M10+M11 评测矩阵/门/榜单/pack 任务/skill 草案/pack 索引 + CI `eval-gate`/`bench` job | `eval/{matrix,board}.go`、`evals/*`、`packs/*/evals/*`、`skilldraft/`、`pack/index.go`、`.github/workflows/ci.yml`、`docs/eval-baseline.*` |

- **做法**：每个 PR 只 `git add` 自己的路径；对同时被多个里程碑修改的文件（如 `runtime/runtime.go`、`cmd/harness/main.go`、`config/config.go`、`README.md`），用 `git add -p` 按块分配到对应 PR。**每个 PR 单独 checkout 后必须能 `go build ./... && go test ./...` 通过**——拆不开就合并相邻 PR，并在 PR 描述里说明。
- **风险**：拆分时漏文件导致中间 PR 编译失败。对策：每个 PR 建好后在干净 worktree（`git worktree add`）里跑一遍全量测试。
- **验收**：6 个（或合并后更少）PR 全部 CI 绿；最后一个合入后 `git status` 干净（除 `bin/`）。

### R0-3 仓库卫生　[A，搭 R0-2 的第 1 个 PR]

- 删除根目录 `./harness` 二进制（确认是 `go build ./cmd/harness` 的产物后删），`.gitignore` 加 `/harness`。
- **验收**：`git status` 不再出现 `harness`；`go build -o bin/harness ./cmd/harness` 仍可用。

### R0-4 文档一致性修正　[A，搭 R0-2 的最后一个 PR]

- 修 §1.2 列出的三处矛盾；`roadmap-v2.md` 文首加一行「后续计划见 roadmap-v3.md」。
- `verification-status.md` 增加「最后核对日期」与「核对命令」，并把 v2 各里程碑「未做」项汇总成表，与本文 R2 卡号一一对应。
- **验收**：`grep -n 'A2A' docs/verification-status.md docs/roadmap-v2.md docs/ecosystem.md` 结论一致。

---

## 5. R1 真实环境实证（🔒需所有者提供资源）

> 开发 agent 不能自己申请账号或密钥。每张卡开工前先问所有者资源是否就绪；没就绪就跳过、在 verification-status 里保持「未验证」。

### R1-1 首次真实 CI 运行　[B · S]

- R0 的 PR 本身就会触发 CI。重点确认 `eval-gate`（需仓库变量 `HARNESS_EVAL_GATE=true`）与 `bench` job 在真实 runner 上的表现，把结果写进 verification-status。
- **加 Windows runner**：`build` 矩阵增加 `windows-latest`（先 `continue-on-error: true`，跑出问题清单后再决定是否转为必过）。这是把 M12「Windows 未验证」变成证据的最便宜途径。
- **验收**：CI 页面链接 + 每个 job 的结论贴进 PR；Windows 失败项逐条列成后续 issue。

### R1-2 模型套件真实基线　[B · M · 需 provider key]

- 按 [eval-baseline.md](eval-baseline.md) 的命令跑 `evals/*-core`、5 个 pack 套件、`evals/safety`。
- 每个套件至少跑 3 次取中位数（报告方差）；把结果合进 `docs/eval-baseline.json`，CI 门从此有真实基线。
- **注意**：key 只能通过环境变量或 `secret://` 引入，不写入任何文件、日志或 PR。
- **验收**：`harness eval matrix … -baseline docs/eval-baseline.json -gate` 退出码 0；`eval board` 生成一张榜单附在 PR。

### R1-3 Docker / SSH 执行器对照测试　[B · M]

- 实现 `HARNESS_SSH_TEST_HOST`、`HARNESS_DOCKER_TEST_IMAGE` 环境变量控制的对照测试（未设置即 skip），覆盖：同步、命令执行、路径包含、取消、大文件。
- **验收**：本机有 Docker 时跑通并贴输出；SSH 视所有者是否提供主机。

### R1-4 OTel collector 与钥匙串实测　[S，可选]

- 用本地 `otel-collector`（容器）接收一次运行的 trace，截图/导出确认 `gen_ai.*` 属性落库；macOS 钥匙串建一条测试条目验证 `secret://keychain`。

---

## 6. R2 已知缺口补齐（可离线）

> 来源：v2 各里程碑「未做」与 verification-status §三。按价值排序；每张卡独立 PR。

| 卡号 | 标题 | 级别 | 要点 | 验收 |
|---|---|---|---|---|
| R2-1 | serve 恢复已有会话 `POST /v1/sessions/{id}/runs` | B·M | 复用 CLI `-session` 的载入路径；会话被其他运行占用返回 409；OpenAPI 与 UI 同步 | `go test ./serve/ -run Session`；curl smoke：起运行→结束→续跑同一会话，事件里能看到前文 |
| R2-2 | 出网策略覆盖 MCP（HTTP 传输）与插件子进程 | B·M（安全） | MCP HTTP 客户端拨号前走同一 `egress.Policy`；插件子进程通过代理环境变量或沙箱网络策略约束，做不到的平台在 doctor 里如实标注 | 测试断言被拒域名零命中；doctor 输出含覆盖范围 |
| R2-3 | 审计日志轮转 | B·M（数据格式） | 按大小轮转，新文件首条记录携带上一文件末条哈希，`audit verify` 能跨文件验链 | 跨 3 个文件验链通过；篡改中间文件报 `broken_at` |
| R2-4 | mcp-serve 补 `resources`/`prompts` 与 `list_changed` | B·M | resources 暴露工作区只读文件（受同一路径包含规则）；prompts 暴露 skills | 自带客户端端到端测试 |
| R2-5 | SSH 执行器连接复用与远端进程清理 | B·M | 默认开 `ControlMaster=auto` + 会话级 `ControlPath`；取消时远端 `kill` 进程组 | 假 ssh 测试断言参数；R1-3 真机复测 |
| R2-6 | `ask_harness`（mcp-serve）按调用超时 | B·S | 参数 `timeout_seconds`，上限受 `-timeout` 约束 | 单测 |
| R2-7 | serve 运行与工作流的持久化恢复 | B·M | 服务重启后列表仍可见历史运行（只读），未完成的标记 `interrupted` | 重启测试 |
| R2-8 | 插件加载并行化 | B·L 🔒需拍板 | 需改 `ext.Extension` 接口（scope 栈）；先出设计说明（兼容方案 / 收益测量），所有者同意后再做 | 设计文档 + 启动耗时对比 |

---

## 7. R3 可维护性与发布

| 卡号 | 标题 | 级别 | 要点 | 验收 |
|---|---|---|---|---|
| R3-1 | README 瘦身 | A/B·M | 现 2679 行。保留：一句话定位、安装、5 分钟上手、架构图、文档索引（≤300 行）；其余内容迁到 `docs/` 对应文件，不删信息 | README ≤300 行；`docs/` 内链全部可达（写个小脚本检查相对链接） |
| R3-2 | 文档索引与链接检查 | B·S | `docs/README.md` 按「使用 / 扩展 / 运维 / 安全 / 评测」分组；CI 加离线相对链接检查脚本（`scripts/checklinks.sh`，纯 shell/Go，无外部依赖） | CI 新 step 绿 |
| R3-3 | 发布流程 | B·M | `scripts/release.sh`：多平台交叉编译（darwin/linux/windows × amd64/arm64）、sha256sum、版本号通过 `-ldflags -X` 注入（`-version` 开关已存在，需确认它读取的变量可被注入）；CI 在 `v*` tag 上产出 artifact（不自动发 GitHub Release，发布由所有者手动） | 本地脚本产出 6 个二进制 + 校验文件；`harness -version` 显示注入版本 |
| R3-4 | CHANGELOG 与版本策略 | A·S | `CHANGELOG.md` 按 Keep a Changelog；首个版本建议 `v0.3.0`（🔒版本号所有者定） | — |
| R3-5 | 配置与会话格式版本化 | B·M（数据格式） | 配置文件加 `version` 字段；加载时识别旧格式并迁移（只读迁移，不覆写原文件除非 `harness config migrate`） | 旧格式夹具测试 |
| R3-6 | 包边界审视 | B·M（只出报告） | 57 个顶层包：画依赖图（`go list -deps`），找出循环风险、只被一处使用的小包、`runtime/` 与 `cmd/harness/` 的过胖文件；**只输出 `docs/architecture-review.md` 建议**，不在本卡重构 | 报告 + 审阅者确认后另开重构卡 |
| R3-7 | 覆盖率基线 | B·S | CI 产出 `go test -coverprofile` 并上传 artifact，不设门；`docs/` 记录各包覆盖率，低于 50% 的核心包列入后续卡 | artifact 存在 |

---

## 8. R4 演进方向（🔒需拍板：先设计文档，后实现）

> 每项先交一份 `docs/design/<名字>.md`（问题、方案对比、推荐、对零依赖/安全的影响、验收方式），审阅者审 + 所有者拍板后才写代码。

| 方向 | 价值 | 主要难点 | 建议优先级 |
|---|---|---|---|
| **自我改进闭环**：eval 失败轨迹 → `skill draft` → 人工审 → 回归 eval 对比 | 把「度量闭环」真正转起来，最贴合项目定位 | 依赖 R1-2 的真实基线；草案质量评估 | ⭐ 高（R1-2 之后） |
| 工作流迭代语义（循环 / map-reduce） | 补上 v2 被替代掉的 map-reduce 模板 | 与 DAG 持久化/恢复语义的兼容 | 中 |
| 常驻角色 agent 池 + A2A 推送 | 多 agent 协作 | 协议面大、资源管理复杂 | 低 |
| pack 远程分发（签名索引 + 安装） | 生态 | 信任模型复用插件签名；需托管位置 | 中 |
| serve 多用户（多 token、按 token 的权限/配额） | 团队使用 | 与「单进程单用户、网关负责」的既有取舍冲突 | 低，除非有明确需求 |
| Web UI 增强（会话树、trace 内嵌查看） | 可用性 | 防止拖成前端项目：仍保持单文件内嵌、零构建 | 中 |

---

## 8.5 R5 补审修复（2026-12-03 审阅发现，优先级高于 R4）

> 来源：对已合入 PR #14 #19 #28 #34 #37 #38 #40 的补审。三个问题都已在审阅时用临时测试复现（测试未提交）。
> 每张卡一个分支、一个 PR；**PR 必须包含「修复前失败、修复后通过」的回归测试**，并在描述里贴出修复前后两次运行的输出。
> 三张卡互不依赖，可以并行；建议顺序 R5-1 → R5-2 → R5-3。

### R5-1 本地运行时，工作区外的 skill 文件读不到　[B · M · 安全相关]

- **引入**：#38（`runtime/runtime.go` 的 `toolRoot := toolRootFor(exec, workdir)`）。
- **现象**：skill 采用渐进披露：系统提示只放 skill 的 `<location>`，模型用 `read` 工具去读 `SKILL.md`（`skills/prompt.go:34`）。#38 之后本地运行的 read/write/edit 都锁在工作区内，而 skill 目录大多在工作区外（`skills/dirs.go`：`~/.harness/skills`、`~/.agents/skills`、工作区上级目录的 `.agents/skills`、profile/pack 指定的目录）。读取被拒绝，报错 `path … is outside the delegated workspace …`。
- **复现**：在 `tools` 包里以本地执行器的 `Workspace()` 为根，对另一个临时目录下的 `.harness/skills/demo/SKILL.md` 调 `ResolveToolPath`，返回上述错误。
- **影响**：本地运行时全局 skill 和 pack skill 实际全部失效，模型能看到 skill 的名字却读不到内容。
- **修法要求**：
  1. 给 **read 工具**（只有 read；必要时加上 `document` 这类只读工具）增加一组「额外只读根目录」，取值为本次运行**实际加载的 skill 目录**（含 pack 的 skill 目录），由 `runtime` 在 `loadSkills` 之后传入。不要放开整个 `$HOME`。
  2. write / edit / process 的约束**保持不变**：写这些目录必须仍被拒绝。
  3. 额外根目录同样走 `resolveWorkspacePath` 的符号链接安全规则（解析真实路径后再判断包含关系），防止 skill 目录里的符号链接指向别处。
  4. 远程执行器（docker/ssh）上 skill 文件在宿主机、不在远端：说清楚现在怎么处理（宿主机读，还是维持现状并写进文档），不能悄悄改行为。
- **必须有的测试**：
  - 本地运行：read 工作区外已加载 skill 目录里的 `SKILL.md` → 成功；读同一目录下引用的相对文件（如 `references/x.md`）→ 成功。
  - write/edit 同一路径 → 拒绝。
  - read 未加载的、工作区外的其他路径 → 仍然拒绝（#38 的保护不能退化）。
  - skill 目录里指向工作区和 skill 目录之外的符号链接 → 拒绝。
- **文档**：`docs/security.md`（或描述工具路径约束的那篇）写明「工作区可读写 + 已加载的 skill 目录只读」；同步 `verification-status.md`。
- **顺带说明（不在本卡修）**：bash 工具依然能写到工作区外（如 `echo > /tmp/x`），#38 只约束了文件工具。在 PR 的「风险」一节如实写明；真正的边界靠 OS 沙箱，不在本卡扩大范围。
- **验收**：`go test ./tools/ ./runtime/ ./skills/ -count=1`；`go test ./...`；手工：在 `~/.harness/skills` 放一个 demo skill，跑 `harness -print` 并让模型「按 demo skill 做」，`--mode json` 轨迹里 read 成功（没有 key 就用回放/假 provider 断言 read 工具结果，并注明）。

### R5-2 删掉最早的审计日志文件，`audit verify` 仍报「有效」　[B · M · 安全 + 数据格式]

- **引入**：#14（`audit/audit.go` 的 `inspectLog`：只要第一个保留文件的序号不是 1 号，就认定是正常清理，`Pruned=true` 且 `Valid=true`）。
- **现象**：`Verify` 不知道配置的 `KeepFiles`，也没有任何清理留痕，所以「按保留数量清理」和「攻击者删掉历史」无法区分。
- **复现**：`OpenWithOptions(path, Options{MaxFileBytes: 400})`（KeepFiles=0，即全部保留），写 12 条产生 11 个轮转文件；删掉 `audit.000001.jsonl` 后 `Verify` 返回 `valid=true pruned=true first_seq=2`。
- **影响**：轮转之前，删掉开头的记录会因为序号不从 1 开始而被发现；现在删掉任意数量的最旧历史都不会被发现，哈希链防篡改被削弱。
- **修法要求**（推荐方案；如有更好方案，先在 PR 里说明理由）：
  1. `pruneFiles` 删除文件**之前**，在同一把跨进程锁内向链里追加一条 `kind: "audit"`、`action: "prune"` 的记录，`detail` 写明被删文件的序号范围、被删部分最后一条的 `seq` 和 `hash`（即保留部分第一条的 `prev`）。
  2. `inspectLog`：保留部分的第一条 `seq > 1` 时，必须能在链中找到一条 prune 记录，其声明的「最后 seq/hash」与第一条的 `seq-1`/`prev` 一致，才判 `Pruned=true, Valid=true`；找不到就判断链，`Problem` 写「历史缺失且没有清理记录」。
  3. 旧日志兼容：本 PR 之前已经轮转并清理过的日志没有 prune 记录。给出明确处理（例如 `audit verify -allow-legacy-prune` 显式放行，默认判失败），并写进文档；不能为了兼容让默认校验放松。
  4. 链格式变化（新增 action）属于数据格式改动：`docs/observability.md`（或审计文档）里写明，`CHANGELOG.md` 记一笔。
- **必须有的测试**：
  - KeepFiles=0 时删最旧文件 → `Valid=false`。
  - KeepFiles=N 正常清理 → `Valid=true, Pruned=true`，链里有 prune 记录。
  - 正常清理后再多删一个文件 → `Valid=false`。
  - 伪造 prune 记录（改 detail 而不重算 hash）→ 被哈希校验识破。
  - 多进程并发写 + 轮转 + 清理（复用 `concurrent_test.go` 的方式）→ 链仍然有效，`-race` 通过。
- **验收**：`go test ./audit/ -count=1`、`go test -race ./audit/`、`go test ./...`；手工：`HOME=<tmp>` 下配小的 `max_file_bytes` 跑几次生成轮转，删文件后 `harness audit verify` 返回非 0 并指出位置。

### R5-3 旧格式（v1）会话续写一次后无法再加载　[B · S · 数据格式 · 历史遗留]

- **引入**：不是 #28 引入，从初始提交 `0c24d99` 起就存在；#28 删掉了「v1 会在下次追加时重写」这句注释，但实际上从来没实现过（`session/session.go` 里设置了 `s.legacy = true`，但没有任何地方读取它）。
- **现象**：v1 会话（`{"kind":"meta"…}` / `{"kind":"message"…}`）加载时会在内存里转成树，但 `Append` 直接把新格式的条目追加到旧文件末尾；再次加载时报 `line N: entry before header`，整个会话打不开。
- **复现**：写一个两行的 v1 文件 → `Load` → `Append` 一条 assistant 消息 → 再次 `Load` 返回上述错误。
- **修法要求**：
  1. 在 `Load` 完成 v1→树的迁移后（或在第一次追加前，二选一，在 PR 里说明理由），把整份会话按树格式写到同目录临时文件，`fsync` 后 `rename` 覆盖原文件，再以追加模式打开。
  2. 覆盖前保留原文件备份（如 `<id>.jsonl.v1.bak`），与 `config migrate` 的做法保持一致。
  3. 迁移失败时不能留下半写的文件；这时会话以只读方式加载，追加时报明确的错误。
- **必须有的测试**：v1 文件 `Load → Append → Load` 成功且消息完整、顺序正确；带 v1 header（`version: 1`）的文件同样适用；迁移中途写失败（如目录只读）→ 原文件保持不变。
- **验收**：`go test ./session/ -count=1`、`go test ./...`。

### R5 第二轮补审（2026-12-03，审 #43 #44 #45）

> 结论：R5-1、R5-2 的原始复现在修复后均不再出现；R5-3 只修好了一部分。新增两张卡，规则同上（回归测试必须「修复前失败、修复后通过」，PR 贴出两次运行的输出）。两张卡互不依赖。

### R5-4 v1 会话的三个写入口没有先迁移　[B · S · 数据格式]

- **引入**：#44（R5-3 的修复不完整）。#44 只在 `Append`、`SetModel`、`SetName`、`SetTodos` 前调用了 `ensureWritable()`；`session/fork.go` 里的 `SetLeaf`、`Compaction`、`AddBranchSummary` 没调用，直接 `writeRecord`。v1 会话加载后 `s.file` 为 nil，写入返回 `invalid argument`。
- **现象**：v1 会话加载后，如果第一个写操作是这三个之一：
  - 调用方拿到 `invalid argument`，看不出原因；
  - 条目在 `writeRecord` 之前已经 `s.tree.Append` 进内存，**内存里的会话树和磁盘不一致**（`SetLeaf` 还已经改了当前叶子）。
- **复现**：两条消息的 v1 文件 → `Load` → 依次调用 `Compaction(...)`、`SetLeaf(第一个条目 ID)`、`AddBranchSummary(...)`，三者都返回 `invalid argument`。用户侧场景：`-session` 续上一个旧会话，先用 `/tree` 切换分支。
- **修法要求**：
  1. 这三个方法在**任何修改内存状态的操作之前**先调用 `ensureWritable()`，失败就原样返回，内存不动。
  2. 检查 `session/` 下是否还有其他直接 `writeRecord` 的入口（含 `fork.go:127` 的 `dst.writeRecord`，确认目标会话是新建的、不受影响），在 PR 里列出排查结果。
  3. 建议把「先 `ensureWritable`，再改内存，最后写盘」收进一个内部辅助函数，让以后新增的写入口不会再漏掉；如果不这么做，在 PR 里说明理由。
- **必须有的测试**：
  - v1 文件 `Load` → 分别以 `SetLeaf` / `Compaction` / `AddBranchSummary` 作为第一个写操作 → 成功；再次 `Load` 成功，且该条目存在、当前叶子正确。
  - 迁移失败（复用 `migrate_atomic_test.go` 的注入方式）时，上述三个方法返回明确的迁移错误，且 `s.tree.Entries()` 的长度与调用前相同。
- **验收**：`go test ./session/ -count=1`、`go test -race ./session/`、`go test ./...`。

### R5-5 子代理看得到 skill 却读不到　[B · S · 历史遗留]

- **引入**：不是 #43 引入，子代理从一开始就这样；#43 只修了主代理。
- **现象**：子代理的系统提示是 `parentCfg.SystemPrompt + subagentPrompt(...)`（`runtime/subagents.go:144`），会继承父代理的 `<available_skills>` 块和 skill 的位置；但 `replaceAgentTools` 给它的是 `tools.NewReadToolAt(workspace)` 和 `tools.NewDocumentTool(childExec, workspace)`（`runtime/subagents.go:285`、`:291`），只能读子代理自己的工作区（共享工作区或独立 worktree）。所以工作区外的 skill，子代理读不到。
- **证据等级**：读代码得出，审阅时**没有**写测试复现。开发 agent 第一步先写一个失败的测试确认；如果实测不成立，在 PR 里贴出证据并关掉本卡。
- **修法要求**：
  1. 把主代理的 skill 只读根目录（`runtime` 里 `skillReadRoots(exec, skills.dirs)` 的结果）传给子代理，read 改用 `NewReadToolWithReadRoots`，document 改用 `NewDocumentToolWithReadRoots`。
  2. 子代理的 write / edit / apply_patch / bash 约束**保持不变**。
  3. 远程执行器下保持与主代理一致（不放开），并沿用 #43 在 `docs/security.md` 里的说明。
  4. 如果认为子代理不该用 skill，就改为在子代理的系统提示里去掉 skill 块，并说明理由——二选一，不能维持「看得到、读不到」的状态。
- **必须有的测试**：子代理（共享工作区与 worktree 两种隔离方式）读工作区外已加载 skill 的 `SKILL.md` → 成功；写同一路径 → 拒绝；读其他工作区外路径 → 拒绝。
- **验收**：`go test ./runtime/ ./tools/ -count=1`、`go test ./...`；`docs/security.md`、`verification-status.md` 同步。

### 不开卡、仅记录（审阅意见，可后续顺手处理）

- ~~profile 只选部分 skill 时，未选中的目录也进入只读范围~~ → 已在 #48（R5-5）中顺手修复。
- 审计清理时，如果 prune 记录已写入、删文件中途失败，之后 `audit verify` 会判断链（宁可误报不漏报），可以接受；`docs/observability.md` 里补一句说明即可。

---

## 8.6 R6 拍板后的离线工作（2026-12-03）

### 所有者决定（2026-12-03，均按设计文档的建议）

| 事项 | 决定 |
|---|---|
| R4 自我改进闭环 | 采用**方案 C 半自动闭环**。四个细节：① 草案写在仓库内 `docs/skill-drafts/<slug>/SKILL.md`；② `target_tasks` 生成时按报告推断（同 pack 内的失败任务），人可改；③ `eval compare` 暂不做跨 profile 对比；④ CLI 不提供「直接安装」开关 |
| R2-8 插件并行加载 | **先测量再决定**：典型配置（3–5 个插件）< 300ms 不做；≥ 800ms 另开卡做方案 C（只并行进程启动）；方案 B（改 `ext.Extension` 接口）在插件 ≥ 8 个常用之前不做 |
| 首个正式版本号 | **`v0.3.0`** |

### 补审发现：Windows 失败清单被严重低估

`docs/verification-status.md` §四 只列了 4 行，并下结论「都是测试夹具对 POSIX 语义的依赖，不是产品逻辑错误」。审阅者拉了 main 最新一次 CI（`8f9a132`，job `build (windows-latest)`）的日志：**106 个用例失败，分布在 24 个包**。而且至少两条是产品问题（R6-6）。`continue-on-error` 让这个 job 显示成绿色，所以一直没人发现。

### R6-1 测量插件加载耗时　[B · S]

- 加一个基准或计时（`go test -bench` 或 `harness doctor` 里输出），分别测 1、3、5、8 个插件（用仓库里现成的示例插件或测试插件）从启动到 `Setup` 全部完成的耗时，macOS 本机跑，至少 5 次取中位数。
- 结果写进 `docs/design/plugin-load-parallel.md` 新增的「§8 测量结果」，并按阈值给结论：< 300ms → R2-8 关闭；300–800ms → 记录、不做；≥ 800ms → 在 PR 里提议方案 C 的卡，**等所有者确认再开工**。
- **验收**：PR 贴出原始数据与中位数；没有改变任何插件加载行为。

### R6-2 版本号收成一处 + `v0.3.0` 发版准备　[B · S · 构建配置]

- 现在 5 处硬编码 `0.1.6`：`cmd/harness/main.go:30`、`llm/llm.go:185`（`UserAgent`）、`telemetrybackend/backend.go:161`、`mcp/server.go:87`、`mcp/client.go:151`。收成**一个**可被 `-ldflags -X` 覆盖的变量（建议新包 `version`，零依赖），其他四处引用它；`scripts/release.sh` 的 ldflags 改指向新变量。
- 加一个测试：除新变量外，仓库里不再出现版本号字面量（排除 `evals/` 夹具、CHANGELOG 和文档）。
- `CHANGELOG.md` 写 `v0.3.0` 一节；`docs/versioning.md` 把「建议 `v0.3.0`，待确认」改为已定，并删掉「五处同改」的模板。
- **打 tag 和发布属于对外动作：PR 合入后停下，由所有者确认再打 `v0.3.0` tag。** 开发 agent 不推送 tag。
- **验收**：`go build -ldflags "-X …=v0.3.0-test"` 后 `harness -version`、UserAgent、MCP 握手里的版本三处一致（贴输出）；`scripts/release.sh` 本地产出至少一个平台的二进制。

### R6-3 R4-PR1：`harness eval compare --per-task`　[B · M]

- 先确认 `eval matrix` 报告（`eval/matrix.go` 的 `MatrixReport`）里有没有逐任务的通过/失败和 `run_id`。缺的话先补**可选**字段（数据格式变更，旧报告必须仍能读）。
- 新命令按设计文档 §4.2 输出 `per_task` 翻转表（fixed / regressed / still_failing / still_passing）和 `summary`；`--gate` 时 `regressed > 0` 退出码 1。
- 旧报告没有逐任务明细时，退化为只比总分，并**明确提示**「缺逐任务数据」，不能静默给出空表。
- 纯计算，不调模型，不需要 key。
- **验收**：两份夹具报告的翻转表与期望一致；旧格式报告能读且有提示；`--gate` 退出码两种情况都有测试。

### R6-4 R4-PR2：`harness skill draft --from-report --failed`　[B · M · 依赖 R6-3]

- 在现有 `skilldraft` 包（`FromTrace`）上加批量入口：读报告，为每个失败任务找到轨迹并生成草案。
- 草案 frontmatter 按设计文档 §4.1 带 `generated_from`（pack、task、run_id、report、generated_at）和 `target_tasks`（按同 pack 失败任务推断）。
- 默认输出到 `docs/skill-drafts/<slug>/SKILL.md`；**拒绝**写入任何 skill 安装目录（`~/.harness/skills`、`.agents/skills`、pack 的 `skills/` 等），测试断言这一点。
- 报告里某任务缺 `run_id` 或轨迹 → 该任务不生成，报错写明缺什么；其余任务照常生成。
- 草案正文过 redactor（轨迹可能含密钥），测试里放一个假密钥断言被替换。
- **验收**：3 个失败任务生成 3 份草案；缺 run_id 的拒绝；装目录写入被拒；假密钥被替换。

### R6-5 R4-PR3：文档与目录约定　[A 类可搭 R6-4；单独做也可]

- `docs/skill-drafts/README.md` 说明目录用途和「人工审 → 手动搬到 skills 目录」的流程；`docs/self-authoring.md` 补闭环用法；设计文档状态改为「已实施（R6-3 ~ R6-5）」。
- `docs/verification-status.md` 写明「需要真实 key 的闭环实验尚未跑（依赖 R1-2）」。
- **验收**：`bash scripts/checklinks.sh` 通过。

### R6-6 Windows 上的两个产品问题　[B · M · 先写失败测试]

审阅者从 CI 日志读到，未在 Windows 本机复现。两个问题互不依赖，可以拆成两个 PR。

1. **审计日志并发轮转失败**：`TestRotationWithConcurrentLoggersKeepsTheChain`、`TestConcurrentRotationAndPruneKeepsTheChain` 报 `rename …audit.jsonl …audit.000001.jsonl: The process cannot access the file because it is being used by another process.` `audit/audit.go` 轮转时只关了**自己**的句柄（约 553 行）就 `os.Rename`（约 568 行），但另一个进程或另一个 logger 还开着同一文件。POSIX 允许重命名打开中的文件，Windows 不允许。后果：Windows 上多个 harness 进程共享审计日志时，到了轮转点**写审计失败**。R2-3 的跨进程锁在 Windows 上没有兑现。
   - 方向（开发自选，PR 里说明取舍）：轮转改成「复制 + 截断」；或者每次写都在锁内重新打开文件、写完即关（不长期持有句柄）；或者 Windows 上打开文件时带 `FILE_SHARE_DELETE`（需要 `syscall`，仍零依赖）。
   - 验收：上面两个测试在 Windows job 里通过；macOS/Linux 不回归；审计链校验仍通过。
2. **会话 ID 撞车**：`TestForkCreatesIndependentSession` 报 `fork: open …\20261203-115742.124821200.jsonl: The file exists.` 会话 ID 是 `time.Now().UTC().Format("20060102-150405.000000000")`（`session/session.go:104`、`session/fork.go:67`）。Windows 时钟精度低，同一时刻创建两个会话就生成同一个 ID，`O_EXCL` 打开失败。后果：Windows 上新建会话后立刻分叉（或并发创建子代理会话）**直接报错**。macOS/Linux 理论上也可能撞，只是概率低。
   - 方向：ID 生成收成一个函数，在时间戳后加随机后缀，或者 `O_EXCL` 冲突时递增重试。注意 ID 格式会出现在会话列表与排序里，新格式必须保持按时间排序，旧 ID 仍能加载（数据格式 → B 类）。
   - 验收：连续快速创建 1000 个会话无冲突的测试；旧 ID 格式的会话能加载；Windows job 中该测试通过。

### R6-7 Windows 失败清单如实记录 + 测试夹具清零　[B · L · 按包拆 PR]

- **第一步（A 类，先做）**：把 `docs/verification-status.md` §四 的 Windows 清单按 CI 日志如实重写：失败总数、按包列出、每条归类为「产品问题 / 测试夹具 / 平台不支持（应 skip）」，并删掉「都不是产品逻辑错误」的结论。
- 从日志看到的主要类别（供参考，以实际为准）：
  - POSIX 权限位断言（`mode = 666, want 0600`，例如 `TestFileExporterCreatesAPrivateFile`、`TestLocalFilesAndStat`）。**注意这背后有个产品层面的事实**：Windows 上「私有文件」并不私有，需要在 `docs/security.md` 写明，或者改用 ACL。在 PR 里提出，由所有者决定。
  - 测试用 `HOME` 隔离家目录，Windows 读的是 `USERPROFILE`（例如 `TestSubagentReadsLoadedSkillOutsideItsWorkspace` 报 `the parent loaded no skill`）。
  - 假可执行文件是 shell 脚本（`pdftotext`、`ssh`、`decoder`），Windows 找不到。
  - `/tmp` 与 `C:\…` 路径断言、Docker/SSH 在 Windows runner 上不可用（应 skip 而不是失败）。
  - `TestLegacyMigrationFailureKeepsTheFile`：失败注入方式在 Windows 上不生效，迁移意外成功。要么换注入方式（例如 `renameFile` 变量），要么确认后 skip。
- 按包或按类别拆 PR，每个 PR 贴出 Windows job 中相关包的前后对比。
- **完成标志**：Windows job 的 `go test ./...` 全绿后，在单独的 PR 里去掉 `continue-on-error`（CI 文件 → B 类，须所有者确认）。

### 顺手改（A 类，搭任意相关 PR）

- `TestPluginNewGoBuilds` 在 `-race` 全量并行时会超过 10s 握手预算（单跑 5.5s 能过）。给它放宽预算或标成非并行。
- `docs/observability.md` 补一句：prune 记录已写入、删文件中途失败时，`audit verify` 会报链断开（宁可误报不漏报）。

---

## 9. 推荐执行顺序

1. **R0-1 → R0-2（6 个 PR 串行）→ R0-3/R0-4 搭车**　← 现在就做
2. 并行：**R1-1**（随 R0 的 PR 自然发生）+ **R2-1、R2-2**（价值最高的两个缺口）
3. **R3-1、R3-2、R3-3**（发布前的门面）
4. 所有者提供 key 后：**R1-2** → R4「自我改进闭环」设计文档
5. 其余 R2 / R3 按审阅意见排
6. **（2026-12-03 起最优先）R5-1 → R5-2 → R5-3**：补审发现的问题，先于 R4 的任何实现
7. **（第二轮补审后）R5-4 → R5-5**：R5-4 会让用户直接遇到报错，先做
8. **（2026-12-03 拍板后）R6**：两条线可以并行——
   - 线 A（R4 闭环）：R6-3 → R6-4 → R6-5
   - 线 B（Windows）：R6-7 第一步（重写清单）→ R6-6 → R6-7 其余
   - R6-1、R6-2 独立，任何时候都能做；R6-2 合入后由所有者决定何时打 `v0.3.0` tag

每完成一张卡，在本文对应行前加 ✅ 和 PR 链接（A 类改动，搭该 PR 一起提交）。

---

## 10. 完成定义（v3）

- [ ] main 上包含 M1–M12 全部代码，工作区干净，CI（含 Windows 观察 job）有真实运行记录
- [ ] verification-status 中「需要外部环境」一节，至少 CI / Windows / 模型基线三项转为已验证或有明确失败清单
- [ ] R2-1 ~ R2-4 合入
- [ ] README ≤300 行、文档链接检查进 CI、发布脚本可产出多平台二进制
- [ ] R4 至少一项完成设计评审
