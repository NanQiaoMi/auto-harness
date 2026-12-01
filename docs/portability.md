# 可移植性：Windows 与「不是这台机器」的假设

harness 的默认假设大多来自 Unix：`/bin/bash`、`/proc`、`HOME`、大小写敏感的文件系统。
Windows 把这些全打破，而一个只在 macOS 上跑过的 agent 框架，在别人的笔记本上是装不上
的。

这一轮把「平台差异」收敛到少数几个入口，并为每条都补了用假平台跑的测试。

## 命令怎么执行

`executor.ShellFor(goos, override, lookPath)` 是唯一的答案：

| 平台 | shell | argv |
|---|---|---|
| Unix | `bash`（找不到则 `sh`） | `bash -c "<command>"` |
| Windows | `cmd.exe`（找不到则 `cmd`） | `cmd.exe /C "<command>"` |
| 任意 | `HARNESS_SHELL` 指定的路径 | 以 `cmd.exe` 结尾用 `/C`，否则 `-c` |

- 解析失败不是静默降级，而是带着提示的错误：`set HARNESS_SHELL to a shell that accepts /C or -c`。
- 解析发生在**第一次执行命令**时，不是启动时：一个不跑命令的运行（比如只读分析）不该因为
  没有 shell 而起不来。
- 使用方：`executor.Local.Run`、`Local.StartProcess`、`verify` 的检查命令。
- Docker/SSH 后端用**远端自己的** `/bin/sh`，与宿主平台无关，这是对的：容器和远端主机
  不是 Windows 就是 Linux，按它们的来。

## 环境探测在 Windows 上

`envprobe` 用 `GOOS` 决定读什么：

- 不读 `/proc`（内存、cgroup、PID 1 都没有）；
- 容器探测直接返回「未检测到」——`/.dockerenv`、`/proc/1/*` 在 Windows 上不存在；
- shell 候选是 `pwsh` / `powershell` / `cmd.exe`；
- 内核版本留空（`uname` 不存在）。

`baseName` 同时按 `/` 和 `\` 切分，所以一条 Windows 路径在 Unix 构建里也能得到可读的
名字（配置可能来自另一台机器，测试夹具也一样）。

## 沙箱：没有就说没有

Windows 没有原生后端，`sandbox/platformBackend()` 返回 `none`，`Available()` 为 false：

- `doctor` 的 `sandbox` 检查会说明不可用；
- bash 工具的描述里会带「runs unrestricted」；
- 需要强制的场景用 `sandbox_plugins_require`：**平台没有沙箱时加载插件直接失败**，而不是
  警告后照跑。

这是这一层唯一诚实的做法：假造一个「已沙箱」比不沙箱更危险。

## 路径

- 宿主执行器：`filepath`（随平台）+ `EvalSymlinks` 的真实路径包含。
- 远端执行器（docker/ssh）：**词法包含**，因为远端根不是宿主路径，符号链接解析回答不了
  ——这条规则由 `executor.IsRemote` 统一选择。
- `envprobe` 的 git 根、生态标记都用 `filepath`，在 Windows 上是 `\` 分隔。

## 启动：MCP 连接并行

MCP server 的连接彼此独立（各自的进程或 HTTP 客户端），以前是一个接一个等。现在用有界
并发池（最多 4 个同时）一起连，失败按名字收集到同一个 map，一个坏的 server 不拖累其他。

测试不用秒表：连接器全部报到后等一个 barrier，串行实现会在这里死等并超时，并发实现立刻
通过（`TestConnectMCPServersRunsConcurrently`）。带 `-race` 跑过。

## 插件加载：为什么没有并行

MCP 连接改了并发，插件（进程扩展）**没有**，原因写在代码里而不是靠猜：

- `ext.Manager.Load` 的顺序语义是 `pushScope` → `Setup` → `popScope`，scope 是 manager 上的
  一个栈。两个 `Setup` 并发跑，后一个的注册会被前一个的 `popScope` 收走，失败的 `Setup`
  还会 undo 别人的注册。
- 要安全并发，得把 scope 从「栈」改成「Setup 的返回值」，也就是改 `ext.Extension` 接口。
  这是接口级改动，收益（少等几个握手）不值得在一次收尾里动它。

所以这一项明确标为**未做**，并把理由写在这里，避免下一个人重复调查。

## 并发运行压测（serve）

`serve/concurrency_test.go` 用两个场景压 HTTP 层：

- **5 个运行同时跑**：每个 run 只看到自己的记录（记录里带 run id，串流会立刻暴露）、
  12 条 tick 一条不少、`runs_started/finished/live` 三个指标收敛到 5/5/0。
- **两个运行各问一个审批**：`GET /v1/approvals` 同时给出两个问题，一个批一个拒，两个流各自
  收到自己的答案。

两条都在 `-race` 下通过。压测时发现并修掉一个真 bug：`harness_runs_live` 用的是「store 里
的记录数」，运行结束后不减——现在是「未完成的运行数」（`runStore.liveCount`）。

## 性能基线

见 [bench-baseline.md](bench-baseline.md)：`scripts/bench.sh` 产 benchstat 输入，本机基线
表已记录；`tools/scale_test.go` 在 3000 文件上守 `repo_map`/`grep` 的时间和输出预算。

## 没验证的（重要）

- **没有真实 Windows 机器**：所有 Windows 覆盖都是 `GOOS=windows` 的假环境（shell 解析、
  环境探测、沙箱降级），没有跑过真正的 `cmd.exe`、真正的路径、真正的文件系统大小写行为。
- `verify` 的命令在 Windows 上走 `cmd /C`，但 `go test ./...` 这类命令在 cmd 下的语义
  差异（引号、`./...`）没有验证。
- 沙箱在 Windows 上的替代方案（AppContainer、WSL）没有实现。
- CI 没有 Windows runner。

## 测试

```bash
go test ./executor/ -run 'TestShell|TestLocalShell'
go test ./envprobe/ -run 'TestProbeWindows'
go test ./tools/ -run TestRepoMapAndGrepScale      # -short 下跳过
scripts/bench.sh 2 /tmp/bench.txt
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「可移植性与性能：Windows 与「不是这台机器」的假设（[executor/shell.go](../executor/shell.go)、[docs/portability.md](portability.md)、[docs/bench-baseline.md](bench-baseline.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 可移植性与性能：Windows 与「不是这台机器」的假设（[executor/shell.go](../executor/shell.go)、[docs/portability.md](portability.md)、[docs/bench-baseline.md](bench-baseline.md)）

```bash
scripts/bench.sh 6 /tmp/bench.txt     # benchstat 输入
go test ./tools/ -run TestRepoMapAndGrepScale   # 3000 文件守卫，-short 跳过
```

平台的差异收敛到一个入口：`executor.ShellFor` 返回 `bash -c`（Unix）或 `cmd.exe /C`
（Windows），`HARNESS_SHELL` 可覆盖；解析在第一次执行命令时发生，失败带提示而不是静默降级。
`envprobe` 在 Windows 上不读 `/proc`、不做容器探测、候选 shell 是 pwsh/powershell/cmd.exe，
`baseName` 同时按 `/` 和 `\` 切分。沙箱在 Windows 上是 `none`：`Available()=false`，
doctor 与工具描述都会说出来，`sandbox_plugins_require` 让「平台没沙箱」变成加载失败而不是
警告后照跑。

性能基线记录在本机实测的 12 项基准 + 3000 文件的 `repo_map`/`grep` 守卫（本机 0.74s）。
**未验证**：没有真实 Windows 机器，全部覆盖是 `GOOS=windows` 假环境；CI 无 Windows runner；
bench 趋势未接入 CI。细节见 [docs/portability.md](portability.md) 与
[docs/bench-baseline.md](bench-baseline.md)。
