# 环境探测：先看清这台机器

同一个 harness 要跑在 macOS 笔记本、Linux CI、Docker 容器、离线内网、远程开发机上。
这些机器能做的事情不一样：有的没装 `git`，有的 `$SHELL` 指向一个根本不存在的 zsh，
容器里装了 `go` 而宿主没装，公司网络只允许走代理。

在环境探测之前，这些判断散落在五处各猜一次：`doctor` 用 `exec.LookPath` 查二进制、
`verify` 自己挨个 `os.Stat` 项目标记文件、pack 的 `requires` 再查一遍、系统提示词对
环境一无所知、`webfetch` 自己看代理变量。猜得不一致时，模型会被告知一个它跑不通的
测试命令。

`envprobe/` 把这些回答收成一次探测、一份 `Report`，五处消费同一份结论。

## 一条命令看清环境

```bash
./bin/harness env            # 人类可读
./bin/harness env -json      # 机器可读
./bin/harness env -fast      # 不跑任何子进程（只解析 PATH 和读文件）
```

`harness env` 在任何 `flag.Parse` 与配置加载之前分派，所以它在一台还没配置过模型
凭据的机器上就能跑。

典型输出：

```text
environment: darwin/amd64 (Darwin 22.6.0)
  workdir:   /Users/me/project
  shell:     zsh (/bin/zsh) [SHELL]
  isolation: container=none ci=none sandbox=seatbelt
  resources: 12 cpus, 32.0 GiB memory, 141.2 GiB free disk
  git:       root=/Users/me/project branch=main remote=github.com
  ecosystems: go (go.mod) -> go test ./...
  network:   proxy=http+https offline=false
  tools:
    git        2.39.2         /usr/bin/git
    go         1.26.7         /Users/me/.local/bin/go
    ...
  missing:   docker, pdftotext, rg
```

## 报告里有什么

| 字段 | 说明 | 为什么需要 |
|------|------|-----------|
| `os` / `arch` / `kernel` | 平台与内核 | 决定哪些命令、哪些路径分隔符可用 |
| `shell` | 名称、路径、来源 | `$SHELL` 可能指向未安装的 shell，必须报告实际存在的那一个 |
| `ci` | CI 系统名 | 决定交互式审批、彩色输出、长任务是否安全 |
| `container` | 运行时与证据 | 容器里的「本机」不是用户的本机；没有沙箱时要说出来 |
| `resources` | CPU / 内存 / 磁盘余量 | 大构建和 repo map 的可行性 |
| `git` | 根、分支或 detached commit、**远端主机名** | 检查点与 worktree 是否可用；远端只保留主机名 |
| `ecosystems` | 语言/构建系统、标记文件、测试命令 | 验证循环、pack、提示词用同一条命令 |
| `tools` | 36 个已知二进制的路径与版本 | 决定能力边界，缺什么要能给出安装提示 |
| `proxy` / `offline` | 代理存在性与离线标记 | 网络工具的行为预期（**不记录代理 URL**） |
| `sandbox` | OS 沙箱后端 | 沙箱不可用时，「受控执行」这个承诺不成立 |
| `warnings` | 需要用户注意的组合条件 | 例如「容器内没有沙箱」「不在 git 仓库里」 |

隐私边界写进实现里：远端 URL 只取主机名（URL 里常带 token），代理只记有无
（代理 URL 里常带凭据），两者都有测试守着。

## 两种速度

| 模式 | 跑子进程 | 用途 | 代价 |
|------|----------|------|------|
| 完整探测 | 是（每个工具一次 `--version`，另有 `uname`/`meminfo`/`df`） | `harness env`、`harness doctor` | 几十到几百毫秒 |
| 快速探测 | 否 | 装配 agent 时的提示词块 | 几毫秒 |

提示词块必须便宜：它每次启动都要算一次。版本号对模型决策的价值远不如「这个工具
在不在」，所以快速探测只解析 PATH。需要版本号的场景（排障）用完整探测。

## 谁在消费这份报告

1. **`harness doctor`** 新增 `environment` 检查：没有可用 shell 是 `fail`；不在 git
   仓库、容器内无沙箱、检测到某生态但对应工具链没装，都是 `warn` 并附安装命令。
2. **`verify`（验证闭环）** 不再自己读标记文件：`verify.Detect` 调
   `envprobe.EcosystemsIn`，保证「模型看到的测试命令」就是「验证真正跑的命令」。
3. **系统提示词**：静态段末尾追加一个 `<environment>` 块（默认开启）。
4. **`harness env`**：人工排障入口。

## 系统提示词里的环境块

```text
<environment>
os: darwin/amd64; shell: zsh (/bin/zsh); cpus: 12
isolation: container=none; ci=none; sandbox=seatbelt
git: root=/Users/me/project; branch=main; remote=github.com
ecosystems: go [go test ./...]
tools: git 2.39.2, go 1.26.7, node 22.11.0, ...
missing: docker, pdftotext (+5 more)
</environment>
```

三个设计约束：

- **有界**：工具最多列 12 个、缺失最多列 8 个，超出写 `+N more`；测试断言整块
  不超过 1500 字节、不超过 8 行。
- **稳定**：报告在 `Build` 时探一次，整个会话不变。块追加在系统提示词最末尾
  （稳定前缀 + skills 列表之后），所以它不会移动 prompt-cache 的断点。
- **零执行**：用快速探测，装配 agent 时不启动任何子进程。

关闭方式（全局 `config.json` 或 profile）：

```json
{"environment": {"prompt": false, "probe_seconds": 2}}
```

- `prompt: false` 只关闭提示词块，`harness env` 与 `doctor` 照常探测。
- `probe_seconds` 是提示词块的探测预算（0–30，默认 2）。

profile 的同名块覆盖全局：`prompt` 显式设置时覆盖，`probe_seconds` 为 0 时保留
全局值。

## 生态检测的优先级

一个仓库同时有 `go.mod` 和一个包着 `go test` 的 `Makefile` 时，只能选一个，否则
同一套测试跑两遍。顺序：

```text
go → node → python → rust → java → ruby → php → dotnet → swift → elixir → make
```

`node` 只有在 `package.json` 真的声明了 `test` 脚本时才有测试命令（否则 `npm test`
只会打印 "missing script"，对模型没有任何信息量），这种情况会继续向后找。
`python` 认 `pyproject.toml` / `pytest.ini` / `tox.ini` / `setup.cfg` /
`requirements.txt` / `setup.py` / `conftest.py`，也认 `tests/` 目录与 `test_*.py`。

## 已知边界

- 版本号靠每个工具一个正则提取；解析不出来的工具仍然算「存在」，只是版本为空。
- Windows 上不读 `/proc`，容器与内存探测为空；磁盘用 `df`，不可用时留空。
- 代理只判断有无，不校验代理是否真的可达（那是 `doctor` 的 provider 检查与
  `webfetch` 的事）。
- pack 的 `requires.binaries` 仍用 `pack` 自己的 `LookPath` 检查；它和本包查的是
  同一个 PATH，所以结论一致，但没有共用缓存。
- 报告不含 MAC 地址、主机名、用户名与任何凭据；需要这些信息的场景请自己取。

## 测试

```bash
go test ./envprobe/...            # 假环境：Linux 容器 + CI、无 git、离线、worktree、代理、边界
go test ./verify/...              # 检测结果与验证命令一致
go test ./runtime/ -run Environment
go test ./cmd/harness/ -run 'TestEnv|TestDoctor'
```

测试通过 `envprobe.Options` 注入 `LookPath` / `Stat` / `ReadFile` / `Run` / `Getenv`，
所以「一台装了 docker 的 Linux CI」和「一台离线 macOS」是同一条测试路径，不依赖
跑测试的机器。

## 顺带修掉的一个真实缺陷

`webfetch` 的 SSRF 防护原本把「代理主机」整体豁免，键是主机名。开发机上跑着
`http://127.0.0.1:7897` 代理时，豁免表里就有 `127.0.0.1`，于是**任何** loopback
端口都被放行——测试服务器的 `127.0.0.1:51790` 就这样被读到了。现在豁免键是
`host:port`，只有代理自己的地址被豁免，`web/fetch_test.go` 里有断言守着。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「环境探测：一台机器一份答案（[envprobe/](../envprobe/)、[docs/environment.md](environment.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 环境探测：一台机器一份答案（[envprobe/](../envprobe/)、[docs/environment.md](environment.md)）

```bash
./bin/harness env -json     # OS/shell/容器/CI/git/生态/工具/代理/沙箱，一次问清
```

同一个 harness 要跑在 macOS、Linux CI、Docker、离线内网和远程机器上，这些机器能做的事
不一样。以前这些判断散落在五处各猜一次：`doctor` 查二进制、`verify` 自己读标记文件、
pack 的 `requires` 再查一遍、`webfetch` 自己看代理、系统提示词则对环境一无所知——猜得不
一致时，模型会被告知一个它根本跑不通的测试命令。

`envprobe` 收成一次探测：`harness env` 打印人类可读或 JSON 报告，`harness doctor` 的
`environment` 检查给出 `fail`/`warn` 与安装命令，`verify.Detect` 改用同一份生态结论，
系统提示词末尾追加一个有界的 `<environment>` 块（默认开启，`environment.prompt:false`
关闭，快速探测不跑子进程，因此不移动 prompt-cache 前缀）。报告不含凭据：远端只留主机
名，代理只记有无。

顺带修掉一个真实缺陷：`webfetch` 的 SSRF 豁免原本按主机名匹配代理，开发机上跑
`127.0.0.1:7897` 代理时等于放行**所有** loopback 端口；现在按 `host:port` 精确匹配，
`web/fetch_test.go` 有断言守着。细节见 [docs/environment.md](environment.md)。
