# Prompt 缓存

Agent 循环每轮都会把同一段前缀重新发给模型：系统提示词、工具定义、一路累积的
对话历史。Prompt 缓存让 provider 复用这段前缀，命中的 token 按缓存读取价计费，
而不是按普通输入价。

## 布局

缓存的 key 是前缀的精确字节。渲染顺序是 **tools → system → messages**，任何
一个字节变化都会让后面的缓存失效。harness 的布局因此固定为：

1. 排序后的工具定义（`tools.Registry.Definitions` 已按名字排序）；
2. 静态 system prompt（项目规则、技能列表、todo/验证的使用规则）；
3. 追加式的消息历史；
4. 每轮变化的尾部上下文（当前 todo 清单）。

第 4 项在构造请求时临时追加，不写入历史。缓存断点落在第 3 项的末尾，绝不落
在 todo 尾巴上——否则每轮都会写一条新缓存，却永远读不到旧缓存。压缩会移动历
史边界，断点随新的历史末尾移动；这是预期行为，压缩后第一轮会重新写缓存。

不要在 system prompt 里插入时间戳、请求 ID 或其他每轮变化的内容。需要动态上
下文时，放到消息尾部；`TestTodoPromptPrefixStaysStableAcrossTurns` 覆盖了
system 前缀的稳定性。

## Anthropic

`llm/anthropic.go` 在启用缓存时最多打三个 `cache_control: {"type":"ephemeral"}`
断点：

- system 的最后一个文本块（同时覆盖排在它前面的 tools）；
- 最后一个工具定义；
- 最后一条稳定消息的最后一个内容块（`PromptCache.StableMessages` 指定边界）。

API 每次请求最多 4 个断点，这里留了一个余量。`ttl` 默认省略（5 分钟）；
配置 `"ttl": "1h"` 时发送 `"ttl":"1h"`，按当前 Messages API 不需要额外的
beta header。1 小时缓存的写入价更高，适合请求间隔经常超过 5 分钟、但仍有
多次读取的场景；连续请求间隔小于 5 分钟时，默认 TTL 更便宜。

缓存命中由 provider 决定，前缀太短（低于模型的最小可缓存长度）、被驱逐或
网关不支持时不会报错，只是 `cache_read_input_tokens` 为 0。用量字段：

- `input_tokens`：最后一个断点之后的普通输入；
- `cache_creation_input_tokens`：写入缓存的 token；
- `cache_read_input_tokens`：从缓存读取的 token。

## OpenAI 兼容

OpenAI 的缓存是自动前缀缓存，请求侧只需要保持前缀稳定。配置了
`prompt_cache_key` 时，harness 把它透传给网关；为空时不发送该字段，避免严格
的 OpenAI 兼容服务器拒绝未知参数。key 只影响路由，不是密钥，不要放用户敏感
信息。

用量归一化：

- OpenAI 的 `prompt_tokens_details.cached_tokens` 是 `prompt_tokens` 的子集，
  harness 把 `InputTokens` 改成 `prompt_tokens - cached_tokens`，避免重复计费；
- DeepSeek 风格的 `prompt_cache_hit_tokens` / `prompt_cache_miss_tokens` 也
  被识别；
- OpenAI 通常没有单独的缓存写入 token，`CacheWriteTokens` 保持 0。

## 配置

运行时默认开启；直接嵌入 `agent` 包时保持显式，只有传入 `PromptCache` 才启用。
`config.json` 或 profile 可以覆盖：

```json
{
  "prompt_cache": {
    "enabled": true,
    "ttl": "5m",
    "prompt_cache_key": ""
  }
}
```

- `enabled: false`：关闭显式断点和 key 透传，但仍会记录 provider 自动缓存
  报告的用量；
- `ttl`：`5m`（默认）或 `1h`；
- `prompt_cache_key`：OpenAI 兼容网关的路由 key，空表示不发送。

profile 的 `prompt_cache` 是**合并**而不是整块替换：只写 `ttl` 时会保留全局
的 `enabled` 和 key。运行时把同一份设置传给子代理，子代理的 system prompt
在父提示词后追加自己的任务说明，前缀仍然尽量保持一致。

## 报表

`llm.Usage` 新增两个方法：

- `CacheHitRate()` = `cache_read / (input + cache_read + cache_write)`；写入
  也算输入侧，所以只有写入的第一轮命中率是 0，而不是看起来全命中。
- `CacheSavingsUSD(model)`：按 `model_prices` 的缓存读价计算读折扣，再减去
  缓存写溢价。只有写入、还没有读取的运行可能得到负数；这是真实口径，不把它
  强行截成 0。没有缓存读价的模型返回 `known=false`，报表不伪造节省。

评测报表新增：

- 每次运行：`cache_hit_rate`、`cache_savings_usd`、`cache_savings_known`；
- 每个任务 / 总结：`input_tokens`、`output_tokens`、`cache_read_tokens`、
  `cache_write_tokens`、`cache_hit_rate`、`cache_savings_usd`；总结另有
  `cache_savings_known_runs`；
- Markdown 报表的总览和任务表都会显示缓存命中率与估算节省。

RPC 的 `agent_end` 事件和 `get_session_stats` 也返回
`cacheReadTokens` / `cacheWriteTokens`。

## 验收与边界

确定性测试覆盖：

- Anthropic 三个断点的位置、1h TTL、todo 尾巴之前的边界、关闭缓存时保持
  字符串 system；
- Anthropic 缓存写/读用量解析；
- OpenAI `prompt_cache_key` 透传、`cached_tokens` 归一化、DeepSeek 字段；
- agent 在追加 todo 之前计算稳定消息数；
- config / profile / runtime 的默认值、覆盖与校验；
- 评测报表的缓存聚合、命中率和节省，以及 RPC 用量字段。

真实 Anthropic 的「5 轮以上命中 ≥50%、成本报表可见节省、无成功率回退」需要
API key 和实际计费流量，当前环境没有 key，不能用确定性测试替代，也不能声称
已经完成。上线前用同一任务集跑默认配置与 `"enabled": false` 两组，比较
`cache_hit_rate`、`cache_savings_usd` 和通过率；如果命中率长期为 0，先检查
system prompt 是否被插入了动态内容，以及网关是否真的支持缓存字段。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「Prompt 缓存（[llm/cache.go](../llm/cache.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### Prompt 缓存（[llm/cache.go](../llm/cache.go)）

Agent 每轮都会重发同一段前缀：工具定义、system prompt、累积的对话历史。缓存命中
的 token 按缓存读取价计费，通常只有普通输入的十分之一左右。前缀必须逐字节稳定，
所以 harness 的布局是：排序后的工具 → 静态 system → 追加式历史 → 每轮变化的
todo 尾部块。todo 块在构造请求时临时追加，缓存断点落在它之前的最后一条稳定消息上；
否则每轮都会写新缓存却永远读不到旧缓存。压缩会移动历史边界，断点跟着移动。

Anthropic 启用时打最多三个 `cache_control: ephemeral` 断点（system、最后一个工具、
最后一条稳定消息），默认 5 分钟，配置 `"ttl":"1h"` 可延长；OpenAI 兼容网关使用自动
前缀缓存，配置了 `prompt_cache_key` 才透传。OpenAI 的 `cached_tokens` 是
`prompt_tokens` 的子集，harness 会把它从输入中扣掉，避免重复计费；DeepSeek 的
`cache_hit` / `cache_miss` 字段同样识别。

运行时默认开启，`"enabled": false` 关闭；直接嵌入 `agent` 包时保持显式。评测报表
和 RPC `agent_end` / `get_session_stats` 都会给出缓存读/写 token、命中率和估算节省
（计入缓存写溢价，写入型运行可能为负）。完整配置、口径、验收边界见
[docs/prompt-cache.md](prompt-cache.md)。
