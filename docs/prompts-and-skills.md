# 用数据改行为：Prompt 模板、项目上下文与 Skills

markdown 变成斜杠命令、`AGENTS.md` / `SYSTEM.md` 的语义、`SKILL.md` 的渐进披露与发现顺序。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「Prompt 模板、项目上下文与 Skills」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### Prompt 模板、项目上下文与 Skills

```bash
# 项目的斜杠命令：.harness/prompts/review.md → /review
mkdir -p .harness/prompts
cat > .harness/prompts/review.md <<'EOF'
---
description: Review the staged changes
argument-hint: "[focus]"
---
Review the staged changes. Focus on ${1:-correctness, security, and error handling}.
EOF

# 项目指示：AGENTS.md 追加到系统提示词
cat > AGENTS.md <<'EOF'
Prefer small, focused commits. Run the tests before you say you are done.
EOF

# Skills：模型按 description 自己决定读哪个 SKILL.md
mkdir -p .harness/skills/pdf-tools
cat > .harness/skills/pdf-tools/SKILL.md <<'EOF'
---
name: pdf-tools
description: Extract text and tables from PDF files. Use when reading, converting, or inspecting PDFs.
---
Read `references/formats.md` before converting a document.
EOF
```

模板和上下文文件都是**数据**：不改一行代码就能加命令、换提示词。


> 迁移自根 `README.md`「Prompt 模板、项目上下文与 Skills」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## Prompt 模板、项目上下文与 Skills

pi 的「自己可改」不只是扩展 API：模板、上下文文件和 skill 都是**数据**——markdown 文件，
不改一行代码就能加命令、换提示词、加一套专门的工作流程。

### Prompt 模板（[prompts/](../prompts/)）

`.md` 文件变成斜杠命令：文件名就是命令名（`review.md` → `/review`）。

```markdown
---
description: Review the staged changes
argument-hint: "[focus]"
---
Review the staged changes. Focus on ${1:-correctness, security, and error handling}.
```

- 模板放在项目的 `.harness/prompts/` 或用户的 `~/.harness/prompts/`；
- `description` 省略时取正文第一行（非空行）；
- 参数按 **shell 引号规则**切分：`/review "API compatibility"` 是一个参数，不是两个。

替换语法：

| 写法 | 含义 |
|------|------|
| `$1` `$2` … | 第 n 个参数 |
| `$@` / `$ARGUMENTS` | 全部参数，用空格连接 |
| `${1:-默认值}` | 第 n 个参数，缺省时用默认值 |
| `${@:-默认值}` | 全部参数，没有时用默认值 |
| `${@:N}` / `${@:N:L}` | 从第 n 个起 / 从第 n 个起取 L 个 |

替换是**单遍**的：被替换进去的内容不会被再替换一遍——模型自己的输出变不成新的占位符。

模板注册在**和内置命令、扩展命令同一个注册表**上，所以 `/help` 直接列出它们，
`/prompts` 还会显示每个模板的来源路径（模板不对，多半是目录找错了）。

### 项目上下文文件（[projcontext/](../projcontext/)）

| 文件 | 作用 |
|------|------|
| `AGENTS.md` | 项目指示，**追加**到系统提示词后面 |
| `SYSTEM.md` | **替换**系统提示词 |

`AGENTS.md` 从工作目录**向上**找：仓库根上的那份对所有子目录生效；最近的同名文件
优先（子目录的 AGENTS.md 盖住上层的）。`SYSTEM.md` 只从工作目录本身读——从父目录
继承一份系统提示词太意外了。

上下文文件里的内容**进不了遥测**：它是数据，不是可执行的东西，而且它只影响模型
看到什么。

### Skills（[skills/](../skills/)）

模板是**用户敲命令**才用的；Skills 是**模型自己按 description 决定**要不要读的。
两者一起才是 pi 完整的「自己可改」。

Skill 是一个目录，里面放一个 `SKILL.md`：

```text
pdf-tools/
├── SKILL.md
├── scripts/extract.sh
├── references/formats.md
└── assets/template.json
```

```markdown
---
name: pdf-tools
description: Extract text and tables from PDF files. Use when reading, converting, or inspecting PDFs.
---

# PDF tools

Read `references/formats.md` before converting a document. Run scripts relative to this skill directory.
```

**渐进披露（progressive disclosure）**：启动时只有 `name`、`description`、`location`
进系统提示词（XML 格式），完整指示留在磁盘上；模型觉得任务对上了，才用 `read` 工具
去读 `SKILL.md`。所以一个 50 个 skill 的库，代价是 50 行提示词，不是 50 份文档。

发现位置（按此顺序，**先到先得**，重名时先发现的赢）：

| 位置 | 范围 |
|------|------|
| `<项目>/.harness/skills/` | 项目 |
| `<项目>/.agents/skills/` 及其各层父目录 | 项目（Agent Skills 标准目录） |
| `~/.harness/skills/` | 用户 |
| `~/.agents/skills/` | 用户（Agent Skills 标准目录） |

项目在前、用户在后：项目定义的 skill 归项目，用户自己的目录是项目没用到的名字的
兜底——和权限层「用户规则在前」的优先级是反的，方向一致。

Frontmatter 字段：

| 字段 | 必填 | 说明 |
|------|------|------|
| `name` | 否 | 缺省取目录名；只允许小写字母、数字、连字符，最长 64 字符 |
| `description` | **是** | 模型靠它路由。没有 description 的 skill **不会被加载** |
| `disable-model-invocation` | 否 | `true` 表示只允许 `/skill:name` 显式调用，不进系统提示词 |

其余字段（`license`、`compatibility`、`metadata`、`allowed-tools`）照收不误，只是
harness 不用。**不合规只警告不拒绝**：一个超长描述的 skill 还是能用的，只是不那么
可移植——这和 pi 的做法一致，坏掉一个文件不该拖垮整个库。

两个入口：

- **模型自己读**：描述对上了，模型调 `read` 读 `SKILL.md`；
- **`/skill:name`**：显式命令，指示直接进对话，不依赖模型选择。参数跟在后面，
  作为「把这些指示用在哪」的请求。

```
/skill:pdf-tools extract report.pdf
```

显式调用时 skill 的内容会包在一个 `<skill>` 块里，块里写明**是用户主动调用的**——
`disable-model-invocation` 管的是「模型自己能不能选这个 skill」，不是「用户点名了要不要
照做」。少了这一句，模型自己再去读 `SKILL.md` 就会看见那个 flag 然后拒绝执行。

`/skills` 列出所有 skill 和它们的来源路径——skill 做的不是描述里说的，多半是目录
找错了。skill 的指示**不能自己执行任何东西**：它就是模型的输入，模型要跑脚本仍然
得走工具，走同一套权限。
