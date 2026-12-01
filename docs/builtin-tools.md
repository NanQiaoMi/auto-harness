# 内置工具、渲染器与 `!` 快捷

内置工具的参数表、工具呈现（渲染器解析器链）与 REPL 里 `!` / `!!` 的行为。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「内置工具」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 内置工具

| 工具 | 参数 | 说明 |
|------|------|------|
| `bash` | `command`, `timeout_ms?`, `workdir?` | 执行 shell 命令（默认 120s 超时，输出截断 30k 字符） |
| `read` | `path`, `offset?`, `limit?` | 带行号读取文本文件 |
| `write` | `path`, `content` | 写文件（自动建目录） |
| `edit` | `path`, `old_string`, `new_string`, `replace_all?` | 精确字符串替换（不唯一时报错） |
| `grep` | `pattern`, `path?`, `glob?`, `context?`, `max_matches?`, `ignore_case?` | 正则搜索文件内容；rg / grep / 纯 Go 三档后端，结果带行号与上下文 |
| `repo_map` | `path?`, `max_tokens?` | 按入口与浅层排序的仓库地图，文件行附顶层符号；默认 4000 token |
| `apply_patch` | `patch` | 应用统一 diff（修改/新建/删除）；整份校验后写入，冲突不落盘，默认需要确认 |
| `document` | `path`, `action?`, `pages?`, `dpi?` | 提取 PDF/DOCX/PPTX/XLSX 文本，或把 PDF 页面渲染成图像；缺 PDF 工具时报告安装命令 |
| `webfetch` | `url`, `max_chars?` | 抓取公开页面并转成文本；默认拒绝私网/loopback，超时与大小有上限 |
| `websearch` | `query`, `count?` | 搜索（Brave/Tavily/SerpAPI）；未配置 provider 或 key 时不暴露 |
| `memory_search` | `query`, `scope?`, `limit?` | 检索跨会话的耐久笔记（user / project / session） |
| `memory_write` | `text`, `scope?`, `kind?`, `tags?` | 写入一条耐久笔记；拒绝密钥形态的文本 |
| `memory_forget` | `id` | 按 id 删除一条笔记；默认需要确认 |
| `knowledge_search` | `query`, `path_prefix?`, `limit?` | 检索知识库，返回路径/URL、行号与章节；结果按不可信内容包裹 |
| `knowledge_ingest` | `source`, `force?` | 摄入文件、目录或 URL；默认需要确认，未变来源自动跳过 |
| `knowledge_list` | `prefix?` | 列出已入库文档、分片数与来源 |
| `git` | `args[]`, `stdin?`, `workdir?`, `timeout_ms?` | 非交互执行任意 Git 子命令；参数数组直接传 Git，不经过 shell；修改型调用先建检查点 |
| `checkpoint` | `action`, `label?`, `id?`, `limit?`, `reset_head?` | 列出/创建/恢复 Git 工作区检查点；默认同时恢复 HEAD 与 refs |
| `agent` | `action`, `id?`, `prompt?`, `name?`, `model?`, `isolation?`, `timeout_ms?` | spawn/send/wait/status/list/cancel 隔离子代理 |

工具可通过 `Registry.SetActiveTools` 控制暴露给模型的子集。


> 迁移自根 `README.md`「工具渲染器」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 工具渲染器

工具的**呈现**与它的**执行**是分开的：一个工具可以自带渲染器，也可以把呈现交给别人。
渲染器只有两个钩子——画出一次调用（`RenderCall`）和画出一次结果（`RenderResult`）——
和 pi 的 `ToolRenderers` 一一对应：

```go
api.RegisterToolRenderer(func(name string, next func() *tools.Renderers) *tools.Renderers {
    if name != "mcp__docs__search" {
        return next()   // 不关心这个工具，问下一个解析器
    }
    return &tools.Renderers{
        RenderCall: func(args map[string]any, ctx tools.RenderContext) ([]string, error) {
            return []string{"正在检索文档…"}, nil
        },
        RenderResult: func(result tools.Result, opts tools.RenderResultOptions, ctx tools.RenderContext) ([]string, error) {
            return []string{result.Content}, nil
        },
    }
})
```

解析器按注册顺序串成一条链（pi 的 `resolveToolRenderers`）：每个解析器可以自己给渲染器，
也可以调 `next()` 把问题交给下一个；链的末端是工具自带的渲染器，再末端是内置渲染器。
所以扩展可以接管**任何**工具的呈现——包括不是它自己的 MCP 工具。

内置工具（`read` / `write` / `edit` / `bash`）各有自己的渲染器：调用行显示路径或命令，
结果按需折叠（`tools.DiffLines` 提供行级 diff）。


> 迁移自根 `README.md`「`!` shell 快捷」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### `!` shell 快捷

在 REPL 里以 `!` 开头的行不发给模型，直接当 shell 命令跑：

```
> !ls -la              # 跑命令，输出进对话，模型下一轮能看到
> !!git status         # 跑命令，输出只给你看，模型看不到
```

- `!cmd`：命令跑在**同一个 bash 工具**里，所以沙箱照样生效；结果按 pi 的格式
  （``Ran `cmd` `` + 围栏输出）进入对话。
- `!!cmd`：输出不进对话。适合"看一眼结果但不想污染上下文"的场景。
- 跑之前会发 `user_bash` 事件，扩展可以拦下来（`e.Block = true`）。
- `!cmd` / RPC `bash` 与模型工具共用工作区回退链：执行前先建立 Git 检查点；
  快照失败就拒绝执行（fail-closed）。
