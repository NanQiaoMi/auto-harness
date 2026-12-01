# roadmap-v3 执行计划（多智能体协同版）

> 配套文档：[roadmap-v3.md](roadmap-v3.md)（任务来源）、[verification-status.md](verification-status.md)（验证台账）
> 制定日期：2026-12-02　执行者：总控 agent（lead）+ 开发 agent 团队
> 本文是**可执行**版本：把 roadmap-v3 的 24 张卡拆成 4 个波次，写清依赖、隔离方式、每张卡的验收命令与证据要求。

---

## 1. 执行总原则

1. **一次只让一个 agent 写同一个 worktree。** 所有并行开发都在独立 `git worktree` 里进行，共享 `.git` 目录但各有自己的 index 与工作文件，互不覆盖。
2. **git 写操作串行在总控手里。** 分支创建、提交、推送、开 PR、合并全部由 lead 执行；开发 agent 只在自己的 worktree 里改文件、跑命令、写报告。
3. **顺序由依赖决定，不由卡号决定**：R0 不落地 → main 上没有 M1–M12 代码 → R2/R3 无从改起。因此 R0 是硬闸门。
4. **每张卡一份证据**：验收命令必须本轮真跑，输出贴进 PR/报告；跑不了的写「未验证 + 缺什么」。
5. **零外部依赖、不加 `.github/workflows/*` 之外的新基础设施、密钥只走环境变量或 `secret://`。**

---

## 2. 波次划分

```text
Wave 0  R0-1  17 个提交 + P0–P2 文档 + 仓库卫生 + web 代理豁免修复        [串行·lead]
          │
Wave 1  R0-2  M1–M12 按包依赖拆成 5 个堆叠分支（S1…S5），逐级构建+测试    [串行·lead + 脚本]
          │     每个阶段在独立 worktree 里验证，失败就把文件前移（fixpoint）
          ▼
        main 含全部代码 ──┬──> Wave 2a  R2-1…R2-7（7 张卡）  [并行·子 agent]
                          ├──> Wave 2b  R3-1…R3-7（7 张卡）  [并行·子 agent]
                          └──> Wave 3   R1-1 CI 真实运行 / R1-3 Docker·SSH 对照测试
                                          R4 设计文档（自我改进闭环）        [lead]
```

### 2.1 Wave 0：R0-1（已可执行，无需外部资源）

| 步骤 | 内容 | 验收 |
|---|---|---|
| 0.1 | 从 `34d6c9a` 建 `chore/r0-1-land-p0-p2` | 分支比 `origin/main` 领先 17 提交 |
| 0.2 | 追加修复提交：`web/fetch.go` 代理豁免按 `host:port` 匹配（本机有 `HTTP_PROXY` 时 `TestFetchRefusesPrivateAndLoopback` 失败，已复现） | `go test ./web/ -count=1` 绿 |
| 0.3 | 仓库卫生：删除根目录 16MB `harness` 二进制，`.gitignore` 加 `/harness` | `git status` 不再出现 `harness` |
| 0.4 | 补齐 P0–P2 的 15 份孤儿文档（`guard.md`、`verification.md`、`memory.md`…） | 文档与已提交代码对得上 |
| 0.5 | 独立 worktree 跑 `go build/vet/test` 全量 | 无 FAIL |
| 0.6 | 推送 + 开 PR + CI 绿 + 合并 | `git log origin/main` 含 17 提交 |

> 说明：roadmap-v3 原计划把 R0-1 拆成 2–3 个 PR。实际 17 个提交是一条线性历史且彼此依赖（P0→P2 每步都在补全同一套运行时），拆成多个 PR 只换来 3 次重复 CI，不增加可审性；改为**一个 PR + 一个追加修复提交**，在 PR 描述里逐提交列表。

### 2.2 Wave 1：R0-2 五阶段拆分

按**包依赖**而非里程碑编号排序（新包之间只有 `toolforge → toolsmith → toolspec → tools/executor` 一条链，可整段切割；共享文件按被谁 import 归属）：

| 阶段 | 主题 | 主要路径 | 依赖 |
|---|---|---|---|
| S1 | M1 环境探测 | `envprobe/`、`config/environment.go`、`runtime/environment.go`、`cmd/harness/env_cli.go`、`docs/environment.md` | 无 |
| S2 | M2+M3 声明式工具 / 脚手架 / 自编写 + document 工具 | `toolspec/`、`toolsmith/`、`toolforge/`、`runtime/declarative_tools.go`、`cmd/harness/{tool,plugin}_cli.go`、`cmd/harness/plugin_templates.go`、`tools/{document,toolforge_prompt}.go` | S1 |
| S3 | M4+M8+M9+M12 执行器 / 审计 / 密钥 / 出网 / 可观测 / 供应链 / 可移植 / bench | `executor/{ssh,capabilities,shell}.go`、`audit/`、`secret/`、`egress/`、`traceview/`、`telemetry/genai.go`、`plugins/{sbom,supply}.go`、`config/{audit,egress}.go`、`runtime/{audit,egress,runtime}.go`、`scripts/` | S2 |
| S4 | M5+M6+M7 serve / mcp-serve / workflow（含 A2A） | `serve/`、`mcp/server.go`、`workflow/`、`cmd/harness/{serve,mcp,workflow}_*.go`、`examples/workflows/` | S3 |
| S5 | M10+M11 评测矩阵 / 门 / 榜单 / pack 评测任务 / skill 草案 / pack 索引 + CI + README | `eval/{matrix,board}.go`、`evals/*`、`packs/*/evals/*`、`skilldraft/`、`pack/index.go`、`.github/workflows/ci.yml`、`README.md`、`docs/{eval-baseline.*,eval-matrix,ecosystem,roadmap-v2,roadmap-v3*}` | S4 |

拆分算法（脚本 `scripts/split-stages.py`，本地工具，不入库）：

1. 以 `scratch/full-m1m12`（全部改动的一次快照）为源，按上面的路径表给每个文件定初始阶段。
2. 共享文件（`config/config.go`、`runtime/runtime.go`、`cmd/harness/doctor.go`、`verify/detect.go`…）按**新增 import 的最高阶段**归属。
3. `cmd/harness/main.go` 按 hunk 切：`env`→S1，`tool`/`plugin`→S2，`audit`/`trace`/`-plugin-allow-downgrade`→S3，`workflow`/`mcp-serve`/`serve`→S4，`eval`/`skill`→S5。
4. **fixpoint 校验**：逐阶段在干净 worktree 里 `go build ./... && go vet ./... && go test ./...`。哪一阶段失败，就把报错文件从后续阶段前移到该阶段，重跑，直到全绿或某阶段退化为空。
5. 某阶段若必须吞掉后续阶段 60% 以上内容才能编译 → 与相邻阶段合并，并在 PR 描述里写明「拆不开，已合并」。

### 2.3 Wave 2：R2 / R3 并行卡片

每张卡一个 worktree、一个分支、一个子 agent；分支从 **S5 tip**（即将成为 main 的内容）切出，因此不必等 R0 合并完成即可开工。

| 卡 | 分支 | 工作量 | 关键约束 |
|---|---|---|---|
| R2-1 | `feat/r2-1-serve-session-resume` | M | 复用 CLI `-session` 载入路径；占用冲突 409 |
| R2-2 | `feat/r2-2-egress-mcp-plugins` | M | 安全类，fail-closed；平台做不到的在 doctor 如实标注 |
| R2-3 | `feat/r2-3-audit-rotation` | M | 数据格式：跨文件哈希链，`audit verify` 跨文件可验 |
| R2-4 | `feat/r2-4-mcp-resources-prompts` | M | resources 只读、受同一路径包含规则 |
| R2-5 | `feat/r2-5-ssh-connection-reuse` | M | `ControlMaster=auto`；取消时远端进程组 kill |
| R2-6 | `feat/r2-6-ask-harness-timeout` | S | 参数上限受 `-timeout` 约束 |
| R2-7 | `feat/r2-7-serve-run-persistence` | M | 重启后历史运行只读可见，未完成标 `interrupted` |
| R2-8 | 仅设计文档 | L🔒 | 改 `ext.Extension` 接口，先出方案不动代码 |
| R3-1 | `docs/r3-1-readme-slim` | M | README ≤300 行，信息迁到 `docs/`，不删信息 |
| R3-2 | `ci/r3-2-doc-link-check` | S | 纯 shell/Go 相对链接检查，进 CI |
| R3-3 | `ci/r3-3-release-script` | M | 6 个平台产物 + sha256，版本经 `-ldflags -X` 注入 |
| R3-4 | `docs/r3-4-changelog` | S | Keep a Changelog；版本号待所有者定 |
| R3-5 | `feat/r3-5-config-versioning` | M | 数据格式：旧格式只读迁移，不覆写原文件 |
| R3-6 | `docs/r3-6-architecture-review` | M | 只出报告，不重构 |
| R3-7 | `ci/r3-7-coverage-baseline` | S | 产出 artifact，不设门 |

### 2.4 Wave 3：R1 实证 + R4 设计

- **R1-1**：R0 的 PR 天然触发 CI；补一个 `windows-latest` 观察 job（`continue-on-error: true`），把失败项列成清单。
- **R1-2**：需要 provider key，**未就绪**；在 `verification-status.md` 保持「未验证」，等所有者。
- **R1-3**：`HARNESS_SSH_TEST_HOST` / `HARNESS_DOCKER_TEST_IMAGE` 门控的对照测试，未设置即 skip。
- **R1-4**：可选；本机无 collector 时跳过并记录。
- **R4**：`docs/design/self-improvement-loop.md` 设计文档（问题、方案对比、推荐、对零依赖与安全的影响、验收方式），交所有者拍板，不动代码。

---

## 3. 开发 agent 作业协议

每个子 agent 收到的 brief 必须含：

1. **工作目录**：分配给它的 worktree 绝对路径（`git worktree add /tmp/ah-wt-<card> -b <branch> <base>`），只准在该目录内改文件。
2. **禁止**：`git push`、`git checkout` 到别的分支、`git commit`（除非 brief 明确要求）、改 `go.mod`、改不属于本卡的包、动 `scratch/*` 分支。
3. **必做**：先读相关包与文档；实现；`gofmt -l` 干净；`go build ./...`；本包 `go test ./<pkg>/... -count=1`；失败路径测试（超时/取消/坏输入/权限拒绝）。
4. **交付格式**：改动文件清单 + 验收命令与真实输出 + 未验证项 + 风险与回滚。
5. **禁止把「未验证」写成「已完成」。**

## 4. 验收与合并

1. lead 收到子 agent 报告后，在**该 worktree** 重跑验收命令（抽查，不信任转述）。
2. lead 提交、推送、开 PR；PR 描述用 roadmap-v3 §2.3 模板。
3. CI（build ubuntu+macos、race、gofmt）全绿才合并；修复在**同一分支**追加提交，不 force push。
4. 合并顺序：S1→S5 堆叠链按序；R2/R3 各卡互不冲突可任意顺序。
5. 合并后 `main` 上重跑一次 `go build ./... && go vet ./... && go test ./...`，结果写回 `verification-status.md`。

## 5. 完成定义（2026-12-02 实际结果）

- [x] R0-1 PR 合入，`origin/main` 含 17 个提交（`git log` 可见），工作区干净（PR #7）
- [x] S1–S6 全部合入（PR #8–#13）；每阶段在合并前单独通过 build+vet+gofmt+test，脚本逐阶段验证
- [x] R2-1…R2-7 合入（#18 #19 #14 #24 #23 #30 #25）；R2-8 只交设计文档（#17）
- [x] R3-1…R3-7 合入（#26 #20 #15 #22 #28 #21 #27）；README 277 行（≤300）
- [x] CI 有真实运行记录，Windows 观察 job 已跑出失败清单（PR #29，清单见 `verification-status.md` §四）
- [x] `docs/verification-status.md` 已按真实状态重写；`docs/eval-baseline.json` 保持离线基线（模型数字仍空缺，无 key）
- [x] R4 自我改进闭环设计文档完成（#16），待所有者拍板
- [x] 计划外的修复：CI 的 Linux-only 失败（假 docker 信号语义，`#7` 内）、`envprobe` 测试数据竞争、插件握手预算（#31）

**之外仍未完成**：R1-2（provider key）、R1-3（Docker/SSH 主机）、R1-4（collector/钥匙串）——都需要所有者提供资源。
