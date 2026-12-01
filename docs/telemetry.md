# 遥测：契约与两个后端

厂商中立契约（`pi.harness.*` 词汇表、隐私策略）与两个后端：OTLP/HTTP 与 Prometheus remote write。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「遥测契约」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 遥测契约

对齐 [pi-telemetry](https://github.com/earendil-works/pi) 的**厂商中立遥测契约**
（[telemetry/](../telemetry/)、[telemetryext/](../telemetryext/)）。

pi 把遥测定义成一套契约而不是一个后端：适配器负责落地，契约只规定
「记什么、怎么记」。harness 沿用这个分工——契约在内核之外，采集器是
又一个扩展，内核不知道遥测存在。

**契约的三块**（[telemetry/telemetry.go](../telemetry/telemetry.go)）：

- **`Context`**：`StartSpan(options, callback)` 在回调周围开一个 span，
  回调返回时 span 落定。回调同步、恰好执行一次，错误原样返回。
  契约里**没有公开的 `end()`**——pi 用 promise 表达 span 的生命周期，
  Go 的回调是同步的，所以 `telemetry.Deferred` 换了个等价的写法：
  在自己的 goroutine 上跑 `StartSpan`，回调里阻塞，释放函数负责唤醒。
- **`Metrics` / `Propagation`**：可选能力，但适配器交出的每个 context
  都带着它们，嵌套操作不必再配置一次。
- **`Store`**：读回落定的 trace 和 metric 行，不绑定任何存储后端。

**pi 刻意不做的三件事，harness 也不做**：不发包（导出器由宿主决定）、
没有全局「当前 span」状态（上下文显式传递）、不校验调用方输入
（适配器信任类型化的输入）。

**harness 自己的词汇表**（[telemetry/harness_schema.go](../telemetry/harness_schema.go)）：

| span | 含义 |
|------|------|
| `pi.harness.session` | 一次会话，从启动到关闭 |
| `pi.harness.request` | 一次模型请求，从上下文组装到最后一次流事件 |
| `pi.harness.tool` | 一次工具执行 |
| `pi.harness.compaction` | 一次上下文压缩 |

| metric | 类型 | 含义 |
|--------|------|------|
| `pi.harness.request.duration` | histogram (ms) | 单次请求耗时 |
| `pi.harness.first_chunk.duration` | histogram (ms) | 首字节延迟 |
| `pi.harness.tokens` | counter | token 用量（input/output/cache_read/cache_write） |
| `pi.harness.tool.calls` | counter | 工具调用次数 |

**隐私策略（由 schema 强制，不是靠自觉）**：只记**事实**，不记**内容**。
prompt、completion、工具参数、工具输出、文件路径、provider 原始载荷
一律不进属性——只有 harness 本来就知道的名字、计数、耗时、token 数
才成为属性。属性值只允许标量或标量数组；metric 属性一律低基数。

这条策略是被测试守着的，不是写在文档里就算数：

- `telemetryext` 的测试用带特征串的 prompt / 工具参数 / 工具输出跑一遍
  会话，然后断言这些串**没有出现在任何属性里**；
- `e2e/telemetry_test.go` 用真实模型再验一遍。

导出器还会按 schema 把标记为 `Sensitive` 的属性丢掉（默认开启脱敏）。

**开启**：

```jsonc
// ~/.harness/config.json
{
  "telemetry": true,
  "telemetry_path": "~/.harness/telemetry.jsonl"   // 默认就是这个
}
```

```
> /telemetry            # 看当前状态和已记录的 span
> /telemetry path       # 看输出文件路径
> /telemetry endpoint   # 看 OTLP collector 地址
> /telemetry prometheus # 看 Prometheus remote write 地址
> /telemetry on|off     # 改开关（下次运行生效）
```

**输出格式**：JSONL，一行一个 span：

```json
{"traceId":"a1b2:1","spanId":"3","parentId":"2","name":"pi.harness.tool","startedMs":1794422378004.3,"endedMs":1794422378004.4,"attributes":{"pi.harness.tool":"bash","pi.harness.tool_error":true},"status":{"status":"error","error":{"Name":"ToolError","Message":"the tool returned an error result"}}}
```

### 遥测后端：OTLP/HTTP

[telemetrybackend/](../telemetrybackend/) 把契约里的数据发到真正的 collector。
协议是 **OTLP over HTTP + JSON 载荷**——所有 OpenTelemetry collector 都收，
而且不需要 protobuf 依赖。

契约只说「记什么」，后端说「发到哪」，两者分开是故意的：契约保持厂商中立，
后端是契约到某个协议的翻译。

**接口**（[backend.go](../telemetrybackend/backend.go)）：

```go
type Backend interface {
	SendTraces(ctx context.Context, spans []telemetry.StoredSpan) error
	SendMetrics(ctx context.Context, points []MetricPoint) error
	Flush(ctx context.Context) error
	Close() error
}
```

再加一个后端就是实现这四个方法，不碰契约。

**OTLP/JSON 编码有两个坑**（[otlp.go](../telemetrybackend/otlp.go)），手写编码器
必须自己处理：

- **64 位整数是十进制字符串**，不是数字（`"startTimeUnixNano":"1794422378004327000"`）。
  这是 protobuf JSON 映射的规定；collector 两种都收，但字符串才是规范。
- **trace / span 标识符是 hex 字符串**，不是 base64。这是 OTLP 规范里
  protobuf JSON 映射**唯一的偏离**——通用 protobuf JSON 编码器会给你
  base64，那不是合法的 OTLP/JSON。

契约里的标识符是**不透明的字符串**（`"96a8555455163d4c:1"`），而 collector
只收 16 字节 / 8 字节的 hex。所以编码器会把不合规的标识符**哈希**成正确
长度的 hex——同一个输入永远得到同一个结果，trace 的形状因此跨请求保持稳定。

**批处理**：span 进队列，后台 goroutine 攒批发送；一次 run 几百个 span，
一个一个发会把 collector 打爆。指标按间隔刷新：counter 每条测量发一次
就是一次请求，没有意义——先聚合再发。

**聚合**（[aggregator.go](../telemetrybackend/aggregator.go)）：计数器按
「名字 + 属性集」求和，直方图按 schema 的边界分桶。这正是 collector 想要的
形态（每个区间一个速率或一个分布），而不是原始测量。

**可靠性**：5xx 重试一次（collector 只是暂时忙）；4xx 不重试（载荷不对，
重试还是会失败）；失败的批次计入 `droppedTraces` / `droppedMetrics`，
不会拖慢 agent——慢的 collector 不该让 agent 变慢。

**配置**：

```jsonc
// ~/.harness/config.json
{
  "telemetry": true,
  "telemetry_endpoint": "http://localhost:4318/v1/traces",  // OTLP/HTTP collector
  "telemetry_headers": { "Authorization": "Bearer ..." },  // 每次请求都带
  "telemetry_interval_ms": 30000,   // 指标刷新间隔
  "telemetry_timeout_ms": 10000,    // 单次请求超时
  "telemetry_file": true            // 同时保留本地 JSONL（默认开）
}
```

metrics 端点从 traces 端点推导（`/v1/traces` → `/v1/metrics`）。
本地 JSONL 和远端 collector 可以同时开。

### 遥测后端：Prometheus remote write

第二个后端（[prometheus.go](../telemetrybackend/prometheus.go)、
[prometheus_backend.go](../telemetrybackend/prometheus_backend.go)）把指标发到
Prometheus。协议是 **remote write**：protobuf 载荷 + snappy 压缩。

选它不是为了多一个后端，而是为了证明 `Backend` 接口真的是**协议无关**的：
Prometheus 的数据模型和契约差得很远——它存的是时间序列，没有 trace。

**它没有 trace，于是它就不假装有。** `SendTraces` 是空操作，但会记进
`DroppedTraces`：把一个 counter 当 trace 存是编造契约里没有的数据。

**名字翻译**（[prometheus.go](../telemetrybackend/prometheus.go)）：

- 契约用点分名（`pi.harness.request.duration`），Prometheus 只认
  `[a-zA-Z_:][a-zA-Z0-9_:]*`，所以点变下划线：`pi_harness_request_duration`。
  翻译是**稳定的**——同一个契约名永远得到同一个 Prometheus 名，dashboard
  跨 run 不会失效。
- 指标名放在 `__name__` 标签里，这是 Prometheus 自己的做法（不是字段）。
- counter 加 `_total` 后缀（Prometheus 的约定），upDownCounter 是 **gauge**
  ——它会降，就不是 counter。

**直方图展开**成 Prometheus 的经典三件套：每个桶一条 `<metric>_bucket`
（带 `le` 标签），外加 `<metric>_count` 和 `<metric>_sum`。桶的计数是
**累加**的：Prometheus 的一个桶装的是「所有不超过这个上界」的观测，而
聚合器把每次观测记在唯一一个桶里——不累加的话 `le` 标签就是错的。

**零依赖**：remote write 要 protobuf + snappy，而 harness 的 `go.mod` 是空的。
所以两个编码器都是手写的（[prompb/](../telemetrybackend/prompb/)、
[snappy/](../telemetrybackend/snappy/)），**上游实现只作为测试里的 oracle**——
测试把它们从 module cache 编译出来，逐字节比对，所以两者不可能悄悄分叉。
oracle 在**自己的 module** 里编译，harness 的 `go.mod` 依然是空的。

载荷还带 `MetricMetadata`（family 名、help、unit、类型）——协议里有这个字段，
填上总比不填好：Prometheus 自己的 v1 接收端目前忽略它，但 v2 路径会读，
别的 remote write 接收端用它显示指标的 help 文本。

**配置**：

```jsonc
// ~/.harness/config.json
{
  "telemetry": true,
  "telemetry_prometheus_endpoint": "http://localhost:9090/api/v1/write",
  "telemetry_prometheus_headers": { "X-Scope-OrgID": "harness" },
  "telemetry_interval_ms": 30000
}
```

OTLP 和 Prometheus 可以同时开：span 去 OTLP，指标两边都去。
