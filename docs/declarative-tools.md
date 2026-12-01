# 声明式工具：一个清单换一个工具

给 agent 加一个工具，传统做法是写一个进程扩展、实现握手协议、处理 JSON-RPC。
大多数工具不需要这些：它们只是**包一个程序**，声明参数 schema，把参数交给程序的
argv。`toolspec` 就是这类工具的格式——加一个能力的边际成本从「一个程序」降到
「一个 JSON 文件」。

```bash
harness tool new tickets_search -description "Search the local ticket cache."
harness tool validate tickets_search
harness tool test tickets_search          # 不需要模型，不需要 key
```

## 清单长什么样

`<dir>/tickets_search/tool.json`：

```json
{
  "schema_version": 1,
  "name": "tickets_search",
  "description": "Search the local ticket cache for a phrase and return matching tickets.",
  "read_only": true,
  "timeout_ms": 30000,
  "parameters": {
    "type": "object",
    "properties": {
      "query": {"type": "string", "description": "Phrase to look for."},
      "limit": {"type": "integer", "minimum": 1, "maximum": 100}
    },
    "required": ["query"]
  },
  "command": ["tickets", "search", "--query", "{query}", "--limit", "{limit}"],
  "parse": {"mode": "lines"},
  "cases": [
    {"name": "smoke", "args": {"query": "refund", "limit": 3}, "expect_exit": 0},
    {"name": "empty query refuses", "args": {"query": ""}, "expect_exit": 2}
  ]
}
```

| 字段 | 作用 |
|------|------|
| `schema_version` | 必须是 `1` |
| `name` | 工具名：`^[a-z][a-z0-9_]{0,47}$`；与内置工具重名会被拒绝 |
| `description` | **必填**，是模型唯一的路由信号；写清「做什么、什么时候用」 |
| `read_only` | `true` 表示不会改工作区：可并行、跳过工作区检查点 |
| `exclusive` | `true` 表示不能与同轮调用并行（会话状态类工具）；与 `read_only` 互斥 |
| `retryable` | 失败可重试（仅当程序幂等） |
| `timeout_ms` | 单次预算，100–600000，默认 60000 |
| `max_result_bytes` | 文本结果上限，默认 256 KiB |
| `parameters` | JSON Schema 子集（与内置工具同一套校验器） |
| `command` | argv 模板，**不经过 shell** |
| `parse.mode` | `text`（默认）/`lines`（带行号）/`json`（美化并给结构化结果） |
| `parse.max_bytes` | 输出截断上限 |
| `cases` | 自测用例：参数 + 期望退出码 + 输出包含/不包含 |

## 格式强制的四条安全规则

1. **argv 数组，永不过 shell。** 模型给的字符串只会成为**一个**参数。清单里写
   `["sh","-c",...]` 是你自己的选择，格式不会替你把值拼进 shell 命令。
2. **占位符必须声明。** `command` 里每个 `{name}` 都必须在
   `parameters.properties` 中存在，否则加载失败——清单不能偷读一个模型没见过的输入。
3. **必填必须使用。** `required` 里的参数必须出现在 `command` 里，否则 schema 承诺了
   一个程序永远收不到的值。
4. **未知字段报错。** `readOnly` 这种拼写错误会直接让加载失败，而不是静默变成
   `false`（那意味着「有副作用」，恰好是危险的默认值）。

参数在动手之前按 schema 校验：参数错是**模型**的问题（返回可读错误，模型自己改），
只有「程序起不来」才是运行时错误。

## 输出三种形态

- `text`：右裁剪空白后原样返回；空输出显示 `(no output)`。
- `lines`：每行加 `   1: ` 前缀，方便模型后面引用「第 42 行」。
- `json`：能解析就美化输出并把同一份 JSON 放进 `Result.Structured`，消费者不用再解析
  文本；不能解析就退回原文。

## 放哪里、什么时候加载

| 目录 | 何时加载 | 用途 |
|------|----------|------|
| `config.json` 的 `tool_dirs` | 总是 | 用户显式指定的目录 |
| profile 的 `tool_dirs` | 总是（在全局之后追加） | 一个 profile 固定某版工具 |
| `<workdir>/.harness/tools` | **项目被信任之后** | 项目自带工具 |
| `~/.harness/tools` | 总是 | 跨项目个人工具 |

顺序即优先级：先注册的赢。项目工具和项目插件、MCP、skill 遵守同一条规则——**克隆
一个陌生仓库不等于运行它写的程序**，所以项目工具要等信任判定。

注册发生在内置工具之后、活跃工具集选定之前，所以 profile 的 `tools` 白名单可以直接
写声明式工具的名字；引用不存在的工具仍然启动失败。

权限默认是 `ask`（与任何未知工具一样）。要给某个工具长期放行，在
`permissions.json` 里按名字加规则即可，和内置工具同一套机制。

## 自测用例

`cases` 让「这个工具能用」变成可核对的事实，而不是感觉：

```bash
harness tool test ./tickets_search          # 人类可读
harness tool test ./tickets_search -json    # 机器可读
```

- 没有 `cases` 的清单在 `tool test` 下**算失败**：没有证据的清单不该被当成通过。
- 用例在清单所在目录执行（本地执行器以该目录为工作区），所以相对路径的夹具脚本可用。
- 退出码：任一用例失败即命令失败，CI 可以直接用。

## 已知边界

- 不支持 stdin 注入：执行器的 argv 契约只有 argv（这是有意的，stdin 需要一个跨后端
  的流式接口，等真有需求再加）。
- 不解析结构化输出到参数：`json` 模式只改善呈现，不改变工具契约。
- 环境变量只能**增加**，不能覆盖 harness 自己的 `PATH`；需要复杂环境的工具应该写成
  进程插件。
- 一个工具一个程序：需要多步流水线的能力请写插件或组合多次调用。

## 测试

```bash
go test ./toolspec/...            # 解析/校验/占位符/argv 替换/三种输出/自测/目录发现
go test ./runtime/ -run Declarative
go test ./cmd/harness/ -run TestTool
```

`toolspec` 的测试用 `executor.ArgvRunner` 的假实现记录 argv，所以「参数没被拼成一条
shell 命令」这件事有断言守着；`harness tool` 的测试跑真实的 `echo`，覆盖脚手架 →
校验 → 自测的完整回路。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「声明式工具：一个清单换一个工具（[toolspec/](../toolspec/)、[docs/declarative-tools.md](declarative-tools.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 声明式工具：一个清单换一个工具（[toolspec/](../toolspec/)、[docs/declarative-tools.md](declarative-tools.md)）

```bash
harness tool new tickets_search -description "Search the local ticket cache."
harness tool test tickets_search      # 不需要模型：清单里的 cases 就是证据
```

加一个工具通常要写一个进程扩展、实现握手协议。多数工具只是「包一个程序 + 声明参数」，
`tool.json` 就够了：`name`/`description`/`parameters`（JSON Schema）/`command`（argv
模板）/`parse`（text·lines·json）/`cases`（自测）。

格式强制而不是文档化四件事：argv **永不过 shell**（模型给的字符串只能是一个参数）、
每个 `{占位符}` 都必须在 `parameters.properties` 里声明、`required` 的参数必须真的出现在
命令里、未知字段直接报错（`readOnly` 拼错不会静默变成「有副作用」）。参数在执行前按
schema 校验，坏参数是模型可读错误而不是一次半执行的命令。

运行时它注册在内置工具之后、活跃工具集选定之前，所以 profile 的 `tools` 白名单能直接
写工具名；目录优先级是 `config.tool_dirs` → profile `tool_dirs` → 项目
`.harness/tools`（**信任之后**）→ `~/.harness/tools`。权限默认 `ask`，和任何未知工具
一样。细节见 [docs/declarative-tools.md](declarative-tools.md)。
