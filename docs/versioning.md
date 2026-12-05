# 版本策略（Versioning）

> 本文是 [CHANGELOG.md](../CHANGELOG.md) 顶部摘要的完整版。
> 状态：版本号已定为 **`v0.3.0`**（2026-12-03，见 §7）；版本号已收成 `version.Version` 一处，
> `CHANGELOG.md` 已有 `0.3.0` 段（R6-2 完成）。tag 与发布由所有者执行。
> 事实依据：`git tag`、`git log --oneline --no-merges`、`scripts/`、`.github/workflows/`、
> `version/version.go` 的实际内容（2026-12-03 采样）。

---

## 1. 结论速览

| 问题 | 结论 |
| --- | --- |
| 用什么版本方案 | 语义化版本（SemVer）`MAJOR.MINOR.PATCH`，当前处于 `0.x` |
| 0.x 里破坏性变更怎么升 | 升 **minor**：`0.MINOR.0` → `0.MINOR+1.0` |
| 修复与兼容新增怎么升 | 升 **patch** |
| 破坏性的判定看什么 | 外部可观察契约：配置、会话、RPC/事件/SDK schema、CLI、审计、插件 manifest/lock、工具输出（§3） |
| 发版怎么执行 | `scripts/release.sh <version>`，产物写 `dist/`；版本经 `-ldflags -X` 注入 `version.Version`（§5） |
| 首个正式版本号 | **`v0.3.0`**（2026-12-03 所有者确认；R6-2 完成发版准备，tag 由所有者打） |

---

## 2. 0.x 阶段怎么用 SemVer

1. **`0.MINOR.PATCH` 三段都照常递增，但兼容承诺下调一档**：
   `0.x` 里 minor 位就是「可能不兼容」的信号位，patch 位才承诺「升上去不会坏」。
2. **破坏性变更 → 升 minor**，哪怕只坏了一处。例：`0.1.6 → 0.2.0`。
3. **修复、内部重构、纯新增（不改既有行为）→ 升 patch**。例：`0.1.5 → 0.1.6` 里
   若只有 fix，就该是 patch；这次因为带了 `agent_end` 语义变化，实际应按 minor 记账（历史已发，不追改）。
4. **必须成对发生的改动**（同一个 PR 里既要 broke 又要 fix）→ 取高者，升 minor。
5. **`1.0.0` 不自动到来**。什么时候承诺「stable 语义」由所有者决定，不由提交量推导。
   在 `1.0.0` 之前，README/文档里应把能力标注为实验性，避免外部按 stable 依赖。
6. 预发布与构建元数据可用 SemVer 允许的后缀：`0.3.0-rc.1`、`0.3.0+build.7`；
   **不进 CHANGELOG 的版本标题**（标题只写 `## [0.3.0] - YYYY-MM-DD`）。

---

## 3. 什么样的改动算 breaking

判定口径：**「外部使用者的代码或数据，在不改自己这边的情况下会不会坏」**。
下面每一条都对应仓库里真实存在的对外契约。

### 3.1 算 breaking（必须升 minor，并在 CHANGELOG 标 **破坏性**）

| 类别 | 具体范围 | 为什么算 |
| --- | --- | --- |
| 配置格式 | `config/*.json` 的键名、层级、类型、默认值语义变化；旧文件读不进来或读进来行为变了 | 用户手上的配置文件会失效 |
| 会话与历史格式 | session JSONL 的字段、事件类型、树/分叉/锚点语义、压缩 capsule 结构 | 旧会话读不出来或回放不一致 |
| RPC 与事件 | `rpc/` 的方法名、参数、事件类型、事件触发时机（例：`agent_end` 不再是空闲信号） | 客户端等的信号变了就会挂 |
| JSON 输出与 SDK schema | `--mode json` 的流结构、SDK 版本化 schema 的字段与语义 | 外部解析器直接崩 |
| CLI 参数与默认值 | 参数改名/删除、默认值反转（例：插件安装默认拒绝降级）、退出码含义 | 脚本与 CI 会静默走错分支 |
| 审计日志格式 | `audit/` 的记录字段、哈希链算法、跨文件校验方式 | 已归档审计无法复验 |
| 插件 manifest 与 lock | `plugin.json` 字段与 `capabilities` 语义、`plugins.lock.json` 结构、签名覆盖范围 | 已发布插件装不上/验不过 |
| 工具输出契约 | 工具结果的结构变化（例：`read` 对未变区间回 `unchanged`、相同结果改引用） | 下游解析工具输出的代码会坏 |
| 权限与沙箱默认值 | 权限裁决默认值、沙箱后端默认、插件子进程是否默认受限、guard/verify 默认开关 | 安全姿态变了 |
| 评测报告格式 | `eval-report.json` 的字段（门与榜单按它对齐） | 既有基线与门失效 |

### 3.2 不算 breaking（升 patch 即可）

- 新增 CLI 参数、新增子命令、新增 RPC 方法、新增事件类型（**纯新增**，不改既有语义）。
- 新增工具、新增 pack、新增 profile 字段（有合理默认值）。
- 内部重构、性能优化、日志与文档改动、测试改动。
- 错误信息文案与 help 文本调整。
- 只影响「未文档化的内部包」的改动。

### 3.3 灰区怎么办

- 拿不准时**按 breaking 处理**：多升一次 minor 的代价，小于让使用者静默坏掉。
- 必须保留旧行为时，走「新增并行 + 标记弃用」，弃用至少留一个 minor：
  在 CHANGELOG 的 `### Changed` 里写 `已弃用：X，将在 0.N+2.0 移除`，实际移除时写进 `### Removed`。
- **不静默破坏持久化数据**：数据格式变更必须向后兼容或提供显式迁移，且迁移不覆写原文件
  （与配置版本化卡 R3-5 的口径一致）。

---

## 4. 版本号只有一个来源

版本号只写在 `version/version.go` 的 `version.Version`。`version` 包零依赖；
谁要上报版本就 import 它，不再各存一份。

它必须是**包级字符串变量**，不能是常量：`-ldflags -X` 只能改写变量，
常量会被编译器内联，改了也不生效。

发版**不改源码**，只注入：

```bash
go build -ldflags "-X github.com/NanQiaoMi/auto-harness/version.Version=v0.3.0" ./cmd/harness
```

读取点（全部直接引用 `version.Version`，没有第二份副本）：

| 位置 | 作用 |
| --- | --- |
| `cmd/harness/main.go`、`tui_repl.go` | `-version` 与启动横幅 |
| `cmd/harness/eval_cmd.go` | eval 报告里的 `harness_version` |
| `cmd/harness/mcp_cli.go` | `mcp-serve` 的 server 版本（未显式配置时） |
| `llm/llm.go` | 出站请求的 `User-Agent` |
| `telemetrybackend/backend.go` | 遥测 resource / scope（`telemetrybackend.Version` 只是兼容性再导出） |
| `mcp/server.go` | MCP server 握手的 `serverInfo.version` |
| `mcp/client.go` | MCP client 握手的 `clientInfo.version` |

守卫测试：`go test ./version/` 里的 `TestNoHardcodedVersionLiteral` 遍历仓库，
除 `version/`、`evals/`、`docs/` 和 `CHANGELOG.md` 外，任何文件再出现当前版本字面量
都会以 `文件:行: 内容` 报出来。`scripts/release.sh` 的 `-X` 目标也是这个变量。

---

## 5. 发版流程

### 5.1 怎么跑

`scripts/release.sh` 已入库（R3-3）；R6-2 把它的 `-ldflags -X` 改指向 `version.Version`。

```bash
scripts/release.sh v0.3.0              # 显式版本号
VERSION=v0.3.0 scripts/release.sh      # 或用环境变量
scripts/release.sh                     # 都不给时用 git describe --tags --always --dirty
```

脚本会清空并重建 `dist/`（已在 `.gitignore`），交叉编译 6 个平台，并写
`dist/harness-<version>.sha256`。

### 5.2 脚本契约

1. 6 个平台产物：`harness-<goos>-<goarch>[.exe]`（darwin/linux/windows × amd64/arm64）；
2. 版本号经 `-ldflags -X github.com/NanQiaoMi/auto-harness/version.Version=<version>` 注入，
   源码里不再有版本号；
3. 产物与 `harness-<safe_version>.sha256` 落在 `dist/`，命名可被 CI 直接消费；
4. 脚本不含任何密钥；签名、tag 与发布由所有者执行。

### 5.3 没有 bash / go 时

脚本只依赖 bash 与 go。构建机缺 bash 时用等价的直接构建：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X github.com/NanQiaoMi/auto-harness/version.Version=v0.3.0" \
  -o dist/harness-linux-amd64 ./cmd/harness
```

无论走哪条路，发版前都要 `go test ./version/`——它证明仓库里没有第二份版本字面量。

---

## 6. 标签约定

- **一律 annotated tag**：`git tag -a v0.x.y -m "<发布说明>"`，不写轻量 tag。
- **标签正文必须写发布说明**。现有历史里 `v0.1.2`–`v0.1.5` 的正文是空的
  （`git tag -l --format='%(contents)' v0.1.2` 只回一行版本名），
  导致这几版的内容只能靠 `git log <prev>..<tag>` 反推——CHANGELOG 现在就吃这个亏。
  从此不再产出空正文标签。
- 标签名与 CHANGELOG 标题必须逐字一致（`v0.1.6` ↔ `## [0.1.6]`），保证工具能对账。
- 不移动、不重打已发布的 tag；发错了就走新版本号。

现有标签（`git tag --sort=-creatordate`）：

```text
v0.1.6
v0.1.5
v0.1.4
v0.1.3
v0.1.2
v0.1.1
v0.1.0
```

---

## 7. 首个版本号：`v0.3.0`（2026-12-03 已定）

### 7.1 结论

**`v0.3.0`，2026-12-03 所有者确认，已定。** R6-2 完成了发版准备，版本号已收成 `version.Version` 一处。
2026-12-05 发版前把 #52–#71 并入，`CHANGELOG.md` 的段落改为 `## [0.3.0] - 2026-12-05`。
**tag 只在所有者明确同意后推送**。

### 7.2 理由（基于真实提交量）

- 已发布到 `v0.1.6`（2026-11-19，区间 `v0.1.5..v0.1.6` 共 32 个提交）。
- 定版时 `v0.1.6..8997247` 已有 **125 个非合并提交**
  （`git rev-list --count --no-merges v0.1.6..8997247`），发版时 `v0.1.6..c7c76a8` 为 149 个，其中包含 P0 / P0-7 评测基线、
  P1-2…P1-8（验证、守卫、工具契约、prompt cache、路由、结构化输出、上下文效率）、
  P2-1…P2-7（执行器与 SSH、后台进程、web、记忆、知识库、编码智能、packs），
  以及 M1–M12（环境探测、声明式工具、serve/MCP/workflow、审计/密钥/出网/供应链、评测矩阵）。
- 量级远超 `v0.1.x` 任一 patch，且含 §3.1 里的多类破坏性变更（guard 默认开启、
  `read` 输出 shape、插件默认拒绝降级）——按「破坏性走 minor」至少是 `0.2.0`。
- 取 `0.3.0` 而不是 `0.2.0`：这是 R3-4 记录、所有者 2026-12-03 确认的结论；
  不再安排 `0.2.0` 兼容过渡版。

### 7.3 为什么不是 `v1.0.0`

`v1.0.0` 需要先冻结 §3.1 的全部对外契约，当前不具备条件。`1.0.0` 的时间点由所有者另行决定，
不随提交量自动到来。

### 7.4 发版待办（所有者）

1. 合入 R6-2 后按 §6 打 annotated tag：`git tag -a v0.3.0 -m "<发布说明>"`，
   正文贴 CHANGELOG 的 `0.3.0` 段。
2. 跑 `scripts/release.sh v0.3.0`，把 `dist/` 里的 6 个产物与 sha256 一起发布。
3. 不移动、不重打已发布的 tag；内容有误时走新版本号。

---

## 8. 与 CHANGELOG 的配合

- `CHANGELOG.md` 是「发生了什么」的唯一事实来源；本文是「怎么编号、怎么发」的规则来源。
  两者冲突时，先修 CHANGELOG 的事实，再对齐本文的规则。
- CHANGELOG 里每条 breaking 都必须能在本文 §3.1 找到归类；
  找不到归类的 breaking 说明 §3.1 需要扩表（扩表本身不算 breaking）。
- 发版 PR 的验收只需三条：`[Unreleased]` 已改名、`go test ./version/` 通过
  （仓库里没有第二份版本字面量）、tag 正文非空。
