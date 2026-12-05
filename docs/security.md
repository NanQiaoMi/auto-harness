# 安全治理：出网、密钥、供应链

三件互不相关、但都会在「这个 agent 到底能干什么」这个问题上出事的配置。

## 1. 出网策略（[egress/](../egress/)）

```json
{"egress": {"allow": ["docs.python.org", "*.github.com"], "deny": ["*.internal.example"], "default": "deny"}}
```

- 规则只看**域名**：`*.example.com` 匹配子域（不含 `example.com` 本身），其余精确匹配；
  大小写不敏感，`host:port` 与 `[::1]:8080` 都会被归一化成主机名（同一主机的不同端口是
  同一主机）。
- **deny 优先**：一条宽泛的 allow 规则不会把被禁的主机重新打开。
- `default: "deny"` 是「白名单模式」：不在 allow 里的一律拒绝。默认（不写）是 allow，
  因为开发机就该能查文档——一个会静默挡住文档的策略，最终会被关掉而不是被调好。
- 端口、路径、scheme 都不该出现在规则里（`https://x` 会被拒绝，报错说明原因）。

**覆盖面**：`webfetch`（含每一次重定向跳转）、知识库的 URL 摄入、**MCP HTTP 传输**、
**插件子进程**。它们共用一个 `egress.Policy` 对象和同一个判定函数（`CheckURL` /
`CheckHostPort` / `DialControl`），所以不存在「webfetch 关了、ingest 还开着」的缝，也不会
出现 MCP 和插件各写一套规则。地址层面的防护（loopback、私网、云元数据）仍由 `web` 的拨号
检查负责，两者互补：策略管名字，拨号管地址。

**MCP HTTP**：URL 在建立传输前先过策略，被拒时连接直接失败，报文含域名与命中的规则
（`egress: api.blocked.test is denied by rule "*.blocked.test"`）；连接建立后，每个请求、
每一次重定向、每一次拨号再各查一次。stdio server 是本机子进程，不由这一层管。

**插件子进程**：子进程拿不到回调，只能拿环境变量。策略启用时 harness 在 `127.0.0.1:0` 起一个
只监听本机的策略代理，注入 `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`（大小写各一份）并清空
`NO_PROXY`——继承来的 `NO_PROXY`（开发机上常是 `*`）正是绕过策略的通道。插件清单或 profile
自带的 `HTTP_PROXY` 会被覆盖：策略要让插件绕得过去就不叫策略。

| 平台 | 覆盖 | 说明 |
|---|---|---|
| macOS | 代理环境 + seatbelt | `--sandbox-plugins` 且关闭网络时，seatbelt 拒绝子进程的每个网络 syscall |
| Linux | 代理环境 + landlock/seccomp | 同上，由 Landlock + seccomp 拒绝网络 |
| Windows | 只有代理环境 | 没有 OS 网络沙箱：忽略 `HTTP_PROXY` 的插件不受约束 |

**不假装**：代理环境是「请求」不是「边界」。`harness doctor` 的 `plugin-egress` 一行说明当前
平台能做到什么：Windows 是 `[warn]` + `no OS network confinement`；沙箱打开时注明是「拒绝全部
网络」而不是「按域名放行」——OS 层没有按域名放行的机制。

**实测**：策略拒绝发生在请求发出**之前**（测试断言本地测试服务器/计数拨号器零命中）。解析失败
直接让运行启动失败——带着错的reach跑比不跑更糟。

## 2. 密钥（[secret/](../secret/)）

配置文件里不该有密钥：它会被备份、被屏幕共享、被提交。`secret://` 让文件只写**来源**：

| 形式 | 说明 |
|---|---|
| `secret://env/NAME` | 环境变量；未设置即报错 |
| `secret://file/~/path` | 文件内容（去掉行尾换行），权限自负 |
| `secret://cmd/op read op://Vault/item` | 执行命令取回（15s 超时），走 `/bin/sh -c` |
| `secret://keychain/service-name` | macOS `security find-generic-password -s … -w` |

配置里 `api_key` 与 `web.search.api_key` 两处会解析；不是 `secret://` 的值原样通过，所以
「全部凭据都过一遍」是安全的调用方式。

**解析发生在 provider 构建之前**，之后它和明文写死的 key 没有区别。

**脱敏**：每个解析出来的值都进 `secret.Redactor`（长度 < 8 的忽略，避免把普通词替换掉；
最长值优先，避免「短值先替换把长值切碎」）。Redactor 挂在三处：

- `--mode json` 与 serve 的事件流（`jsonout.Writer.Redact`，逐条记录写盘前替换）；
- 审计日志的 `subject`/`detail`；
- 值本身**从不**被写进审计——脱敏是兜底，不是第一道防线。

**已知边界**：脱敏是字符串替换。经过转义、分片或 base64 的值捕不到；真正的保证来自
「凭据不落盘」（审计不记录参数与提示词，见 [observability.md](observability.md)）。

## 3. 供应链：SBOM（[plugins/sbom.go](../plugins/sbom.go)）

```bash
harness plugin sbom                 # stdout
harness plugin sbom -o sbom.json    # 0600 写文件
harness plugin sbom -root /path     # 指定插件根
```

```json
{"schema_version":1,"format":"harness-plugins/1","generated_at":"…","root":"…",
 "components":[{"type":"harness-plugin","name":"demo","version":"1.0.0",
                "tree_digest":"…","artifact_sha256":"…","source":"…",
                "publisher":"acme","signer_key_id":"ed25519:…",
                "dependencies":{"x":"^1.0.0"},"installed":true}],
 "skipped":0}
```

来源是已有的 `plugins.lock.json`：树摘要、artifact 摘要、来源、发布者、签名 key、
依赖边；`installed=false` 表示锁里有、目录已不在（`skipped` 计数）。缺锁 → 空清单而不是
错误。

## 4. 供应链：吊销与防回滚（[plugins/supply.go](../plugins/supply.go)）

```json
// <plugin root>/revoked.json —— 默认位置 ~/.harness/plugins/revoked.json
{"schema_version": 1, "plugins": [
  {"name": "demo", "versions": ["1.0.0"], "reason": "credential leak"},
  {"name": "bad-all", "reason": "compromised"},
  {"name": "keyed", "publisher_key_id": "ed25519:…", "reason": "key rotated"}
]}
```

- **版本吊销**：`versions` 精确匹配；**留空表示整插件作废**（这正是「这个插件被攻陷」的样子）。
- **密钥吊销**：`publisher_key_id` 让用该 key 签名的**所有版本**作废，不用逐版本点名。
- 检查发生在**下载之前**：一次文件读，而不是一次下载。安装时默认读取 `revoked.json`，
  运维写文件即生效，不需要开关。
- `doctor` 会把「已安装但事后被吊销」列为 **fail**——装上了不等于还能用。
- 文件损坏/版本不支持 → **报错**而不是当作空列表：静默失效的吊销列表比没有更危险。

**防回滚**：安装版本低于 lock 记录的版本时拒绝，除非显式 `-plugin-allow-downgrade`。
降级是攻击者撤销安全修复的方式，所以它必须是一个显式决定，而不是默认行为。

```bash
harness -plugin-install demo@1.0.0                      # 被 ≥1.1.0 锁定时失败
harness -plugin-install demo@1.0.0 -plugin-allow-downgrade   # 显式接受降级
harness -plugin-install demo@1.0.0                      # revoked.json 命中时仍然失败
```

吊销列在本地而不是签名的远端 feed：**断网时恰恰是需要吊销的时候**。想用远端源的运维可以
用 cron 把 feed 落成这个文件。

## 5. 模型白名单（[llm/guard.go](../llm/guard.go)）

「这个部署只准调用某一个模型」是**硬约束**，不是路由偏好：

```json
{"model": "deepseek-v4.1-flash", "model_allowlist": ["deepseek-v4.1-flash"]}
```

- **空 = 不限制**（历史行为一字不改）；**非空 = 只允许列出的模型，其它一律在发出请求前拒绝**。
- 拦截点在 `llm.Provider` 装饰器里（`llm.NewGuarded`），由模型 registry 在构建每个 provider 时套在最外层，
  所以主 agent、`/model` 切换、fallback resolver、子代理、压缩、初始计划、记忆抽取、eval judge 共用一个检查点。
- **fail-closed**：未命中返回 `llm: model "gpt-6-luna" is not in the allowlist (allowed: deepseek-v4.1-flash)`，
  被拒请求既不进 recorder/replay，也不进网络（测试断言假 provider 零调用）；**空模型 id 同样拒绝**，
  不让 provider 用自己的默认模型兜底。
- `routing.primary` / `fallbacks` / `utility_model` 越界在**加载时**报错；被 `-model`/profile 选中的最终模型
  在启动前校验；eval 子进程的隔离配置继承白名单。测试：`go test ./llm/ ./config/ -run 'Guard|Allowlist'`。

## 6. 文件工具的路径边界：工作区可读写 + 已加载的 skill 目录只读（[tools/fs.go](../tools/fs.go)）

文件工具不是「模型想读哪就读哪」。本地运行（以及容器/SSH 运行）的 `read` / `write` /
`edit` / `process` 都锁在本次运行的**工作区**里：`runtime/runtime.go` 先算
`toolRoot := toolRootFor(exec, workdir)`，越界路径得到
`path … is outside the delegated workspace …`（PR #38）。这是对的，但它和「skill 渐进披露」
撞在一起：系统提示只给出 skill 的 `<location>`，模型必须用 `read` 去打开 `SKILL.md`
（[docs/prompts-and-skills.md](prompts-and-skills.md)），而 skill 目录大多在工作区外——
`~/.harness/skills`、`~/.agents/skills`、工作区上级的 `.agents/skills`、profile/pack 指定的
目录（[skills/dirs.go](../skills/dirs.go)）。结果 #38 之后本地运行**所有全局 skill 和 pack
skill 都读不到**。R5-1 的修法是给**只读工具**加一组额外根，而不是把规则放松：

| 工具 | 可读 | 可写 |
|---|---|---|
| `read` | 工作区 + 本次**实际加载成功**的 skill 目录 | — |
| `document`（只读，共用同一解析函数） | 同上 | — |
| `write` / `edit` | 工作区 | 工作区 |
| `grep` / `repo_map` / `apply_patch` | 工作区（代码根） | 工作区 |
| `process` | — | 工作区 |

- **额外根是什么**：`runtime/skills.go` 里 `skillSetup.dirs`——**真正产出了 skill 的那些目录**。
  没加载到 skill 的目录不进去；一个 skill 都没加载的 profile 目录也不进去；`$HOME` 本身、
  `~/.harness` 配置目录、被信任决策挡掉的**项目** skill 目录同样不进去。所以它不等于
  「把整个家目录放开」，也不等于「把 skill 搜索路径全放开」。
- **怎么传**：`loadSkills` 在工具构建**之前**执行（`runtime/runtime.go` 的 skills 小节），
  `skillReadRoots(exec, skills.dirs)` 把它交给 `tools.NewReadToolWithReadRoots` 与
  `tools.NewDocumentToolWithReadRoots`。空列表时这两个构造器与旧行为完全一致。
- **符号链接**：额外根走的是工作区**同一套** `resolveWorkspacePath` / `resolveSymlinkPath`
  规则——先 `EvalSymlinks` 解析真实路径，再 `filepath.Rel` 判断包含。skill 目录里放一个指向
  `/etc`、`$HOME` 或任何其他位置的软链，照样被拒；软链指回根内则和普通文件一样可读。
  容器/SSH 执行器仍用词法包含（宿主的软链说明不了远端文件系统）。
- **远程执行器（docker/ssh）维持现状**：skill 文件在**宿主机**上，而 `read` 的字节来自
  执行器（容器里或远端主机）。R5-1 **不**给远程运行加额外根——那等于让工具绕过执行器去读
  第二个文件系统；也没有把 skill 拷进容器。因此远程运行的 skill 依然「系统提示里有位置、
  `read` 打不开」，与本条修复前一致，只是现在写进了文档而不是静默失败。
- **边界（本层不管什么）**：`bash` 仍然能写到工作区外（`echo > /tmp/x`），#38 与 R5-1 都只
  约束**文件工具**。进程级边界由权限层与 OS 沙箱负责（[permissions.md](permissions.md)）；
  需要更强约束时打开沙箱，而不是指望路径解析。
- **子代理（委派任务）沿用同一组根**：子代理的 system prompt 就是父运行的
  （`parentCfg.SystemPrompt + subagentPrompt(...)`），`<available_skills>` 与每个
  `<location>` 一并继承，所以它的 `read` / `document` 拿到的是**同一个** `skillReadRoots(...)`
  结果：`runtime/runtime.go` 把它交给 `subagentRuntime`，`replaceAgentTools` 用
  `tools.NewReadToolWithReadRoots` / `tools.NewDocumentToolWithReadRoots` 重建这两个工具
  （[runtime/subagents.go](../runtime/subagents.go)）。放宽的只有这两个只读工具：
  `write`、`edit`、`apply_patch`、`bash` 仍然只认子代理自己的委派工作区（共享工作区或独立
  worktree），约束没有跟着放宽。父运行用远程执行器时 `skillReadRoots` 仍是空列表，子代理
  因此和主代理一样读不到宿主机上的 skill。R5-1 之后这里曾留下「看得到、读不到」的缺口，
  R5-5 补上；回归测试见 `runtime/subagents_skill_roots_test.go`。
- **没覆盖（同一张卡里不扩）**：`mcp-serve` 的 **resources** 层仍走 `ResolveToolPath` 的
  工作区规则（skill 在 MCP 里以 **prompts** 暴露，服务端自己读 SKILL.md，不经 resources）。
- **实测**：`go test ./tools/ -run 'ReadRoots|WorkspaceOnlyRule|HonoursReadRoots'`、
  `go test ./runtime/ -run Skill`（含子代理的 `SubagentReadsLoadedSkill|SubagentReadRoots|SubagentSkillRoots`）。
  修复前 skill 目录读不到、修复后可读，两次输出见 PR 报告。

## 7. Windows：0600 不等于「只有你能读」

这一节写的是**事实**，不是拍板。原因：`go test ./...` 在 GitHub 的 `build (windows-latest)`
上有 9 条权限位断言失败（`mode = 666, want 0600`、`blobs dir perm = 777, want 0700` 一类，清单见
[verification-status.md](verification-status.md) 第四节），它们指向同一个产品事实，而不是测试写法。

**机制**：Go 的 `os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)`、`os.MkdirAll(path, 0o700)`、
`os.Chmod(path, 0o600)` 在 Windows 上都不设置 ACL——权限位参数被忽略，`os.Chmod` 只能翻转
只读位，`os.Stat().Mode().Perm()` 恒为 `0666`（目录 `0777`）。NTFS 的访问控制走 DACL，
和 POSIX mode 是两套东西，Go 标准库没有做这层映射。

**后果**：本项目里所有按 0600/0700 写「私有文件」的地方，在 Windows 上都不是私有的——
同一台机器上的**其他账户**可以读到：

| 位置 | 写的权限 | Windows 上的实际效果 |
|---|---|---|
| 审计日志（`audit/`） | 0600 | 0666，同机其他账户可读 |
| 会话 `.jsonl` 与 blobs（`session/`） | 0600 / 0700 | 0666 / 0777 |
| `secret` 解析出的临时材料（`secret/`） | 0600 | 0666 |
| SBOM 与插件私钥（`plugins/sbom.go`、`cmd/plugin-registry-sign`） | 0600 | 0666（「拒绝覆盖」用的是 `O_EXCL`，与权限位无关，Windows 上照常生效） |
| 工作流状态、知识库分块缓存、artifact store | 0600 | 0666 |

实际能挡住别人的只有**目录的默认 ACL**：文件继承所在目录的 ACE。也就是说隐私性取决于用户把
`%USERPROFILE%`、工作区放在哪个卷/目录，而不是取决于代码里那个 `0o600`。

**这一层不管什么**：它不影响第 6 节的路径边界（能不能读是路径问题），也不影响第 2 节的密钥脱敏。
它只影响「谁能从文件系统层面读到这些文件」。

**已选第 1 条（R6-15）**：文档写明 Windows 上 0600/0700 只是尽力而为；测试在 Windows 上只跳过权限位那一行断言，其余断言照跑（`TestFilePermissions` 一类整条只测权限位的用例才整条跳过）。需要真正私有时，把 `%USERPROFILE%\.harness` 和工作区放在只有自己能访问的目录，或用 EFS / BitLocker。第 2 条留作后续，需要时单独立项。

**同类事实：可执行位**。Windows 没有可执行位（是否可执行看扩展名，见 R6-11），插件目录摘要（`plugins/archive.go` 的 `treeDigest`）在 Windows 上因此不会随 `chmod +x` 变化；内容、路径的篡改照样能检出。

两条路（第 1 条已做）：

1. **文档写明 + 测试按平台跳过**：承认 Windows 上 0600 是尽力而为，需要真正的私有请用 NTFS
   ACL、EFS 或加密卷；`runtime.GOOS == "windows"` 时权限位断言跳过。成本≈0，今天就能做。
2. **改用 ACL**：Windows 分支用 `golang.org/x/sys/windows` 设置只含当前用户 + SYSTEM 的 DACL
   （并处理从父目录继承来的 ACE），其余平台维持 POSIX mode。这是真正的修复，但要新增依赖、
   改所有写入点，且要一套 Windows 专属测试——按包拆成单独的工作项，不塞进文档 PR。

在此之前，**文档里不要出现「Windows 上这些文件是私有的」这种说法**；上表就是当前的真实边界。

## 还没做（写清楚，不假装有）

- ~~吊销列表与防回滚~~：已实现（见第 4 节）。仍未做：吊销列表的**签名来源**（本地文件由
  运维负责）、SBOM 与吊销的联动（例如自动列出「锁里有、但已被吊销」的项——doctor 做了，
  SBOM 没做）。
- **提示注入红队套件**（`evals/safety`）：没有模型 key 时只能验证任务定义合法，无法验证
  行为，所以这轮没有加空壳任务来充数。
- 出网策略覆盖 MCP HTTP 与插件子进程的**代理感知**流量；不覆盖：忽略代理环境变量的插件、
  非 HTTP(S) 协议（裸 TCP）、以及 stdio MCP server 自己发的请求（后者的兜底是 `sandbox` 的
  `allow_network`）。
- `secret://cmd` 会执行配置里的命令：信任边界与验证命令相同——配置文件是用户的输入。

## 测试

```bash
go test ./egress/                     # 规则、通配、deny 优先、URL/主机解析、非法规则
go test ./egress/ -run Proxy          # 策略代理：拒绝先于拨号、放行、NO_PROXY 清空
go test ./runtime/ -run Egress        # 装载、hook、请求前拦截（服务器零命中）、插件代理环境
go test ./mcp/ -run HTTP              # HTTP 传输：拨号前/重定向/每请求校验，计数拨号器零命中
go test ./cmd/harness/ -run PluginEgress   # doctor 的「插件出网约束」覆盖说明
go test ./secret/                     # env/file/cmd 解析、redactor、最长优先、字节级脱敏
go test ./config/ -run ResolveSecrets # 解析与失败不半应用
go test ./llm/ -run 'Guard|Allowlist'  # 白名单：放行、拒绝（零调用）、空模型、空白名单回归
go test ./config/ -run Allowlist      # 路由越界在加载时报错；空白名单保持原行为
go test ./plugins/ -run SBOM          # 清单构建、签名事实、缺锁
go test ./cmd/harness/ -run TestPlugin
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「安全治理：出网、密钥、供应链（[egress/](../egress/)、[secret/](../secret/)、[plugins/sbom.go](../plugins/sbom.go)、[docs/security.md](security.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 安全治理：出网、密钥、供应链（[egress/](../egress/)、[secret/](../secret/)、[plugins/sbom.go](../plugins/sbom.go)、[docs/security.md](security.md)）

```json
{"egress": {"allow": ["docs.python.org", "*.github.com"], "default": "deny"},
 "api_key": "secret://env/ANTHROPIC_API_KEY"}
```

**出网**：域名 allow/deny，`*.x` 匹配子域、deny 优先、默认 allow（白名单模式写
`default:"deny"`）。策略在请求发出**之前**生效（测试断言本地服务器零命中），且覆盖每一次
重定向跳转和知识库的 URL 摄入——两者共用一个对象，没有「webfetch 关了 ingest 还开着」的缝。
地址层防护（loopback/私网/云元数据）仍由 `web` 的拨号检查负责：策略管名字，拨号管地址。

**密钥**：`secret://env|file|cmd|keychain` 让配置文件只写来源。解析出的每个值都进
`secret.Redactor`（<8 字节忽略、最长优先），挂在 `--mode json`/serve 事件流和审计日志上；
值本身从不进审计。**脱敏是兜底不是防线**：真正的保证是凭据不落盘。

**供应链**：`harness plugin sbom` 从 `plugins.lock.json` 输出清单（树摘要、artifact 摘要、
来源、发布者、签名 key、依赖边、`installed`）。**未做**：吊销列表、防回滚、红队套件——
[docs/security.md](security.md) 里逐条写明。
