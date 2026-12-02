# 可观测与审计：看得见，也查得到

遥测回答「多快、多贵、多频繁」，审计回答「**谁**允许了这件事」。问题不同，要求也不同：
遥测可以采样、聚合、丢弃；审计条目是「某个决定确实发生过」的证据，写不进去就是损失。

这一层有三件东西：

1. **两套词汇**：harness 自己的 `pi.harness.*` 与 OpenTelemetry GenAI 约定并存。
2. **审计日志**：按大小轮转的追加写 + 跨文件哈希链，`harness audit verify` 能指出第一处断裂。
3. **轨迹查看器**：`harness trace` 把 JSONL 事件流变成一页自包含 HTML。

## 1. 两套词汇（[telemetry/genai.go](../telemetry/genai.go)）

同一个 span 同时带两套属性：

| 含义 | harness 词汇 | GenAI 约定 |
|---|---|---|
| 提供方族 | `pi.harness.provider` | `gen_ai.system` |
| 请求模型 | `pi.harness.model` | `gen_ai.request.model` |
| 操作 | （span 名） | `gen_ai.operation.name`（`chat` / `execute_tool`） |
| 输入 token | `pi.harness.usage.input` | `gen_ai.usage.input_tokens` |
| 输出 token | `pi.harness.usage.output` | `gen_ai.usage.output_tokens` |
| 工具名 | `pi.harness.tool` | `gen_ai.tool.name` |

为什么两套都留：`pi.harness.*` 是既有的、被测试和 dashboard 依赖的词汇；`gen_ai.*` 让
认识 OTel 约定的后端（Grafana、Langfuse、各家 APM）不用映射表就能画模型与 token 面板。
**新增属性是加法**，不是替换——测试同时断言两套都在。

不发的键也写清楚了：`gen_ai.response.model`（只有网关会报）、`gen_ai.tool.call.id`
（当前面板不用的高基数）、`gen_ai.agent.name`（用 `pi.harness.profile` 已有）。它们作为
常量保留，需要时接上。schema 测试会检查**所有实际发出的 gen_ai 键都在 schema 里声明**，
所以脱敏策略与文档不会漏掉它们。

## 2. 审计日志（[audit/](../audit/)）

```text
~/.harness/audit/
  audit.jsonl          （活动文件；目录 0700，文件 0600）
  audit.000001.jsonl   （第 1 代，较旧）
  audit.000002.jsonl   （第 2 代，较新）
  audit.jsonl.lock     （跨进程追加锁的载体，0 字节，不是日志的一部分）
```

活动文件写满 `max_file_bytes` 后轮转为 `audit.000001.jsonl`、`audit.000002.jsonl`……
编号越大越新；活动文件永远是最后一份。同一个目录下按编号读取，就是完整时间顺序。

```json
{"seq":2,"at":"2026-11-30T20:46:37.979Z","kind":"trust","subject":"/work/proj",
 "action":"untrusted","detail":"no resources",
 "prev":"adfe75…","hash":"e0f5aa…"}
```

| 字段 | 含义 |
|---|---|
| `seq` | 从 1 开始的序号，必须连续 |
| `kind` | `permission` / `tool` / `plugin` / `trust` / `session` |
| `subject` | 工具名 / 插件名 / 项目路径 / 会话 id |
| `action` | `allow`/`deny`/`approved`/`declined`、`ok`/`error`/`blocked`、`load`、`trusted`/`untrusted`、`start` |
| `detail` | 规则原因、退出码、加载来源；不含参数、提示词、文件内容 |
| `prev` / `hash` | 哈希链 |

**哈希链覆盖**：`seq|at|kind|subject|action|detail|prev` 用 `\x1f` 连接后 SHA-256。
改一行、删一行、换顺序，后面每一条都对不上。

**跨文件锚点**：轮转发生时先关掉活动文件、把它改名为下一代，再新建活动文件；新文件
第一条记录的 `prev` 就是上一文件末条记录的 `hash`。`seq` 跨文件连续，所以 `verify`
读的是「所有代 + 活动文件」拼起来的一条链，而不是每个文件各自从 1 开始的链。轮转在
写锁内完成：一个 `Log` 调用最多触发一次轮转，并发写不会出现两条记录各自轮转一次。

**多进程并发写同一日志是安全的**：每次追加前先对 `audit.jsonl.lock` 取排他文件锁
（unix 用 `flock`，windows 用 `LockFileEx`），锁一直覆盖「读尾部 → 算 `seq`/`prev` →
轮转判断 → 写入 → `fsync` → 解锁」整段；拿到锁后按活动文件的大小与 inode 判断是否被
别的进程写过，变了就重读尾部条目刷新 `seq`/`prev`/`size`（没变就跳过，不重读整个文件），
所以并行跑评测（多个 harness 进程）不会再出现重复 `seq`。锁文件与日志同目录、不参与
轮转、也不被 `verify` 当作一代读取。边界：Solaris / AIX / js / plan9 没有可用的文件锁
（标准库没有 `syscall.Flock`），这些平台上不提供跨进程串行化——不是「假装有」。

**打开即校验**：`Open` 先按顺序读全量（所有代 + 活动文件）并验证链，链断了就拒绝继续
写——往一条已经断掉的链上追加，等于把断裂藏起来。`Verify` 报告 `broken_at`（全局
`seq`）、`broken_file`（哪个文件）与原因（序号跳跃 / prev 不匹配 / 内容与哈希不符），
`files` 列出该日志的全部代文件。

`keep_files` 剪掉最老的一代后，保留段仍可验证：最老保留记录成为锚点，结果里
`pruned: true`、`first_seq > 1`，它指向的已删历史无法再核对（就像整份日志被删掉一样，
属于证据缺失，不是链断）。

这是**篡改证据**，不是**篡改免疫**：有写权限的人可以重写整个文件。它能做的是让安静的
改动在 `harness audit verify` 面前显形。

### 谁在写

| 来源 | 触发 | 记录 |
|---|---|---|
| 权限守卫 | 每次判定 | `permission`：allow / deny / ask→approved / ask→declined，带规则名与原因 |
| 工具执行 | `tool_execution_end` | `tool`：ok / error（带退出码）/ blocked（带原因） |
| 扩展装载 | Build 时 | `plugin`：user / project 两组，按名字 |
| 项目信任 | 信任判定后 | `trust`：trusted / untrusted + 判定来源 |
| 会话 | Build 成功 / 结束时 | `session`：start（`provider/model`） |

权限钩子是 `perm.Guard.OnDecision`（**数据**，不是日志文本）：解析 `Logf` 字符串来学
「守卫决定了什么」是一种脆弱的做法。

### 开关

```json
{
  "audit": {
    "enabled": true,
    "path": "~/.harness/audit/audit.jsonl",
    "max_file_bytes": 8388608,
    "keep_files": 0
  }
}
```

- `max_file_bytes`：活动文件轮转阈值，缺省 8 MiB；显式 `0` 关闭轮转，行为与旧版单文件
  完全一致。单条记录本身超过阈值时仍会写入空文件，下一次写入再轮转，避免死循环。
- `keep_files`：保留多少代旧文件；缺省或 `0` 全留，`N > 0` 时每次轮转后删掉最老的，
  只留最近 N 代。上限 10000。
- 两个字段都用指针语义区分「没写」（用默认值）与「显式 0」（关闭/全留），profile
  覆盖同样按字段合并。

默认**开启**：需要先打开才有的审计日志，往往在需要它的那一刻不在。打不开（目录不可写）
时打一行警告并**关闭本次运行**的日志，而不是让整次运行失败——磁盘问题不该拦住工作，但
也不能静默。

```bash
harness audit verify            # 默认路径；自动读取同目录所有代
harness audit tail -n 20        # 最近 20 条（跨文件）
```

## 3. 轨迹查看器（[traceview/](../traceview/)）

```bash
harness --mode json "…" > run.jsonl
harness trace run.jsonl            # 生成 run.html
harness trace - -o out.html        # 从 stdin
```

页面是**一个自包含文件**：时间线（序号 / 类型 / 时间戳 + 一行摘要）、按类型过滤、按文本
过滤、点开任意一行看原始 JSON。没有服务端、没有构建步骤、不联网。

摘要从记录自身字段提炼（`session` → id + cwd，工具 → 名字 + 错误标记，`message_update`
→ 增量文本…）。**坏行不丢**：不是合法 JSON 的行会以 `unparsed` 类型保留——恰好在出问题时，
静默丢一行的查看器最没用。

注入安全：记录里可能带模型输出，而这些记录被内嵌在 `<script type="application/json">`
块里。Go 的 JSON 编码把 `<`、`>`、`&` 转成 `\u003c` 等，测试用
`</script><script>alert(1)</script>` 断言无法逃逸。

## 已知边界

- `gen_ai.response.model` / `tool.call.id` / `agent.name` 未发出（见上）。
- 审计不含**工具参数、提示词、文件内容**；需要回放内容用 `-record`（显式、带警告）。
- 审计按大小轮转已在进程内完成；远端汇聚仍未做，需要外部 sink。
- 跨进程串行化只在实现了文件锁的平台成立：windows 走 `LockFileEx`（**只做过交叉编译
  vet，没有在真实 windows 上跑过测试**），Solaris / AIX / js / plan9 没有实现，这些平台
  上并行进程仍可能写出重复 `seq`。锁也只约束走 `audit` 包的写入者：绕过它直接写文件的
  程序照样能破链。
- `keep_files` 剪掉的最老前缀无法再核对（`pruned: true` 会说明这一点）；哈希链不防有
  写权限的攻击者，需要更强保证时把 `hash` 定期抄送到外部系统。
- traceview 只读 JSONL，不读会话树（`~/.harness/sessions` 的树结构另有一套格式）。

## 测试

```bash
go test ./telemetry/ ./telemetryext/     # 两套词汇、schema 覆盖、脱敏
go test ./audit/                         # 链、续写、篡改/删除检测、断链拒绝打开、越权写入拒绝
                                         # 轮转：跨文件链、锚点、篡改定位、并发写、0 关闭、keep 裁剪
                                         # 多进程：两个 Logger 同文件、锁内刷新、轮转 + 并发不破链
go test ./runtime/ -run Audit            # 权限/工具/扩展接线与隐私边界
go test ./traceview/                     # 解析、摘要、注入安全、空轨迹
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「可观测与审计：两套词汇、一条链、一页轨迹（[telemetry/genai.go](../telemetry/genai.go)、[audit/](../audit/)、[traceview/](../traceview/)、[docs/observability.md](observability.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 可观测与审计：两套词汇、一条链、一页轨迹（[telemetry/genai.go](../telemetry/genai.go)、[audit/](../audit/)、[traceview/](../traceview/)、[docs/observability.md](observability.md)）

遥测回答「多快多贵」，审计回答「**谁**允许了这件事」。同一个 span 现在同时带
`pi.harness.*` 与 OpenTelemetry GenAI 的 `gen_ai.system` / `gen_ai.request.model` /
`gen_ai.usage.*` / `gen_ai.tool.name`——既有 dashboard 不动，认识 OTel 约定的后端也不用
映射表。实际发出的每个 gen_ai 键都在 schema 里声明（有测试盯着脱敏与文档）。

审计日志（`~/.harness/audit/audit.jsonl`，默认开启）是追加写 JSONL + 哈希链：权限判定
（allow/deny/ask→approved/declined）、工具结果（ok/error/blocked）、插件装载、项目信任、
会话起止。改一行、删一行、换顺序，后面每条都对不上；`Open` 先验链，断了就拒绝继续写——
往断链上追加等于把断裂藏起来。`harness audit verify` 指出第一处断裂。**篡改证据，不是
篡改免疫**：有写权限者能重写全文件，文档写明了。

```bash
harness trace run.jsonl     # JSONL 事件流 → 自包含 HTML：时间线/按类型过滤/点开原始记录
```

坏行不丢（标 `unparsed`）；记录内嵌在 `<script type="application/json">` 里，用
`</script><script>alert(1)</script>` 断言过无法逃逸。细节见 [docs/observability.md](observability.md)。
