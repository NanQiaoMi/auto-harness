# 后台进程：开发服务器、watch 与长构建

`bash` 工具一次调用只等到命令结束。开发服务器、`watch` 模式和长时间构建不会自己
结束，用 `bash` 跑它们只能撞上 120 秒超时。`process` 工具把这些命令放到后台：调用
立即返回一个 id，进程在两次工具调用之间继续运行，输出持续写入日志，模型可以随时读
日志、发请求验证、再停止。

## 用法

```json
{"action": "start", "command": "npm run dev", "workdir": "web"}
```

返回：

```text
started p1 (pid 48213)
command: npm run dev
workdir: /path/to/workspace/web
logs: /path/to/session/artifacts/<session>/processes/p1.log

recent output:
> vite
  VITE v5.4.0  ready in 213 ms
  ➜  Local:   http://localhost:5173/
```

随后模型用 `bash` 请求本地端口（例如 `curl -s localhost:5173 | head`），确认服务
正常；出了问题用 `logs` 看堆栈；结束时 `stop`。

| 动作 | 参数 | 说明 |
|------|------|------|
| `start` | `command`，可选 `workdir` | 启动后台进程，返回 id 与最近的输出。最多等 500ms，让立刻失败的命令直接以「exited with code N」返回。 |
| `status` | `id` | 运行状态、PID、运行时长、退出码、日志路径。 |
| `logs` | `id`，可选 `tail_lines`（默认 80，最多 1000） | 读最近输出；缓冲区丢弃过早期内容时会注明，完整历史始终在日志文件里。 |
| `stop` | `id` | 结束进程及其子进程；已经退出的进程原样返回。 |
| `list` | 无 | 当前会话的进程表。 |

进程 id 在会话内是 `p1`、`p2`……。恢复会话时按已有日志续号，不会覆盖上一次运行的
日志。

## 行为与边界

- **执行位置跟随执行器**：`executor.backend=local` 时进程在宿主运行（独立进程组，停止
  时整组 TERM→KILL）；`docker` 时进程在同一个长驻容器里运行，`docker exec` 会话在
  harness 内保持打开以接收输出。两种后端下 `workdir` 的解析都与 `bash` 一致：本地是
  宿主路径，容器内是 `/workspace/...`。
- **进程超出工具调用存活**：启动调用返回后，取消那次调用的 context 不会停止进程。
  停止只有三个来源：`stop`、会话切换、运行结束。
- **输出**：内存里保留最近 64 KiB 供 `logs` 快速返回，完整输出写到
  `<artifact 目录>/processes/<id>.log`（权限 0600）。日志在宿主上；Docker 模式下模型
  应通过 `logs` 读取，而不是用 `read` 打开宿主路径。
- **上限**：一次运行最多同时保留 8 个后台进程。达到上限时 `start` 直接报错，提示先
  停止一个，而不是悄悄排队。
- **清理**：`Runtime.Close` 先停止所有进程再关闭执行器（Docker 停止需要容器仍然
  存在）。新建或恢复会话会停掉并清空进程表——新会话不应继承旧会话的服务器，
  旧日志也不再对应它正在读的对话。
- **子代理不暴露 `process`**：进程表属于父会话，子代理可能运行在另一个 worktree。
  子代理需要长命令时应拆成可结束的步骤，或由父代理统一管理。

## 权限

`process` 与 `bash` 受同一套规则约束：

- `status`、`logs`、`list` 是内置 `allow`：只读会话状态。
- `start`、`stop` 是内置 `ask`。
- `start` 在权限守卫里会再按 `bash` 规则判定一次，取两者中更严格的结果。因此
  `rm -rf`、磁盘操作、提权等内置 deny 无法通过后台进程绕过；用户对 `bash` 的
  allow/ask/deny 也照样生效。即使规则允许了 `process`，一条被 bash 规则要求确认的
  命令仍然会确认。

开启 OS 沙箱后，`process start` 会被明确拒绝：沙箱约束的是 bash 子进程，而后台进程
不走沙箱，允许它等于给出一条绕过路径。检查与停止动作仍然可用。

## 已知限制

- Docker 后端的停止依赖容器内 `/proc` 扫描（与 `bash` 取消相同的标记机制）。镜像
  若没有 `/proc`（极少见），容器侧进程只能随 `docker rm -f` 一起结束。
- 输出按字节转发，不做 PTY：依赖终端的程序（颜色、进度条、交互式提示）会看到非
  TTY 环境，这是有意的——后台进程不接收输入。
- 日志不做轮转，单个进程持续输出会一直增长到磁盘；64 KiB 内存缓冲不随之增长。
- 进程表是运行时的内存状态：harness 重启后旧进程不会自动恢复或清理，需要按日志
  目录确认。

## 测试

- `executor/local_process_test.go`：输出与退出码、停止整组、启动 ctx 取消不影响
  进程、重复停止无副作用。
- `executor/docker_process_test.go`：假 docker CLI 下验证标记、输出、退出码与停止。
- `tools/process_test.go`：立即失败可见、运行中日志/列表/停止、`Reset`、并发上限、
  不支持后台的执行器、环形缓冲与 `logs` 尾部行数。
- `perm/perm_test.go`：内置 allow/ask 与「`start` 不得绕过 bash 规则」。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「后台进程：开发服务器与 watch（[tools/process.go](../tools/process.go)、[docs/processes.md](processes.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 后台进程：开发服务器与 watch（[tools/process.go](../tools/process.go)、[docs/processes.md](processes.md)）

`process` 工具让一个命令在两次工具调用之间继续运行，适合开发服务器、`watch` 模式和
长构建：

```text
process start  command="npm run dev"
process logs   id=p1          # 确认服务已就绪
bash           command="curl -s localhost:5173 | head"
process stop   id=p1
```

进程跟随执行器：本地后端在宿主运行，Docker 后端在同一个容器里运行。每个进程有
64 KiB 环形缓冲和完整日志文件，`start` 会短暂等待，让立刻失败的命令直接显示退出码。
权限上 `start` 会再按 `bash` 规则判定一次，`rm -rf` 等拒绝规则无法绕过；OS 沙箱开启时
后台进程被禁用（否则会绕过沙箱）。运行结束时所有进程统一停止，切换或新建会话时进程表
也会清空。
