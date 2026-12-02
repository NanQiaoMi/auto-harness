# 配置全表

`~/.harness/config.json` 的全部字段（带默认值与指向各专题文档的注释）、优先级与环境变量。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「配置」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。


> **格式版本**：配置带 `version` 字段（缺失视为 1，当前为 2）。加载只会**只读迁移**，不会改写你的文件；要写回请显式跑 `harness config migrate`（先备份 `config.json.bak.<时间戳>`，再用临时文件 + rename 原子替换）。来自更新版本 harness 的配置会被明确拒绝，而不是猜着读。详见 [config.md](config.md)。

### 配置

优先级：内置默认 < `~/.harness/config.json` < 环境变量 < CLI flag。

```jsonc
// ~/.harness/config.json
{
  "provider": "anthropic",          // 可省略，按模型名推断
  "model": "claude-sonnet-5-5",
  "base_url": "",                   // 自定义网关
  "max_tokens": 8192,
  "context": {                      // 请求级上下文治理（全部可省略）
    "window": 0,                    // 0 = 使用模型目录
    "reserve_tokens": 512,          // tokenizer 差异的安全余量
    "compact_at": 0.75,             // 达到 prompt 预算的多少比例开始压缩
    "keep_recent_tokens": 0,        // 0 = 自动取预算的约 1/3
    "keep_recent_messages": 8,      // 至少保留的近期消息单元
    "summary_max_tokens": 2048,     // 单次摘要完成的上限
    "summary_chunk_tokens": 16000,  // 单次摘要输入的块大小
    "artifact_threshold": 8000,     // 工具输出超过多少字节转为 artifact
    "artifact_preview": 1500,       // prompt 中保留的预览字节数
    "artifact_dir": "",             // 空 = <session_dir>/artifacts/<session-id>
    "estimate_calibration": true    // 用真实 usage 在线校准估算系数（省略 = 开）
  },
  "max_turns": 25,
  "max_run_tokens": 0,              // 一次运行最多花多少 token（0 = 不限）
  "max_retries": 3,                 // 普通错误（5xx/超时/断流）最多重试几次（负数 = 不重试）
  "retry_base_delay_ms": 1000,      // 普通错误首次退避，之后翻倍
  "retry_max_delay_ms": 60000,      // 单次退避上限（两类错误共用）
  "rate_limit_retries": 6,          // 429/限流单独的重试次数（省略 = 6，负数 = 不重试）
  "rate_limit_retry_base_delay_ms": 5000, // 429 没带 Retry-After 时的首次退避（省略 = 5000，带 jitter）
  "rate_limit_retry_budget_ms": 120000,   // 一次请求用于等限流的总时长上限（省略 = 120000）
  "tool_max_retries": 1,            // 声明 Retryable 的工具失败后重跑几次（省略 = 1，负数 = 不重试）
  "tool_retry_delay_ms": 500,       // 工具重试的首次退避，之后翻倍（省略 = 500）
  "subagents": {                    // 委派子代理（全部可省略）
    "max_concurrent": 4,
    "max_depth": 3,
    "timeout_seconds": 1800,
    "result_bytes": 6000
  },
  "verification": {                 // 验证闭环（省略 = 关闭；详见 docs/verification.md）
    "mode": "before_settle",        // before_settle | each_turn
    "commands": [                   // 可信配置中的项目检查；模型无法添加或替换
      { "name": "test", "command": "go test ./..." }
    ],
    "auto_detect": false,           // 未配置 commands 时按项目类型探测一条检查
    "max_attempts": 2,              // 失败反馈预算（1–5）
    "on_failure": "continue"        // continue | report
  },
  "guard": {                        // 运行守卫（省略 = 默认开启；详见 docs/guard.md）
    "enabled": true,
    "repeat_window": 8,             // 重复检测的滑动窗口（工具调用次数）
    "repeat_threshold": 3,          // 同一次调用/结果出现几次后提醒，再出现则终止
    "stall_turns": 4                // 连续几轮无修改、无新信息后提醒，下一轮仍无进展则终止
  },
  "prompt_cache": {                 // Prompt 缓存（省略 = 默认开启；详见 docs/prompt-cache.md）
    "enabled": true,
    "ttl": "5m",                    // 5m | 1h
    "prompt_cache_key": ""          // OpenAI 兼容网关的路由 key；空 = 不发送
  },
  "routing": {                      // 模型路由（省略 = 只用 model；详见 docs/routing.md）
    "primary": "claude-sonnet-5-5", // CLI/profile 未指定 model 时生效
    "fallbacks": ["gpt-5.2"],       // 按顺序降级；不能重复或与 primary 重复
    "utility_model": "claude-haiku-5-5", // 压缩、judge 与初始计划的后台模型
    "max_usd_per_run": 2.0          // 单次运行估算费用上限；省略 = 不限
  },
  "model_allowlist": ["deepseek-v4.1-flash"], // 只允许调用这些模型；省略/空 = 不限制（详见下文）
  "planning": {                     // 初始计划（省略 = 开启；详见 docs/structured-output.md）
    "enabled": true                 // false = 保留 todo 工具，但不预生成计划
  },
  "executor": {                     // 执行后端（省略 = 本地；详见 docs/executor.md）
    "backend": "local",             // local | docker
    "image": "",                    // docker 必填，如 "golang:1.26"
    "network": "none",              // docker 默认无网络；需要下载依赖时设 "bridge"
    "cpus": "",                     // 可选 docker run --cpus
    "memory": "",                   // 可选 docker run --memory
    "docker": "docker",             // docker CLI 路径
    "workspace": "/workspace"       // 容器内挂载点
  },
  "web": {                          // Web 工具（省略 = webfetch 开启、websearch 关闭；详见 docs/web.md）
    "fetch": {
      "enabled": true,              // false = 不注册 webfetch
      "timeout_seconds": 30,        // 单次抓取总时限
      "max_bytes": 2097152,         // 响应体读取上限
      "max_redirects": 5,           // 重定向链上限
      "allow_private": false        // true = 允许 loopback/私网（仅本地文档站与测试）
    },
    "search": {
      "provider": "",               // brave | tavily | serpapi；空 = 不注册 websearch
      "api_key": "",                // 内联 key；优先用 api_key_env
      "api_key_env": "",            // 默认按 provider：BRAVE_API_KEY / TAVILY_API_KEY / SERPAPI_API_KEY
      "endpoint": "",               // 覆盖官方地址（网关或本地 mock）
      "count": 5                    // 请求结果数，最多 10
    }
  },
  "memory": {                       // 记忆（省略 = 开启；详见 docs/memory.md）
    "enabled": true,                // false = 不注册工具、不召回、不抽取
    "extract": true,                // false = 保留工具与召回，只关闭自动抽取
    "dir": "",                      // 默认 ~/.harness/memory
    "recall": 5,                    // 每次召回的条数，最多 20
    "recall_tokens": 800,           // 召回块预算，100–4000
    "half_life_days": 30,           // 时间衰减半衰期
    "max_records": 2000             // 每个作用域的上限
  },
  "knowledge": {                    // 知识库（省略 = 开启但为空；详见 docs/knowledge.md）
    "enabled": true,                // false = 不注册工具、不打开存储
    "dir": "",                      // 默认 ~/.harness/knowledge（每个项目一个子目录）
    "chunk_tokens": 800,            // 分片目标大小，100–4000
    "chunk_overlap": 0.15,          // 相邻分片重叠比例，0–0.5
    "max_file_bytes": 4194304,      // 单文件上限，默认 4 MiB
    "max_docs": 500,                // 每个项目的文档上限
    "search_tokens": 2000           // 单次检索返回的文本预算
  },
  "system_prompt": "",              // 覆盖内置系统提示词
  "session_dir": "",                // 默认 ~/.harness/sessions
  "catalog_url": "",                // 远程模型目录（启动时同步）
  "extension_dirs": [               // 进程扩展目录（扫描可执行文件）
    "~/.harness/extensions"
  ],
  "extension_command": "",          // 单个进程扩展命令，如 "python3 ext.py"
  "trust_project": false,           // 总是信任项目本地资源（默认交互式问、非交互式拒绝）
  "providers": [                    // 额外 provider：/model 可跨 provider 切换
    {
      "name": "go-anthropic",
      "base_url": "http://127.0.0.1:3425/v1",
      "api_key": "secret://env/MAGPIE_GATEWAY_KEY",  // 只写来源，不写值
      "protocol": "anthropic"       // openai | anthropic | gemini
    }
  ],
  "model_prices": {                 // 覆盖内置费用估算（USD / 1M token）
    "my-gateway-model": { "input_per_mtok": 0.5, "output_per_mtok": 1.5 }
  },
  "permissions": {                  // 权限规则（排在用户级/项目级/内置之前）
    "default": "ask",
    "rules": [
      { "name": "allow my shell", "tools": ["bash"], "action": "allow" }
    ]
  },
  "sandbox": true,                  // macOS Seatbelt 限制 shell 执行
  "sandbox_write_paths": [],        // 写白名单，默认工作目录
  "sandbox_allow_network": false,   // 沙箱内是否允许网络
  "sandbox_plugins": false,         // 同样关住插件子进程（默认关，会改变插件行为）
  "sandbox_plugins_network": false, // 沙箱内插件是否允许网络（与上面分开）
  "sandbox_plugins_require": false, // 平台没有沙箱时拒绝加载插件，而不是警告后照跑
  "telemetry": false,               // 打开遥测采集（默认关）
  "telemetry_path": "",             // JSONL 输出路径，默认 ~/.harness/telemetry.jsonl
  "telemetry_endpoint": "",         // OTLP/HTTP collector，如 http://localhost:4318/v1/traces
  "telemetry_headers": {},          // OTLP 请求头（如 Authorization）
  "telemetry_interval_ms": 30000,   // 指标刷新间隔
  "telemetry_timeout_ms": 10000,    // 单次 OTLP 请求超时
  "telemetry_prometheus_endpoint": "", // Prometheus remote write，如 http://localhost:9090/api/v1/write
  "telemetry_prometheus_headers": {},  // remote write 请求头（如 X-Scope-OrgID）
  "no_permissions": false,          // 关掉整个权限层
  "no_mcp": false                   // 关掉 MCP
}
```

重试相关的默认值刻意分成两档：`max_retries` 只管普通故障，`rate_limit_retries`
只管 429/限流。限流重试优先使用响应头 `Retry-After`（秒数或 HTTP 日期），没有头时
从 `rate_limit_retry_base_delay_ms` 起指数退避并加 jitter；单次等待受
`retry_max_delay_ms` 约束，一次请求所有的等待总时长再受 `rate_limit_retry_budget_ms`
和请求 ctx 双重约束。`harness -eval` 的隔离子进程默认用 8 次 / base 5s / budget
300s 的限流预算，`-eval-user-config` 则沿用用户自己的配置。

多 provider 的效果：`/models` 列出全部已知模型及其协议，`/model <id>` 切换时自动路由到能服务该模型的 provider（同一 harness 内可混用 OpenAI 兼容 / Anthropic / Gemini 三种协议）。

### 只准用一个模型：`model_allowlist`

**空 = 不限制；非空 = 只允许列出的模型，其它一律在发出请求前拒绝。**

```jsonc
{
  "model": "mistral/deepseek-v4-1-flash-1017",
  "model_allowlist": ["deepseek-v4.1-flash"]   // 通常只写一个；省略则行为与以前完全一致
}
```

- 拦截点是 `llm` 的 provider 装饰器（`llm.NewGuarded`），由模型 registry 在**构建每个 provider 时**统一套上，
  所以主 agent、`/model` 切换、路由 fallback 的 resolver、子代理、压缩、初始计划、记忆抽取、评测 judge
  走的是同一个检查点。
- 未命中时返回 `llm: model "gpt-6-luna" is not in the allowlist (allowed: deepseek-v4.1-flash)`，
  **provider 一次都不会被调用**（不花一分钱、不发一个包）。
- **空模型 id 也被拒绝**：如果放行，provider 会用自己的默认模型兜底，白名单就形同虚设。
- `routing.primary` / `routing.fallbacks` / `routing.utility_model` 里出现白名单外的模型，是**加载期错误**
  （`config: routing.fallbacks[1] model "gpt-6-luna" is not in model_allowlist (allowed: deepseek-v4.1-flash)`）；
  被 CLI `-model`、profile 或 `routing.primary` 选中的最终模型也在启动前校验。eval 子进程的隔离配置会继承白名单。

环境变量：`HARNESS_PROVIDER` / `HARNESS_MODEL` / `HARNESS_BASE_URL` / `HARNESS_SESSION_DIR` / `HARNESS_CONFIG`（覆盖配置文件路径，评测用它隔离用户配置）/ `OPENAI_API_KEY` / `OPENAI_BASE_URL` / `ANTHROPIC_API_KEY` / `ANTHROPIC_BASE_URL`。

## 接到 OpenAI 兼容网关（以本机的 DSH 路由为例）

`provider: openai` 接受任何 OpenAI 兼容端点：只要 `base_url` 指到带版本号的根
（`.../v1`），`/chat/completions` 由 harness 自己拼。这样接一个网关不需要改代码、也不需要
新增依赖。

```jsonc
// ~/.harness/config.json
{
  "version": 2,
  "provider": "openai",
  "model": "mistral/deepseek-v4-1-flash-1017",
  "base_url": "http://127.0.0.1:3425/v1",
  "api_key": "secret://env/MAGPIE_GATEWAY_KEY"
}
```

密钥只写**来源**：`secret://env/NAME` 从环境变量取，`secret://cmd/<命令>` 从命令的
stdout 取，`secret://keychain/<service>` 从钥匙串取。解析出的值会进 redactor，所以它不会
出现在事件流、日志或 `--mode json` 里；配置文件本身可以安全地进版本库。

```bash
export MAGPIE_GATEWAY_KEY=...        # 或任何网关的 key
harness -doctor | grep provider      # → [ok] provider  model …；credential set
harness -print "say hi"              # 真跑一次
```

想先确认端点上到底有哪些模型，直接问 OpenAI 兼容的 `/models`：

```bash
curl -sS -H "Authorization: Bearer $MAGPIE_GATEWAY_KEY" \
  http://127.0.0.1:3425/v1/models |
  python3 -c 'import json,sys; [print(m["id"]) for m in json.load(sys.stdin)["data"]]'
```

一次性覆盖也可以走命令行，不改配置文件：
`harness -provider openai -base-url <url> -model <id> -print "…"`。要在会话里切换多个
端点，把它们写进 `providers[]`（见上一节的 schema），然后用 `/model` 切。

> 本仓库的 `e2e/` 套件就是按这个形状接的，默认值就是这个本机路由（`magpie`，
> `mistral/deepseek-v4-1-flash-1017`），用 `E2E_BASE_URL` / `E2E_MODEL` / `E2E_API_KEY`
> 可以指向任何 OpenAI 兼容端点，见 [testing.md](testing.md)。
