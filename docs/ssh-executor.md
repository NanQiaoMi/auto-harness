# SSH 执行器：在远端机器上干活

本地执行器和 Docker 执行器覆盖了「我这台机器」和「一个干净容器」。第三种场景是
**目标机器有算力、有数据、有内网权限，但不是这台笔记本**：远程构建机、跳板机后面的
测试环境、只有远端装了 GPU 驱动或公司内网证书的机器。

`executor/ssh.go` 复用用户自己的 `ssh` 和 `rsync`，不要求在远端装任何守护进程。

## 工作模型：同步 → 干活 → 同步回来

```text
第一次调用                每条命令                    Close
host 工作区  ──rsync──▶  远端 /tmp/auto-harness-xxxx  ──rsync──▶  host 工作区
```

- **打开**：第一次用到执行器时 `mkdir -p <remote_root>`，把工作区 push 上去
  （`rsync -a --exclude .git/ --delete`）。
- **干活**：`Run` 在远端 `cd <remote_root>` 后执行；`RunArgv` 逐参数引号后执行；
  `ReadFile`/`WriteFile`/`Stat` 走 `cat` / `cat > … && chmod` / `wc -c`。
- **关闭**：`Close` 把远端工作区 pull 回来（无 `--delete`，不会删宿主文件）。

`.git` 不参与同步：仓库状态（refs、index、hooks）属于跑 harness 的那台机器，远端只拿
工作树。

## 配置

```json
{
  "executor": {
    "backend": "ssh",
    "ssh_host": "build@builder.internal",
    "ssh_port": "2222",
    "ssh_identity": "~/.ssh/id_ed25519",
    "ssh_options": ["ServerAliveInterval=30"],
    "ssh_connect_timeout_seconds": 10,
    "remote_root": "/tmp/auto-harness-project",
    "ssh_pull_back": true
  }
}
```

| 字段 | 默认 | 说明 |
|------|------|------|
| `ssh_host` | 必填 | `host` 或 `user@host`；以 `-` 开头或含空白直接拒绝（防参数注入） |
| `ssh_port` / `ssh_identity` | — | 传给 `ssh -p` / `-i` |
| `ssh_options` | — | 额外 `-o` 选项，逐条追加 |
| `ssh_connect_timeout_seconds` | — | `ConnectTimeout` |
| `ssh` / `rsync` | `ssh` / `rsync` | CLI 路径，可指向包装脚本 |
| `remote_root` | `/tmp/auto-harness-<随机>` | 必须是绝对 POSIX 路径且不含 `..` |
| `ssh_pull_back` | `true` | `Close` 是否把远端结果拷回 |

固定选项：`BatchMode=yes`（缺 key 快速失败，而不是卡在密码提示）与
`StrictHostKeyChecking=accept-new`（首次可用，换 key 拒绝）。

## 两条安全规则

**1. 参数永不被远端 shell 重解析两次。**

`RunArgv` 把每个参数单独做 POSIX 引号，再拼成一条脚本交给 ssh；模型给的
`a b'c;rm -rf x` 到远端仍然是**一个**参数。`Run` 是命令字符串（和 bash 工具同语义），
它会被 `sh -c` 执行——这是 `Run` 的契约，不是引号漏洞。测试用
`/bin/sh -c 'echo "$1" > quoted.txt' sh 'touch escaping'` 证明：如果引号错了，
远端会真的创建 `escaping` 文件。

**2. 路径是词法包含，不是符号链接解析。**

远端根不是宿主路径，`EvalSymlinks` 回答不了这个问题。相对路径落在
`remote_root` 内，绝对路径必须已经在其中；`../../etc/passwd` 与 `workdir=/etc`
都被拒绝。工具层用 `executor.IsRemote`（覆盖 docker 与 ssh）选择这套规则，
本地执行器保留原来的 symlink 安全规则。

## 取消与中断

取消会杀掉本地的 `ssh` 客户端进程。远端命令可能仍在跑——OpenSSH 没有「杀掉远端
进程组」的通用语义，硬做要依赖 `pkill -f` 之类的模糊匹配。这里选择**说清楚**而不是
假装干净：被取消的远端命令按「可能还在跑」对待，重复执行幂等命令是安全的，
非幂等命令请自己加远端锁。

## 已知边界（重要）

- **验证闭环与子代理仍在宿主执行**。SSH 后端下工作区改动发生在远端，而
  `verify` 与子代理跑在宿主，看到的是**宿主副本**——远端改动要等 `Close` 的 pull 才
  出现。运行时会在启动时打印警告。需要「验证与执行在同一台机器」的场景，用 Docker
  执行器（共享 bind mount）或直接在远端跑 harness。
- **Git 与检查点在宿主**：`.git` 不同步，所以远端的 `git` 命令看到的是一个普通目录。
- **pull 回写会覆盖宿主改动**：`Close` 的 rsync 以远端为准。依赖 Git 检查点兜底，
  或把 `ssh_pull_back` 设成 `false` 自行取回。
- **没有后台进程**：能力矩阵里 `processes=false`；`process` 工具据此明确拒绝，而不是
  在 ssh 会话结束后留下孤儿进程。
- **真实远端未验证**：测试用假 `ssh`/`rsync` 包装脚本（测试二进制自身）验证命令构造、
  引号、路径包含与同步方向；真实主机上的行为需要 `HARNESS_SSH_TEST_HOST` 这类环境才
  能验收，本仓库目前没有跑过。

## 能力矩阵

`executor/capabilities.go` 让后端自己说明能做什么：

| 后端 | shell | argv | 文件 | 后台进程 | 网络 |
|------|-------|------|------|----------|------|
| local | ✓ | ✓ | ✓ | ✓ | host |
| docker | ✓ | ✓ | ✓ | ✓ | none（默认）/ bridge |
| ssh | ✓ | ✓ | ✓ | ✗ | remote |

矩阵出现在三个地方：`harness env` 报告（`executor` 段）、系统提示词的
`<environment>` 块（`executor: ssh (shell, argv, files, network=remote)`，让模型知道
`process` 不可用），以及 `executor.Missing("processes")` 这类查询——工具据此降级，
而不是在第一次调用时抛错。

## 测试

```bash
go test ./executor/ -run 'TestSSH|TestShellQuote|TestCapabilities'   # 假 ssh/rsync
go test ./envprobe/ -run Executor                                    # 报告里的 executor 段
go test ./runtime/ -run 'Environment|Remote'                         # 提示词与装配
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「SSH 执行器：在远端机器上干活（[executor/ssh.go](../executor/ssh.go)、[docs/ssh-executor.md](ssh-executor.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### SSH 执行器：在远端机器上干活（[executor/ssh.go](../executor/ssh.go)、[docs/ssh-executor.md](ssh-executor.md)）

```json
{"executor": {"backend": "ssh", "ssh_host": "build@builder.internal", "remote_root": "/tmp/auto-harness-proj"}}
```

复用用户自己的 `ssh` 与 `rsync`，远端不需要任何守护进程：第一次调用时把工作区 push 到
`remote_root`，命令在远端执行，`Close` 再把结果 pull 回来（`.git` 不同步，仓库状态留在
宿主）。`RunArgv` 逐参数做 POSIX 引号，所以模型给的一个参数到远端仍是一个参数；路径是
**词法包含**（远端根不是宿主路径，符号链接解析回答不了这个问题），`../../etc/passwd`
与越界 `workdir` 都被拒绝。固定 `BatchMode=yes` + `StrictHostKeyChecking=accept-new`。

`executor/capabilities.go` 让后端自述能力（shell/argv/文件/后台进程/网络），矩阵进入
`harness env` 报告、系统提示词的 `<environment>` 块和 `executor.Missing(...)` 查询，工具
按能力降级而不是在第一次调用时报错。**已知边界**：验证闭环与子代理仍在宿主执行（远端
改动要等 pull 才可见，启动时告警），真实远端未验证——测试用假 `ssh`/`rsync` 包装脚本。
细节见 [docs/ssh-executor.md](ssh-executor.md)。
