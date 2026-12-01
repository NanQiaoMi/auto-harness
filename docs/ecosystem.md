# 生态：榜单与 skill 草案

路线图里「生态」是持续项。这一轮落地两件能在本机验证、且不依赖模型 key 的事：
**把多次评测汇总成榜单**，以及**把一次成功的运行变成一份可审阅的 skill 草案**。

## 0. pack 发现（[pack/index.go](../pack/index.go)）

```bash
harness pack index packs -o index.json
harness pack search cod -index index.json
harness pack search -index index.json -domain ops
harness pack search -index index.json -tag csv -json
```

- **索引**只装检索需要的元数据：名字、版本、domain、描述、profile、`requires`、来源。
  `pack index` 扫描你给的目录（一层深），跳过坏 pack、按名字去重、按名字排序。
- **排序可解释**：名字精确 100 > 前缀 80 > 包含 60 > domain 40 > 描述 20 > 标签 10；同分
  按名字稳定排序，所以同一个查询永远同一个顺序。
- 索引可以从**文件**或 **https** 读取；明文 HTTP 只允许 loopback（与插件 registry 同规则）。
  `HARNESS_PACK_INDEX` 可作为默认来源。
- 安装仍走已有的 `pack install <目录|registry 条目>`（复用插件 registry、签名与 lock）：
  索引负责「找到」，安装负责「拿到」。

## 1. 榜单（[eval/board.go](../eval/board.go)）

```bash
harness eval matrix -root packs -report a.json     # 配置 A
harness eval matrix -root packs -report b.json     # 配置 B
harness eval board -reports a.json,b.json -labels "sonnet,opus" -markdown board.md
```

```text
| rank | candidate | pass rate | held-out | tasks | cost USD | USD per pass |
| 1 | opus   | 90.0% | 50.0% | 10 | 4.0000 | 0.4444 |
| 2 | sonnet | 80.0% | 50.0% | 10 | 2.0000 | 0.2500 |

Best pass rate: **opus**; cheapest per passed run: **sonnet**.
```

排序规则：**成功率优先，其次每次通过的成本**。只报第一名会把「贵五倍换一个点」藏起来；
榜单把两件事都摆出来，结论让读者自己下。held-out 率与 public 率并排显示——只在调过的
任务上赢的配置会露馅。

## 2. skill 草案（[skilldraft/](../skilldraft/)）

```bash
harness --mode json "…" > run.jsonl
harness skill draft run.jsonl -o ~/drafts/fix-flaky.md
```

草案里只有**运行里真的发生过的事**：

- `When to use` ← 第一条 user 消息（裁剪到 400 字符）；
- `Steps` ← 工具调用序列（去重、上限 12 条，命令只取首行）；
- `Verification` ← **退出码为 0** 的命令；
- `Draft notes` ← 没能推导出来的部分（没有 user 消息、没有成功命令、结尾总结）。

**不安装**。skill 是给模型的指示，一个未经审阅就落进 `~/.harness/skills/` 的生成文件，
等于有人在没人读过的情况下教模型做事。CLI 只写文件并打印「review these before installing」。

## 3. Agent-to-Agent（最小子集，[serve/a2a.go](../serve/a2a.go)）

```bash
curl -H 'Authorization: Bearer …' http://127.0.0.1:8080/.well-known/agent.json
curl -X POST -H 'Authorization: Bearer …' -d '{"jsonrpc":"2.0","id":1,
  "method":"message/send","params":{"message":{"role":"user","parts":[{"text":"say hi"}]}}}' \
  http://127.0.0.1:8080/a2a
curl -X POST -d '{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":{"id":"…"}}' …/a2a
```

| 部分 | 行为 |
|---|---|
| 能力卡 | `/.well-known/agent.json`：名字、描述、`url: /a2a`、两条 skill（coding-task / ops-triage）、`capabilities`、以及**服务端真的启用时**才出现的 bearer `securitySchemes` |
| `message/send` | 把消息的文本 part 拼成一次运行，返回 `{id, status:{state:"submitted"}}` |
| `message/stream` | 同一件事，但用 SSE 推任务状态帧（`submitted` → `working` → 终态带 artifact），10 分钟上限 |
| `tasks/get` | 读运行状态：`working` / `completed`（带一个 text artifact）/ `failed`（带错误）/ `canceled` |
| 错误 | 未知方法 `-32601`、参数问题 `-32602`、任务不存在 `-32001`、非 JSON 请求 `-32700` |

**能力卡不做假**：`streaming: true`（`message/stream` 已实现）与 `pushNotifications: false`
（推送通道没做）——调用方看卡就能选路；要 agent 自己的细粒度事件仍用 `/v1/runs/{id}/events`。

每个 A2A 任务就是一次普通运行：同一个 store、同一个事件泵、同一条审批队列（需要确认的
调用仍按 fail-closed 处理）。

**实测**：真机 `harness serve` 下，卡正确、`message/send` 返回 `submitted`、`tasks/get` 在
无 key 时返回 `failed` 且 message 是真实的 provider 401、`harness_a2a_tasks_total` 计数为 1。

## 4. 角色化团队：一步一个 profile（[workflow/](../workflow/)、[examples/workflows/maker-checker.json](../examples/workflows/maker-checker.json)）

```json
{"id": "make",  "kind": "agent", "profile": "maker",   "prompt": "实现…"}
{"id": "check", "kind": "agent", "profile": "checker", "prompt": "只评审，不动手", "depends_on": ["make"]}
{"id": "ship",  "kind": "approval", "depends_on": ["check"]}
```

工作流步骤可以带 `profile`：**角色 = 一个 agent profile**（模型、提示词、工具面、权限都可以
不同）。检查者跑在 maker 的配置上不是「第二个意见」，所以引擎要求 runner 显式支持切换
（`workflow.ProfileRunner`），不支持就**报错**而不是悄悄降级成默认 agent。

- CLI 的 runner 按 profile 懒构建并缓存 runtime，一次运行里同一个角色只建一次；
- 引擎侧用假 runner 测过「两步两个角色」与「runner 不支持时失败」；
- 示例见 `examples/workflows/maker-checker.json`（maker → checker → 人类审批门）。

## 没做（写清楚）

- **市场 UI 与评分（用户打分/下载量）没有做**：`pack index/search` 只提供目录检索，没有
  「评分」这种需要服务的字段。
- **A2A 的推送通道**：未做（能力卡如实声明 `pushNotifications:false`）。
- 角色化团队只到「工作流按步切 profile」这一层：没有常驻的角色 agent 池、没有角色间自由对话，
  也没有 A2A 的 peer-to-peer 协商。
- **榜单的真实数据**：没有模型 key，榜单只在合成报告上验证过（单测）与手工两份 JSON。
- **自动入库**：草案不写进 skill 目录，也不写进 pack；人工复制。
- 草案不判断「这个流程值得变成 skill」——它只负责把一次运行的事实摊开。

## 测试

```bash
go test ./eval/ -run 'Board'
go test ./skilldraft/
go test ./cmd/harness/ -run 'TestEvalBoard|TestSkillDraft'
```

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「生态：pack 发现、榜单与 skill 草案（[eval/board.go](../eval/board.go)、[skilldraft/](../skilldraft/)、[docs/ecosystem.md](ecosystem.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 生态：pack 发现、榜单与 skill 草案（[eval/board.go](../eval/board.go)、[skilldraft/](../skilldraft/)、[docs/ecosystem.md](ecosystem.md)）

```bash
harness pack index packs -o index.json          # 从 pack 目录生成可检索索引
harness pack search cod -index index.json        # 名字 > 前缀 > 包含 > domain > 描述 > 标签
harness eval board -reports sonnet.json,opus.json -labels "sonnet,opus" -markdown board.md
harness skill draft run.jsonl -o draft.md
```

**pack 发现**：`pack index` 扫描目录生成索引（跳过坏 pack、按名字去重），`pack search` 按
可解释的规则排序——名字精确 > 前缀 > 包含 > domain > 描述 > 标签，同分按名字稳定排序。
索引可以从文件或 https 读取（明文 HTTP 仅限 loopback，与插件 registry 同一条规则）。

**榜单**排序是成功率优先、其次**每次通过的成本**——只报第一名会把「贵五倍换一个点」藏
起来；held-out 率与 public 率并排，只在调过任务上赢的配置会露馅。

**skill 草案**只写运行里真的发生过的事：user 请求 → `When to use`，工具调用序列 →
`Steps`（去重、上限 12），**退出码为 0** 的命令 → `Verification`，推导不出来的部分进
`Draft notes`。**不安装**：skill 是给模型的指示，未经审阅就落进 `~/.harness/skills/`
等于有人没读过就教模型做事；CLI 只写文件并提示 review。**未做**：pack 搜索/市场 UI、
A2A、真实榜单数据（无 key）。细节见 [docs/ecosystem.md](ecosystem.md)。
