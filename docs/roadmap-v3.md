# auto-harness 后续开发计划 v3（收口 → 实证 → 补缺 → 演进）

> 版本：v3.0　日期：2026-12-02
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
| R2-8 | 📄 设计文档 | #17 | `docs/design/plugin-load-parallel.md`，待拍板 |
| R3-1 | ✅ 已合入 | #26 | README 2679 → 277 行，内容迁入 docs/，核对脚本证明未丢 |
| R3-2 | ✅ 已合入 | #20 | `scripts/checklinks.sh` + `docs/README.md` 索引 |
| R3-3 | ✅ 已合入 | #15 | 六平台发布脚本 + tag artifact job；顺带修好 Windows 构建（tui） |
| R3-4 | ✅ 已合入 | #22 | `CHANGELOG.md` + `docs/versioning.md`，首版号待定 |
| R3-5 | ✅ 已合入 | #28 | 配置/会话版本化，只读迁移 + `harness config migrate` |
| R3-6 | ✅ 已合入 | #21 | `docs/architecture-review.md`（只出报告） |
| R3-7 | ✅ 已合入 | #27 | 覆盖率基线 71.1%，不设门 |
| R4 | 📄 设计文档 | #16 | `docs/design/self-improvement-loop.md`，待拍板 |
| （额外） | ✅ 已合入 | #31 | 插件握手预算可调，修 `go test ./...` 的本地必红 |

**未完成的原因只有一类**：需要所有者提供资源（provider key、Docker/SSH 主机、collector）。其余全部落地。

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

## 9. 推荐执行顺序

1. **R0-1 → R0-2（6 个 PR 串行）→ R0-3/R0-4 搭车**　← 现在就做
2. 并行：**R1-1**（随 R0 的 PR 自然发生）+ **R2-1、R2-2**（价值最高的两个缺口）
3. **R3-1、R3-2、R3-3**（发布前的门面）
4. 所有者提供 key 后：**R1-2** → R4「自我改进闭环」设计文档
5. 其余 R2 / R3 按审阅意见排

每完成一张卡，在本文对应行前加 ✅ 和 PR 链接（A 类改动，搭该 PR 一起提交）。

---

## 10. 完成定义（v3）

- [ ] main 上包含 M1–M12 全部代码，工作区干净，CI（含 Windows 观察 job）有真实运行记录
- [ ] verification-status 中「需要外部环境」一节，至少 CI / Windows / 模型基线三项转为已验证或有明确失败清单
- [ ] R2-1 ~ R2-4 合入
- [ ] README ≤300 行、文档链接检查进 CI、发布脚本可产出多平台二进制
- [ ] R4 至少一项完成设计评审
