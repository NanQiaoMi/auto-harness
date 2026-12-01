# 插件工具链：写一个扩展不再从协议读起

一个进程扩展就是一个**普通程序**：stdin/stdout 上一行一个 JSON 对象，没有分帧、没有
握手版本协商、没有 SDK 必须安装。协议很薄，但每次从零写一遍还是要查文档、试错误、
猜 manifest 字段。

`harness plugin` 把这段弯路砍掉：

```bash
harness plugin new weather -lang python -description "Look up the forecast."
harness plugin validate weather      # 静态检查，不起进程
harness plugin test weather          # 握手 + schema 检查 + 真实调用一次
```

三个模板（Python / Node / Go）都由**标准库**写成，写完即可跑；`plugin test` 用宿主
自己的 `ext.ProcessExtension` 走真实握手路径，所以「能跑」是跑出来的，不是声明的。

## 协议一屏看完

| harness 发送 | 扩展回答 |
|---|---|
| `{"id":1,"method":"manifest"}` | `{"id":1,"result":{"name":…,"description":…,"tools":[…]}}` |
| `{"id":2,"method":"tool.execute","params":{"tool_call_id":…,"name":…,"arguments":{…}}}` | `{"id":2,"result":{"content":"…","is_error":false,"structured":…}}` |
| `{"id":3,"method":"command.execute","params":{…}}` | `{"id":3,"result":{"text":"…"}}` |
| `{"id":4,"method":"event.consult","params":{"event":"tool_call",…}}` | `{"id":4,"result":{"block":true,"reason":"…"}}` 或 `{"text":"…"}` |
| `{"id":5,"method":"shutdown"}` | `{"id":5,"result":{}}` 然后退出 |
| `{"method":"event","params":{…}}`（通知，无 id） | 不需要回答 |

带 id 的未知方法必须回 `{"id":N,"error":{"code":-32601,"message":"…"}}`；前面骨架上
已经这么写了。

## 清单字段

`plugin.json`：

| 字段 | 作用 |
|---|---|
| `schema_version` | 必须是 `1` |
| `name` / `version` | 身份与版本；`version` 参与 lock 与依赖解析（semver） |
| `description` | `/plugins` 与 doctor 里显示 |
| `command` | 启动 argv；`./x` 相对插件目录解析，且不能逃出目录 |
| `cwd` / `env` | 子进程工作目录与环境（`env` 只给子进程，不写回宿主） |
| `capabilities` | 授予 `tools` / `commands` / `hooks` / `events`；**清单宣称了没授予的面就是加载失败** |
| `consults` | 想被征询的事件；没写的事件永远不会问它——宿主的「答不上来就拦下」只对声明过的生效 |
| `supervisor` | `never` / `on_failure` / `always` + 重启预算与退避 |
| `sandbox` | 单插件最小权限（写白名单、读黑名单、网络开关），只会收紧、不会放宽 |

## 三个模板

| 语言 | 文件 | 启动 | 说明 |
|---|---|---|---|
| Python | `extension.py`（0755） | `python3 extension.py` | 仅标准库，3.8+ |
| Node | `extension.js`（0755） | `node extension.js` | 仅 `node:readline`，18+ |
| Go | `main.go` + `go.mod` | `./<name>` | 仅标准库；`plugin test` 会在缺二进制时自动 `go build` |

TypeScript 用 `-lang node` 生成的内容直接可编译（纯 JS），工程里加 `tsc` 或直接用
`@auto-harness/sdk` 都可以；Go 也可以改用 `sdk/go/extsdk`，脚手架只是不强制你装依赖。

`-tool <name>` 决定示例工具名，默认 `greet`：参数全部可选，所以首调用就能成功，让
「握手通了、调用通了」这件事在第一次 `plugin test` 里就成立。

## validate 与 test 的分工

`harness plugin validate <path>` —— **不起进程**：

- manifest 能解析、`schema_version` 正确；
- `version` 是 semver（空版本给 warn：lock 钉不住它）；
- `command` 非空，`command[0]` 要么在 PATH 上，要么是插件目录里的可执行文件，
  要么（有 `go.mod` 时）显式给出「待构建」的提示；
- `capabilities` 只含已知取值；
- 没有 `plugin.json` 但目录里恰好一个可执行文件时，按 legacy 单文件插件接受并说明。

`harness plugin test <path>` —— 在此之上做**契约测试**：

1. Go 插件缺二进制就 `go build -o <name> .`；
2. 用 `ext.NewProcessExtension` 起进程、真实握手，打印耗时；
3. 清单必须至少提供 tools / commands / consults 之一，否则失败（一个什么都不做的
   扩展没有存在意义）；
4. 每个工具的 `parameters.type` 若存在必须是 `object`；没有 description 给 warn
   （模型选不出它）；
5. 每个工具用 `{}` 真实调用一次：**返回错误结果算通过**（工具在说话），只有传输失败
   才算不通过；
6. `Teardown` 关进程；退出码反映结论。

「工具回了一个错误」和「工具坏了」是两件事，这条测试把区别写进了代码。

## 开发循环

```bash
# 1. 脚手架
harness plugin new weather -lang python -description "…"

# 2. 改 extension.py / main.go，然后
harness plugin test weather

# 3. 装进项目或用户目录
cp -r weather ~/.harness/extensions/        # 或 <project>/.harness/extensions/
```

已装载的扩展在 REPL/TUI 里用 `/reload` 热重载（撤销注册 → 重新 `Setup` →
`session_start`），不需要重启 harness；`/plugins` 看状态、重启计数与最近错误。

## 已知边界

- `plugin validate` 不做**运行时**清单一致性检查（那需要进程），那一步在 `plugin test`。
- 契约测试用 `{}` 调一次；需要复杂夹具的工具请在扩展内部提供更宽松的默认参数。
- 没有 `plugin pack/publish` 子命令：发布走已有的 registry + `plugin-registry-sign`
  （`-plugin-index`、`-plugin-install`、`-plugin-verify`）。
- `plugin test` 不启用 OS 沙箱：它验证协议，不验证隔离；真实加载时用
  `-sandbox-plugins` 或 `plugin.json` 的 `sandbox` 块。

## 测试

```bash
go test ./cmd/harness/ -run TestPlugin      # 三语言往返 + 坏清单 + 不说话的进程 + 错误结果
go test ./ext/...                            # 协议与监督
go test ./plugins/...                        # 清单、lock、签名、沙箱策略
```

三语言往返测试会按需 `t.Skip`（没有 `python3` / `node` / `go` 的机器），所以它们
不会在缺运行时的 CI 上假装通过。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「插件工具链：写扩展不再从协议读起（[cmd/harness/plugin_cli.go](../cmd/harness/plugin_cli.go)、[docs/plugin-toolchain.md](plugin-toolchain.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 插件工具链：写扩展不再从协议读起（[cmd/harness/plugin_cli.go](../cmd/harness/plugin_cli.go)、[docs/plugin-toolchain.md](plugin-toolchain.md)）

```bash
harness plugin new weather -lang python -description "Look up the forecast."
harness plugin validate weather     # 静态：清单、semver、命令可解析、能力名合法
harness plugin test weather         # 真实握手 + schema 检查 + 用 {} 调一次
```

三个模板（Python / Node / Go）全部只用标准库，写完即可跑；Go 模板缺二进制时
`plugin test` 自己 `go build`。契约测试用宿主真实的 `ext.ProcessExtension` 走握手，
所以「能跑」是跑出来的：清单里每个工具必须 `parameters.type=object`、必须有描述，
并且用 `{}` 真调一次——**返回错误结果算通过**（工具在说话），只有传输失败才算不通过。

`validate` 不起进程，`test` 起进程；`/reload` 是装载后的热重载，`/plugins` 看状态与
重启计数。字段、能力与 fail-closed 语义见 [docs/plugin-toolchain.md](plugin-toolchain.md)。
