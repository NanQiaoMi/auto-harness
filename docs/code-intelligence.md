# 编码智能：仓库地图、内容检索与补丁应用

P2-6 给 agent 补上三件做代码任务时最常用的能力：先看清仓库结构，再按名字定位，
最后用一次可校验的补丁改完。三者都是普通工具，不写会话状态，也不依赖第三方
服务；远程模型和本地执行器看到的行为一致。

| 工具 | 用途 | 是否只读 | 默认权限 |
|------|------|----------|----------|
| `repo_map` | 按优先级输出文件树与顶层符号 | 是 | allow |
| `grep` | 按正则搜索文件内容，带行号与上下文 | 是 | allow |
| `apply_patch` | 应用统一 diff（修改/新建/删除） | 否 | ask |

`edit` 保留。单处精确替换用 `edit` 更直接；跨多处、跨文件或需要新建/删除文件
时用 `apply_patch`。

## repo_map

```text
repo_map                                  # 整个工作区
repo_map path="internal/" max_tokens=8000 # 只看一个目录，放宽预算
```

- **文件枚举**：优先 `git ls-files`（自动排除已忽略与未跟踪产物），没有 git 时
  用 `find`（容器）或宿主目录遍历兜底；`.git`、`node_modules`、`vendor`、
  `dist`、`build`、`.venv` 等目录不进入地图。最多 2000 个文件。
- **符号提取**：先用 ctags（universal ctags 的 JSON 输出），失败则用 ripgrep
  按语言正则抓顶层声明，最后才逐个读文件。支持 Go、Python、JS/TS、Rust、
  Java/Kotlin、Swift、C/C++、C#、Ruby、PHP、Shell；其他文件只显示路径。
- **排序**：README、清单文件（`go.mod`、`package.json` 等）、入口文件（`cmd/`、
  `main.*`、`index.*`、`server.*`）优先，其次浅层路径，最后按字母序。
- **预算**：默认 4000 token，可调 500–20000；按行累计，超出时输出
  “omitted by the token budget”，不会静默截断半行。
- **缓存**：按文件缓存符号；文件被修改后，agent 在下一轮开始时调用
  `ResetRetained` 清空，避免用旧地图指导编辑。
- 每个文件最多 20 个符号，避免单个大文件吃掉全部预算。

## grep

```text
grep pattern="NewRuntime\\(" path="runtime/" glob="*.go" context=2
```

- **后端**：优先 ripgrep（argv 直接调用，不经过 shell，模式里的引号、分号、
  `$()` 都按字面传递）；容器里没有 rg 时用 `grep -r -n -E`；宿主没有 rg 时用
  纯 Go 遍历，连 grep 都不需要。
- **输出**：`path:line:text`，上下文行用 `path-line-text`，不同文件或相隔较远
  的块之间用 `--` 分隔，形状与 grep / ripgrep 一致。
- **边界**：默认 100 条命中，最多 500；上下文 0–10 行；单行超过 400 字符截断；
  单个文件超过 4 MiB 或含 NUL 字节时跳过。`path` 必须在工作区内（跨工作区路径
  直接拒绝）。
- **glob / ignore_case**：`glob` 对文件名或相对路径匹配；`ignore_case` 通过在
  模式前加 `(?i)` 实现，不改动内容。

## apply_patch

参数只有一个 `patch`，内容为标准统一 diff：

```diff
--- a/pkg/a.go
+++ b/pkg/a.go
@@ -1,3 +1,4 @@
 package pkg
 
-func Hello() string { return "hi" }
+func Hello() string { return "hello world" }
+func Extra() {}
--- /dev/null
+++ b/docs/note.md
@@ -0,0 +1,1 @@
+updated
```

### 校验与写入

1. **先解析、后写入**：解析全部文件段与 hunk，检查行数、路径、重名与受保护
   路径，再逐文件定位并生成新内容。任何一处失败都返回错误，**一个文件都不写**。
2. **上下文匹配**：hunk 记录的行号允许前后各 100 行漂移；匹配必须唯一，否则
   报“add more context lines”。纯插入（`-0,0`）按记录位置插入。
3. **原子写入**：每个文件通过执行器写临时文件再改名（本地与 Docker 都是），
   失败不会留下半写文件；同一文件的改动仍走文件变更队列串行化。
4. **行尾与末行**：LF 补丁可以应用到 CRLF 文件，写回时保留原文件的 CRLF；
   反向同理。`\ No newline at end of file` 会被识别，末行无换行的文件保持无换行。
5. **新建与删除**：`--- /dev/null` 表示新建（文件已存在则报错），
   `+++ /dev/null` 表示删除（文件不存在则报错）。删除通过执行器的 argv 能力
   执行 `rm -f -- <path>`，不拼接 shell。
6. **重命名/复制/二进制**：不支持，直接报错，不会尝试降级处理。

### 受保护路径

补丁拒绝修改 `.git/`、`.ssh/`、`.aws/`、`.gnupg/`、`.docker/`、`.kube/`
以及 `.env`、`.env.*`、`id_rsa`、`id_ed25519`、`credentials`。判断是词法
操作，在路径解析前完成，不依赖符号链接解析。

### 权限

`apply_patch` 在内置权限中是 **ask**：一次补丁可能同时改多个文件甚至删除文件。
`grep` 与 `repo_map` 是只读，内置 allow；用户规则仍可 deny 覆盖。补丁工具声明
`Exclusive`，同一轮不会与其它调用并行，避免两个补丁竞争同一文件。

## 系统提示

三个工具中任意一个活跃时，系统提示追加静态 `CodePromptRules`：先 `repo_map`，
用 `grep` 定位，多文件修改用 `apply_patch`，冲突时整份补丁重发。子代理的注册表
按自己的工作区重新挂载三个工具，因此隔离子任务也能搜索与打补丁。

## 未做与边界

- 不做自动仓库地图注入：地图按需调用，避免每轮请求都携带几千 token。
- 不支持 ctags 不可用时按语义（AST）解析；正则只抓顶层声明，缩进方法可能被截断
  到每文件 20 个符号。
- `repo_map` 在容器内优先使用容器里的 `git` / `ctags` / `rg`，镜像缺少这些
  命令时回退到 `find` + 逐文件读取。
- 补丁的多文件写入是“校验阶段全有或全无”，但落盘阶段仍是逐文件原子；如果
  第二个文件在写入时遇到磁盘错误，第一个文件已经写成功。冲突与格式错误不会
  出现这种情况。

## 验证

离线可复现的验证在 `tools/grep_test.go`、`tools/repomap_test.go`、
`tools/patch_test.go` 与 `tools/codeintel_test.go`：

- grep：Go 兜底、rg JSON、grep 文本三种后端；glob、上下文合并、命中上限、
  忽略目录、二进制文件、非法正则。
- repo_map：正则兜底、ctags JSON、rg 提取、子目录过滤、token 预算、
  `ResetRetained` 清缓存、忽略目录与越界路径。
- apply_patch：修改 + 新建 + 删除、冲突零写入、±100 行漂移、歧义拒绝、
  CRLF 保留、末行无换行、受保护路径、越界路径、重复文件、行数不符、已存在
  文件。
- 端到端：注册四个工具后，在临时仓库里依次跑 `grep` → `repo_map` →
  `apply_patch` → `read`。

蓝图中的“编码套件相对阶段 1 再 +5pp”需要真实模型与 API key 才能测量；
当前只验证了工具行为本身。

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「编码智能：仓库地图、内容检索与补丁（[tools/](../tools/)、[docs/code-intelligence.md](code-intelligence.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 编码智能：仓库地图、内容检索与补丁（[tools/](../tools/)、[docs/code-intelligence.md](code-intelligence.md)）

做代码任务时先看地图、再按名字定位、最后用一次可校验的补丁改完：

```text
repo_map path="internal/" max_tokens=8000   # 文件树 + 顶层符号，按入口与浅层排序
grep pattern="NewRuntime\\(" glob="*.go" context=2
apply_patch patch="--- a/pkg/a.go ..."      # 修改 / 新建 / 删除，冲突时零写入
```

- **多后端**：`grep` 优先 ripgrep，容器内退回 `grep -r`，宿主再退回纯 Go 遍历；
  `repo_map` 的符号先试 ctags，再试 rg 正则，最后逐文件读取。三个工具都通过
  argv 直接调用外部程序，模式里的 shell 元字符不会被解释。
- **补丁安全**：整份 diff 先完整校验再落盘，行号允许 ±100 行漂移、匹配必须
  唯一；LF 补丁能应用到 CRLF 文件并保留原行尾；`.git`、`.ssh`、`.env` 等
  路径直接拒绝。每个文件原子写入，失败不会留下半写文件。
- **权限**：`grep` / `repo_map` 只读、内置 allow；`apply_patch` 可能改多个文件
  或删除文件，内置 ask。`edit` 保留，单处替换仍可用它。
- **不自动注入**：地图按需调用，不占每轮请求的固定 token；工具活跃时只追加
  一段静态提示词，不破坏前缀缓存。

完整参数、限制与边界见 [docs/code-intelligence.md](code-intelligence.md)。
