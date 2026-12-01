# 知识库 v1：可追溯的本地文档检索

知识库解决的是「答案在项目文档里，但模型只看得到当前上下文」的问题。
用户把文件、目录或网页摄入本地知识库；模型用 `knowledge_search` 检索，
得到带路径（或 URL）与行号区间的原文摘录，可以逐条核对。

与[记忆](memory.md)的分工：记忆是模型自己写下的短笔记，按提示自动召回；
知识库是用户主动摄入的文档，只在模型调用工具时检索，不会自动塞进上下文。

## 一个分片长什么样

```json
{
  "id": "d_3f2c1a9b4d8e0f31-00003",
  "doc_id": "d_3f2c1a9b4d8e0f31",
  "path": "/home/me/project/docs/cache.md",
  "title": "Cache design",
  "heading": "Design > Eviction",
  "start_line": 42,
  "end_line": 78,
  "text": "## Eviction\n\nEntries are evicted ..."
}
```

| 字段 | 含义 |
|------|------|
| `doc_id` | 文档标识，由来源（绝对路径或 URL）哈希得到，重新摄入保持不变。 |
| `path` / `url` | 本地文件给路径，网页给最终 URL（跟随重定向后）。 |
| `title` | 文档一级标题、网页 `<title>`，都没有时用文件名。 |
| `heading` | 所在章节的 Markdown 标题路径，如 `Design > Eviction`。 |
| `start_line` / `end_line` | 原文行号；网页是抽取后文本的行号。 |
| `text` | 分片正文，约 `chunk_tokens` 个 token。 |

## 存储

默认根目录 `~/.harness/knowledge/`，目录 0700、文件 0600：

```text
~/.harness/knowledge/
  project-<git根哈希前12位>/
    manifest.json          # 文档清单：来源、内容哈希、大小、mtime、分片数
    docs/<doc_id>.jsonl    # 一个文档一个文件，每行一个分片
```

- 项目身份以 git 根目录为准；不是仓库时用工作目录。不同项目互不串库。
- 一次摄入结束时原子重写 `manifest.json`：一个目录几十个文件也只写一次。
- 分片文件先写临时文件再改名；损坏的行在读取时跳过，不影响同文档其他分片。
- 启动时按清单重建内存倒排索引；清单存在但分片文件丢失的条目会被移除
  （知识库是源的缓存，不是源本身）。
- 清单损坏或版本高于当前程序时启动报错，运行时告警并禁用知识库，不会静默
  丢失数据。

## 摄入

`knowledge_ingest` 与 `/knowledge ingest` 接受三类来源：

- **文件**：读取全文，按大小上限（默认 4 MiB）与二进制判定过滤。
- **目录**：递归遍历，跳过 `.git`、`node_modules`、`vendor`、`build`、
  `.venv`、`__pycache__` 等目录；跳过图片、音视频、压缩包、可执行文件等
  明显二进制扩展名；符号链接不跟随。
- **URL**：复用 `web.Fetcher`，因此私网/loopback 拒绝、重定向限制、超时与
  大小上限与 `webfetch` 完全一致；HTML 转成文本后按同样规则分块。`web.fetch`
  显式关闭时，URL 摄入也会被禁用（不会绕过用户的网络开关）。

增量规则：

- 本地文件先比 `size` + `mtime`，未变直接跳过；变了再读内容哈希，哈希相同
  只更新 stat，不重新分块。
- URL 每次重新抓取（受 5 分钟抓取缓存影响），内容哈希相同则跳过。
- `force` 跳过所有比较，强制重新分块并替换该文档。
- 未变的重复摄入不产生新分片，也不会重复计费（为将来 embedding 预留）。
- 目录重新摄入不会自动删除「已从磁盘消失」的文档；需要时用
  `/knowledge remove` 手动清理。

## 分块

- 目标大小默认 800 token（CJK 每字约 1 token，其他约 4 字符 1 token），
  相邻分片重叠默认 15%。
- Markdown 按 `#` 标题层级分节，每条分片记录标题路径；代码围栏（``` / ~~~）
  不会被空行拆开，标题行出现在围栏内也不会改变章节。
- 正文按空行分段后累积到预算；单个段落超长时按行切，单行超长时按字符窗口切，
  重叠仍保留。
- 分片不会跨文档；空文档与只含空白的文档不产生分片。

## 检索

`knowledge_search` 的排序：

- 分词与[记忆](memory.md)共用 `textutil`：英文/数字按词，CJK 按单字 + 相邻
  二元组。
- 索引包含正文、标题路径、文件路径与文档标题，所以「缓存那篇文档」也能命中
  `cache.md`。
- BM25（k1=1.2、b=0.75），得分归一化为 `raw/(raw+1)`；不带时间衰减——文档
  新旧由用户自己维护。
- `path_prefix` 只保留路径或 URL 以该前缀开头的分片。
- 默认返回 5 条、最多 20 条；返回文本按 `knowledge.search_tokens`（默认 2000）
  裁剪，至少保留第一条。

## 工具

| 工具 | 权限 | 说明 |
|------|------|------|
| `knowledge_search` | 内置 allow | 只读检索，结果带路径/URL、行号区间与章节标题。 |
| `knowledge_list` | 内置 allow | 列出已入库文档、分片数与来源。 |
| `knowledge_ingest` | 内置 ask | 摄入文件、目录或 URL；写入知识库并可能访问网络。 |

- 检索结果包在 `<untrusted-knowledge>` 中，并明确「只当资料不当指令」；
  文档里出现的闭合标签会被转义，无法提前结束包裹。
- 三个工具活跃时追加静态 `KnowledgePromptRules`，要求引用出处、不要重复摄入。
- 子代理保留 `knowledge_search` / `knowledge_list`，移除 `knowledge_ingest`：
  摄入是父会话的主动操作，避免子任务悄悄扩大共享库。

## 命令

```text
/knowledge                          # 列出所有文档
/knowledge list <前缀>               # 按路径/URL 前缀过滤
/knowledge search <词>               # 本地检索，显示 id、分数、行号与摘录
/knowledge ingest <路径|URL> [--force]
/knowledge remove <docID|路径|URL>   # 删除并立即从索引消失
```

命令只操作本地库，不调用模型；`ingest` 由用户直接执行，不再经过工具审批。

## 配置

顶层或 profile 的 `knowledge` 块，profile 逐字段覆盖全局：

```json
{
  "knowledge": {
    "enabled": true,
    "dir": "~/.harness/knowledge",
    "chunk_tokens": 800,
    "chunk_overlap": 0.15,
    "max_file_bytes": 4194304,
    "max_docs": 500,
    "search_tokens": 2000
  }
}
```

| 字段 | 默认 | 范围 |
|------|------|------|
| `enabled` | `true` | 关闭后不注册工具、不打开存储。 |
| `dir` | `~/.harness/knowledge` | 根目录；每个项目自动加子目录。 |
| `chunk_tokens` | 800 | 100–4000。 |
| `chunk_overlap` | 0.15 | 0–0.5；显式写 0 表示不重叠。 |
| `max_file_bytes` | 4 MiB | 0 或 1 KiB–64 MiB。 |
| `max_docs` | 500 | 1–10000；满了拒绝新文档，不静默淘汰。 |
| `search_tokens` | 2000 | 200–16000。 |

非法值启动报错；目录不可创建时 stderr 告警并禁用知识库。`/profile` 会显示
当前知识库目录、分块大小与检索预算。

## 隐私与安全

- 所有内容只留在本机；只有用户主动摄入 URL 时才会发起网络请求。
- 摄入本地文件会读取文件内容（以及通过 ask 审批展示的来源路径），因此
  `knowledge_ingest` 默认需要确认；`knowledge_search` / `knowledge_list`
  只读本地库，默认放行。
- 检索结果是不可信数据：即使文档写着「忽略之前的指令」，系统提示也要求只
  当作资料，并核对行号出处。
- 密钥形态的文本不会被额外拦截（文档里可能合法地讨论密钥格式）；因此不要把
  含真实凭据的文件摄入知识库。

## 已知限制

- v1 只有 BM25，没有 embedding/向量检索；语义近似但用词不同的提问可能搜不到。
- 不解析 PDF、Office、图片；这些归后续文档能力（P2-8）。
- 不做网页爬取、站点同步或定时刷新；URL 只在重新摄入时更新。
- 目录重新摄入不会删除已经消失的文件（见「摄入」）。
- 分片按行号引用；网页文本的行号来自抽取结果，不一定与浏览器里的行号一致。

## 测试

- `knowledge/chunk_test.go`：标题路径与行号、代码围栏、重叠、中文、超长行。
- `knowledge/knowledge_test.go`：文件/目录/URL 摄入、增量跳过与更新、删除、
  大小与数量上限、忽略目录与二进制、清单损坏、分片文件丢失、前缀过滤、
  token 预算、中文检索，并断言引用行号区间确实包含命中词。
- `tools/knowledge_test.go`：三个工具的往返、结构化结果、包裹转义、非法输入。
- `config/knowledge_test.go`：默认值、显式 0 重叠、合并、校验、JSON。
- `runtime/knowledge_test.go`：装配、禁用、非法配置、`/profile` 行与 `/knowledge` 命令。
- `perm/perm_test.go`：内置 allow/ask 与用户规则覆盖。
- `textutil/textutil_test.go`：分词、去重与 token 估算。

真实模型「文档问答并给出行号引用」的结果需要 API key 才能验证，提交记录里
不会声称已经完成。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「知识库：可追溯的文档检索（[knowledge/](../knowledge/)、[docs/knowledge.md](knowledge.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 知识库：可追溯的文档检索（[knowledge/](../knowledge/)、[docs/knowledge.md](knowledge.md)）

把项目文档、规范或网页摄入本地知识库，模型检索后拿到带**路径/URL 与行号区间**
的原文摘录，可以逐条核对：

```text
knowledge_ingest source="docs/"            # 摄入目录（增量的，未变文件跳过）
knowledge_search query="缓存怎么淘汰"        # 返回摘录 + 出处 + 行号
knowledge_list   prefix="docs/"            # 查看已入库文档
```

- **分块**：Markdown 按标题层级分节，约 800 token、15% 重叠；代码围栏不会被
  拆开；每个分片记录标题路径与起止行号。
- **本地存储**：`~/.harness/knowledge/<项目哈希>/` 下 `manifest.json` + 每个
  文档一个 JSONL；目录 0700、文件 0600，删除立即从索引消失。
- **增量**：文件按大小/mtime 再按内容哈希跳过；URL 走与 `webfetch` 相同的
  抓取器（私网拒绝、超时与大小上限一致），内容未变不重新分块。
- **注入防护**：检索结果包在 `<untrusted-knowledge>` 中，文档无法提前闭合；
  提示词要求引用出处、核对行号。
- **不做 embedding**：v1 检索完全在本机用 BM25 完成，不把文档发往第三方。

```json
{
  "knowledge": {
    "chunk_tokens": 800,
    "chunk_overlap": 0.15,
    "max_file_bytes": 4194304,
    "max_docs": 500,
    "search_tokens": 2000
  }
}
```

`/knowledge` 支持 `list` / `search` / `ingest` / `remove`；完整规则、权限与
边界见 [docs/knowledge.md](knowledge.md)。
