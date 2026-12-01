# 结构化输出

后台调用需要的是数据，不是散文：评测 judge 要一个 `{pass, reason}`，初始计划要一组
步骤。只靠提示词写「请返回 JSON」时，模型可能加解释、漏字段或把布尔写成字符串，
调用方只能靠脆弱的字符串截取。结构化输出把契约前移到 provider：能用原生约束就用，
不能用就退回提示词，解析和校验始终在本地执行，失败还有一次定向修复。

## 协议

`llm.ChatRequest.ResponseSchema`：

```go
type ResponseSchema struct {
    Name   string         // 默认 structured_output；OpenAI 的 schema 名、Anthropic 的工具名
    Schema map[string]any // JSON Schema（jsonschema 子集）
    Strict bool           // OpenAI strict 模式；默认 false
}
```

| Provider | 线上字段 | 结果读取 |
|----------|----------|----------|
| OpenAI 兼容 | `response_format: {"type":"json_schema","json_schema":{name,schema,strict}}` | 文本里的 JSON |
| Gemini | `generationConfig.responseMimeType: "application/json"` + `responseSchema` | 文本里的 JSON |
| Anthropic | 合成 `structured_output` 工具（`input_schema` 即目标 schema）+ `tool_choice: {"type":"tool","name":...}` | `tool_use` 的参数 |

Gemini 的 `Schema` 是 OpenAPI 子集，类型用 proto 枚举名（`OBJECT`、`STRING`），所以
标准 JSON Schema 会先转换：保留 `type` / `properties` / `required` / `items` / `enum`
/ `description` / `format` / `minimum` / `maximum` / `minItems` / `maxItems` 等结构
字段，丢弃 `additionalProperties`、`pattern`、`$schema` 及混合类型的 `enum`。被丢弃
的约束仍由本地校验执行。

Anthropic 的强制工具与 extended thinking 不兼容：结构化请求会关闭 thinking，保证
格式约束生效（后台调用本来也不需要推理预算）。`CompleteJSON` 也同时接受「文本 JSON」
和「唯一一个 tool_use」两种形态，所以网关行为差异不会漏判。

## 网关降级

部分 OpenAI 兼容网关只支持 `json_object` 或完全不支持 `response_format`。请求被拒
（4xx 且错误文本命中 `response_format` / `json_schema` / `structured_output` 等）
时，`CompleteJSON` 去掉原生字段重试一次，仅靠提示词约束 + 本地解析 + 修复。只降级
一次；配额、鉴权类错误不会命中该模式，原样返回。

能力过滤（P1-6）也已接入：请求带 `ResponseSchema` 且模型在目录里显式声明
`structured_output: false` 时，Agent 降级链会跳过该候选；未声明视为支持。

## CompleteJSON

```go
usage, err := llm.CompleteJSON(ctx, provider, req, schema, &out)
```

1. 复制请求，追加一条用户消息，把 schema 以 JSON 文本写进对话。无论 provider 是否
   支持原生字段，模型都能看到目标；修复重试和历史重放也依赖它。
2. 设置 `req.ResponseSchema`，关闭 thinking，调用 provider 并收集流。
3. 取答案：唯一 `tool_use` 的参数，否则从文本里提取第一个完整 JSON 值（容忍
   ```json 围栏和前后说明）。
4. `jsonschema.Validate` 先校验结构，再 `json.Unmarshal` 到 `out`——字段名或类型
   错误会变成模型能理解的 schema 错误，而不是 Go 的 unmarshal 报错。
5. 解析或校验失败 → **一次**修复重试：把模型原始输出作为 assistant 消息、具体错误
   作为 user 消息再请求一次。两次都失败返回 `ErrStructuredOutput` 包装的错误，包含
   两次原因。
6. 传输/网络错误不修复，直接返回；返回的 `Usage` 汇总两次调用的 token。

`out` 可以是任意可 JSON 解码的类型；schema 与 struct 的字段名必须一致，校验通过后
解码不会失败（除非调用方传了不兼容的类型）。

## 首批使用方

**评测 judge**（`eval/run.go`）：schema 固定为 `{pass: boolean, reason: string}`，
`additionalProperties: false`。判分失败会报告 `judge: ...` 的具体原因（两次解析失败、
provider 错误等），不再把模型原文截断后当作「不是 JSON」糊弄过去。

**初始计划**（`runtime/plan.go`）：会话第一次用户运行前，若 todo 工具激活且当前分支
计划为空，调用 `utility_model`（未配置用主模型，解析失败回退主模型）生成 2–8 步计划，
规范化成 `t1..tN`（状态 pending，优先级非法时回落 medium），写入 session 并发
`todo_update` 事件。模型通过已有的 `<todo_state>` 尾巴看到计划。

- 已有计划（哪怕全部完成）不会覆盖：那是在进行中的工作，由模型用 todo 工具调整。
- 生成失败只打一行 stderr 警告，运行照常开始。
- `planning.enabled=false`（config 或 profile）关闭预生成，todo 工具本身仍可用。

## 费用与报表

- 计划生成与摘要、judge 一样属于后台调用，**不计入** Agent 单次运行的 USD 预算
  （`max_usd_per_run`）；它在用户回合开始前发生，不进入对话历史。
- judge 的 `Usage` 当前不进入评测报表，保持「评测成本 = 被测运行成本」的口径。
- 结构化输出没有新增事件类型；计划生成复用 `todo_update`，judge 结果仍只出现在
  `CheckResult`。

## 限制与验收

确定性测试覆盖：

- 合法 JSON 一次通过、字段类型错误触发一次修复、两次失败返回明确错误；
- 文本夹带说明/代码围栏时能提取；Anthropic tool_use 形态；
- 网关拒绝 `response_format` 时自动退回提示词模式；传输错误不触发修复；
- 三家 provider 的 wire 字段（OpenAI `response_format`、Gemini schema 转换、
  Anthropic 合成工具 + `tool_choice`）；
- 计划为空才生成、已有计划不覆盖、todo 未激活不生成、失败不阻断运行；
- 计划走 utility 模型、解析失败回退主模型、写入 session 并发出 `todo_update`。

真实模型验收（各 provider 结构化输出命中率、修复成功率、网关降级覆盖率）仍需要
对应 key 和真实流量，当前环境无法验证，不能声称已完成。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「结构化输出（[llm/structured.go](llm/structured.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 结构化输出（[llm/structured.go](llm/structured.go)）

需要模型返回确定 JSON 的地方（评测 judge、初始计划生成）不再只靠提示词：
`ChatRequest.ResponseSchema` 会把 JSON Schema 送到 provider 原生约束——OpenAI
用 `response_format: json_schema`，Gemini 用 `response_schema`，Anthropic 用
强制工具调用（合成 `structured_output` 工具 + `tool_choice`）。网关不支持原生
字段时自动退回提示词约束，解析与校验仍在本地执行。

`CompleteJSON` 在解析或校验失败后做**一次**修复重试：把模型自己的输出和具体错误
发回去再要一次；两次都失败才返回明确错误。校验复用工具参数同一套 JSON Schema
子集（[jsonschema](jsonschema/validate.go)），不再维护两份规则。

初始计划在会话第一次用户运行时生成：todo 工具激活且当前分支计划为空才调用，走
`utility_model`，生成 2–8 步写入计划并发 `todo_update` 事件；失败只告警，不阻断
运行。`planning.enabled=false` 可关闭。语义与限制见
[docs/structured-output.md](docs/structured-output.md)。
