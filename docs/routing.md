# 模型路由与降级

一次运行不该因为主模型配额耗尽、下线或鉴权失败就整个失败，也不该让压缩、judge
这类后台调用继续烧主模型的钱。`routing` 把「用哪个模型、失败后换谁、后台活走
谁、最多花多少」放进配置。

## 配置

```json
{
  "routing": {
    "primary": "claude-sonnet-5-5",
    "fallbacks": ["gpt-5.2", "deepseek-chat"],
    "utility_model": "claude-haiku-5-5",
    "max_usd_per_run": 2.0
  }
}
```

| 字段 | 说明 |
|------|------|
| `primary` | 主模型。只在 CLI 和 profile 都没有显式指定 `model` 时生效 |
| `fallbacks` | 按顺序尝试的候选。不能重复，也不能与 `primary` 重复 |
| `utility_model` | 压缩/摘要与评测 judge 的后台模型；未配置时用主模型 |
| `max_usd_per_run` | 单次运行的估算费用上限。省略或 0 表示不限 |

优先级：CLI `-model` > profile 的 `model` > `routing.primary` > `config.json`
的 `model`。`routing.primary` 是声明式默认值，不会覆盖用户明确点名的模型。

profile 里的 `routing` 与全局块**合并**：只写 `fallbacks` 会保留全局的
`primary` 和 `utility_model`；显式空数组 `"fallbacks": []` 清空继承的列表，
`"max_usd_per_run": 0` 取消继承的上限。

设置了 `base_url` 时视为网关，`primary` 改变模型也不会改 provider（网关可能用
OpenAI 协议服务 Anthropic 形状的模型 ID）；没有 `base_url` 时 provider 跟着模型
推断。

## 降级

候选顺序是「当前模型 + fallbacks」。每次请求：

1. **能力过滤**：上下文窗口装不下、请求带图片但模型不支持、开了思考但模型不声明
   reasoning、请求有工具但模型明确声明不支持工具调用——这些候选直接跳过。
   未声明的能力视为支持，避免把自定义网关模型误伤。
2. **熔断**：同一模型连续失败 2 次进入 60 秒冷却，冷却期内跳过。所有候选都在
   冷却时仍然尝试，避免空转。tracker 由运行时创建、主 agent 与子代理共享。
3. **先重试后降级**：可重试错误先按策略重试同一模型，重试耗尽才换下一个。
   普通故障（5xx、超时、连接中断）走 `max_retries`（默认 3 次）、
   `retry_base_delay_ms` 起翻倍；429/限流走单独的一档：优先尊重响应头
   `Retry-After`（秒数或 HTTP 日期两种格式），没有头时从
   `rate_limit_retry_base_delay_ms`（默认 5s）起指数退避并加 jitter，次数是
   `rate_limit_retries`（默认 6 次），单次等待封顶 `retry_max_delay_ms`，一次请求
   用于等限流的总时长受 `rate_limit_retry_budget_ms`（默认 120s）和 ctx 约束。
   provider 层的 `llm.HTTPError` 带着解析后的 `Retry-After`，所以网关返回
   “请 30 秒后再试”时不会再按 1s/2s/4s 盲猜。配额/计费、模型下线或不存在、
   鉴权/权限类错误立即降级；请求格式类错误不降级，因为它们会在每个端点以同样
   方式失败。
4. **流式失败不重试也不降级**：一旦有内容进入对话，再请求一次会让答案出现两遍，
   此时直接报错。

降级成功后，本次运行固定使用新模型（下一次用户运行重新从主模型开始）。主模型
恢复后，它的冷却结束即可再次被选中。

每次路由决策触发 `fallback` 事件，`reason` 是失败原因，`data` 里有 `from`、
`to`、`skipped`（候选未被尝试）和 `exhausted`（没有候选了）。

## 费用上限

每轮按**实际服务的模型**累计估算费用（内置价表 + `model_prices` 覆盖），达到
`max_usd_per_run` 后在下一次请求前停跑，停止原因沿用 `budget`，错误信息标注是
估算美元。没有价格的模型不拦截——无法诚实地判断花费时，继续运行并在报表里保留
`cost_known: false`。

## 工具模型

- **压缩/自动摘要**：走 `utility_model`，provider 通过 registry 解析，可跨 provider。
  工具模型无法解析（没注册 provider、没 key）时退回主模型并在 stderr 说明，不让
  压缩失败。
- **评测 judge**：模型优先级是 `check.model` > `task.model` > `routing.utility_model`。
  前两者都没配置时，`-eval` 从当前 harness 配置读取 utility 模型，不再报「judge
  需要模型」。judge 按模型名推断协议并读取对应环境变量
  （`ANTHROPIC_API_KEY` / `OPENAI_API_KEY`）；utility 模型换到另一个 provider 时，
  要保证它的 key 在 harness 进程的环境里可见。judge 用结构化输出，详见
  [structured-output.md](structured-output.md)。
- **初始计划**：会话第一次用户运行、todo 工具激活且计划为空时，用 `utility_model`
  生成 2–8 步计划。解析失败回退主模型；生成失败只告警，不阻断运行。
  `planning.enabled=false` 关闭，语义见 [structured-output.md](structured-output.md)。
- 记忆抽取、工作流步骤还没有对应实现，等 P2 阶段接入；不为了配置项造假接口。

## 报表

- 评测每次运行新增 `fallbacks`（真实换模型的次数）与 `fallback_models`（换到过
  的模型）；跳过的候选不计入，`exhausted` 也不计入。
- RPC `get_session_stats` 返回 `fallbacks`；`fallback` 事件本身通过事件流下发。
- JSON 输出新增 `fallback` 记录：`{from, to, skipped, exhausted}`。

评测的 `cost_usd` 仍按任务配置的模型价格估算。发生降级时实际模型可能不同，费用
会偏离；精确成本以 provider 账单为准，这一口径与 `model_prices` 的「估算」定位
一致。

## 验收与边界

确定性测试覆盖：

- 配额错误立即降级、503 重试耗尽后降级、400 请求错误不降级；
- 429 按 `Retry-After` 等待后成功、429 重试次数多于 500、限流预算耗尽与 ctx
  取消都会立即停下；
- 冷却中的模型被跳过、共享 health 的阈值与冷却恢复；
- 能力过滤（工具、图片、思考、上下文窗口）；
- `max_usd_per_run` 在下一轮前停跑并标记 `budget`；
- 压缩使用 utility 模型，无法解析时回退主模型；
- config/profile 的校验与合并、runtime 的优先级、评测/RPC/JSON 的 fallback 字段；
- `model_allowlist` 非空时，`primary`/`fallbacks`/`utility_model` 越界在加载期报错（空模型列表的
  provider 装饰器在请求发出前拒绝，见 [security.md](security.md) 第 5 节）。

真实跨厂商降级（例如 Anthropic 配额耗尽后切到 OpenAI）需要多个 provider 的 key
和真实流量，当前环境无法验证，不能声称已完成。上线前用同一任务集跑「只有主模型」
与「主模型 + fallbacks」两组，主 provider 返回 503/配额错误时观察运行是否完成、
`fallbacks` 是否计入、费用是否在预期范围。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「模型路由与降级（[config/routing.go](../config/routing.go)、[agent/fallback.go](../agent/fallback.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 模型路由与降级（[config/routing.go](../config/routing.go)、[agent/fallback.go](../agent/fallback.go)）

`routing` 决定主模型、候选模型、后台工具模型和单次运行费用上限。候选顺序是主模型
加 `fallbacks`：配额/计费、模型下线、鉴权类错误立即换下一个；429/5xx/超时先按现有
策略重试，耗尽后再降级；请求格式错误不降级。能力过滤会跳过窗口不够、不支持图片/
思考/工具调用的候选；同一模型连续失败 2 次冷却 60 秒，冷却期内跳过。降级成功后
本次运行固定用新模型，下一次用户运行重新从主模型开始。

压缩和自动摘要走 `utility_model`（未配置用主模型，解析失败回退主模型）；评测
judge 在 check/task 都没指定模型时也用它，初始计划生成同样走它。费用上限按**实际
服务的模型**累计估算，超限在下一轮前停跑并标记 `budget`。每次路由决策发 `fallback`
事件；评测报表记录 `fallbacks` / `fallback_models`，RPC `get_session_stats` 返回
`fallbacks`。完整优先级、触发规则和验收边界见 [docs/routing.md](routing.md)。
