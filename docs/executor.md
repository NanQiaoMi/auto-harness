# 执行器：本地与容器

`executor` 决定 shell 命令和文件读写在哪里发生。默认仍是本地执行，行为与之前一致；
选择 Docker 后，`bash`、`read`、`write`、`edit` 都通过容器运行，容器只挂载工作区，
因此一次任务里的 `rm -rf`、构建脚本或依赖安装看不到宿主的家目录、SSH key、其他项目
和 Docker socket。

## 配置

全局配置（`~/.harness/config.json`）：

```json
{
  "executor": {
    "backend": "docker",
    "image": "golang:1.26",
    "network": "none"
  }
}
```

也可以只在某个 Agent profile 中启用，块会与全局值合并，未写的字段保留全局值：

```json
{
  "schema_version": 1,
  "name": "container-coding",
  "executor": {
    "backend": "docker",
    "image": "golang:1.26",
    "network": "bridge"
  }
}
```

| 字段 | 默认值 | 说明 |
|------|--------|------|
| `backend` | `local` | `local` 或 `docker`。 |
| `image` | 无（docker 必填） | 需要 `/bin/sh`、`cat`、`chmod`、`mkdir`、`wc`；`stat` 可选，缺失时只影响 mtime/权限报告。 |
| `network` | `none` | 容器网络策略。需要下载依赖时显式设为 `bridge`（或自定义网络名）。`default` 会映射为 `bridge`。 |
| `cpus` / `memory` | 无 | 传给 `docker run --cpus/--memory`，例如 `"2"`、`"4g"`。 |
| `docker` | `docker` | docker CLI 路径。 |
| `workspace` | `/workspace` | 容器内挂载点。必须是绝对路径。 |

## 行为

- 首次调用工具时启动一个长驻容器：
  `docker run -d --rm --init --name auto-harness-<id> --security-opt no-new-privileges
  --network <network> -v <host-workspace>:/workspace -w /workspace <image>`。
  容器不在启动时创建，`-mcp-list` 这类不执行工具的流程不会白启动一个容器。
- 容器内命令走 `/bin/sh -c`（本地走 `/bin/bash -c`）。工作区是默认目录；传给 `bash`
  的相对 `workdir` 会解析成 `/workspace/...`。
- `read`/`write`/`edit` 通过 `docker exec` 读写；工具对模型显示的路径是
  `/workspace/...`，不再出现宿主绝对路径。`write` 会自动创建父目录，`edit` 仍然
  持有同一文件的变更队列，避免同一轮内两个编辑互相覆盖。
- `read` 的运行内缓存和内容哈希仍然有效：字节来自执行器，`unchanged:` 判断不依赖
  文件在宿主机上的路径。
- 取消或超时会先杀掉 `docker exec` 会话，再按 `AH_RUN_ID` 扫描容器内 `/proc`，
  对继承该标记的进程先 TERM 后 KILL。容器在 `Runtime.Close` 时 `docker rm -f`
  清理；`--rm` 负责容器自身退出时的清理。若 harness 进程被 `SIGKILL` 或断电，
  daemon 不知道 harness 已经消失，长驻容器会残留；用下面的命令查看并清理你确认
  已无会话在用的容器：

  ```bash
  docker ps --filter label=auto-harness.executor=1
  docker rm -f <container>
  ```
- 后台进程（`process` 工具）同样通过执行器启动：本地后端是宿主进程组，Docker 后端
  是保持打开的 `docker exec` 会话，停止时按 `AH_RUN_ID` 清理容器内进程。详见
  [processes.md](processes.md)。
- 系统提示词会追加一段执行环境说明，告诉模型工作区在 `/workspace`。

## 安全边界

- 只有工作区被 bind mount。容器内的 `/etc`、`/root` 属于容器镜像，不是宿主机。
- 默认无网络；TCP 出站、包管理器下载都需要显式开启。
- `no-new-privileges` 阻止容器内提权。镜像本身的可信度仍由使用者负责：选择一个
  来源可信、内容可控的镜像，不要把敏感数据烘进镜像。
- 容器内 root 创建的文件在 Linux 上可能归 root 所有（Docker Desktop 的 macOS
  文件共享会做映射）。需要严格 UID 对齐时，应使用预先配置好用户的镜像，或在
  `docker` 字段指向一层包装脚本；当前版本没有单独的 `user` 配置项。
- 路径约束在容器空间内是词法的：容器内工作区里的符号链接如果指向 `/etc`，读到的
  是容器自己的 `/etc`，不会回到宿主机。宿主侧的 `read`/`write` 仍保留原有的
  symlink 解析策略。
- 不要给容器挂 Docker socket；当前实现也不会自动挂载任何额外路径。

## 已知限制（P2-1）

- **子代理**仍使用宿主侧工具（包括 shell）。它们与容器共享 bind mount，所以文件内容
  一致，但子代理的命令不在容器里执行；启动时会打印一行警告。让子代理复用执行器需要
  给 worktree 增加第二个挂载点，计划在 P2-1b 处理。
- **验证闭环**（`verify/`）的命令仍在宿主执行。它们是项目里受信任的配置，不是模型
  生成的命令；需要完全容器化时，后续把 `verify.Runner` 也接到执行器上。
- **Git 与 checkpoint** 在宿主执行，输出里是宿主路径。模型仍应使用 `/workspace`
  路径做文件操作。
- **SSH 后端**尚未实现，计划为 P2-1b（ssh CLI + rsync 同步）。
- OS 沙箱与 Docker 后端互斥：沙箱限制宿主进程，而 docker CLI 需要 daemon socket
  和网络。配置同时开启会在启动时报错，而不是静默忽略其中一个。

## 测试

- `executor/docker_test.go` 用测试二进制自身冒充 docker CLI，确定性地验证：
  `docker run` 参数（挂载、`--network none`）、路径翻译、读写/stat、退出码、
  越界路径拒绝、取消清理和 `docker rm -f`。
- `executor/docker_integration_test.go` 在检测到本机 docker daemon 且镜像已存在时
  运行 local/docker 对照；否则跳过，不会自动 `docker pull`。
  指定镜像：

  ```bash
  AH_TEST_DOCKER_IMAGE=alpine:3.20 go test ./executor -run TestDockerExecutorMatchesLocal -v
  ```

- `tools/executor_test.go` 用 `/workspace → 临时目录` 的假执行器验证工具路径策略、
  图片读取、读取缓存和 bash 的退出码映射。

## 与 `sandbox` 的区别

`sandbox` 是在宿主上用操作系统能力（macOS Seatbelt、Linux Landlock/seccomp）限制
一个子进程能访问哪些路径和网络；`executor` 是换一个执行位置。两者解决不同问题：
需要“同样的机器、更小的权限”用 sandbox；需要“完全隔离的运行环境、可复现的依赖”
用 Docker 执行器。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「执行器：本地或 Docker（[executor/](../executor/)、[docs/executor.md](executor.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 执行器：本地或 Docker（[executor/](../executor/)、[docs/executor.md](executor.md)）

默认仍是本地执行，`bash`/`read`/`write`/`edit` 的行为与之前一致。把执行后端换成 Docker
后，这四个工具改在容器里运行，容器只挂载工作区，因此 `rm -rf`、构建脚本和依赖安装看不到
宿主的家目录、SSH key 和其他项目：

```json
{
  "executor": {
    "backend": "docker",
    "image": "golang:1.26",
    "network": "none"
  }
}
```

也可以写在 Agent profile 里，块会与全局配置合并。默认 `--network none`；需要下载依赖时
显式设为 `bridge`。容器在第一次工具调用时启动，`Runtime.Close` 时删除；取消的命令会按
运行标记清理容器内进程。模型看到的路径是 `/workspace/...`，系统提示词会说明执行环境。
OS 沙箱与 Docker 后端互斥：前者限制宿主进程，后者需要 daemon socket 和网络，同时开启会
启动报错。

P2-1 的已知边界：委派子代理和验证命令仍在宿主执行（与容器共享 bind mount，文件一致）；
Git/checkpoint 也在宿主；SSH 后端计划为 P2-1b。安全边界、镜像要求和测试方式见
[docs/executor.md](executor.md)。
