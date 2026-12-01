# 项目信任：克隆下来的仓库算什么

项目级资源（扩展、插件、profile、MCP、权限、模板、skill）在信任判定之前一个都不加载；判定顺序与 `/trust`。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「项目信任（[runtime/trust.go](../runtime/trust.go)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 项目信任（[runtime/trust.go](../runtime/trust.go)）

一个克隆下来的仓库可以自带可执行扩展、`plugin.json` 目录插件、agent profile、MCP
server、权限规则、prompt 模板和 skill。这些都是项目级资源，**在信任判定之前一个都
不加载**——不然打开一个陌生仓库就等于运行它的代码。

判定顺序（对齐 pi 的 `project_trust`）：

1. **扩展**：用户级/内置扩展先加载，然后发 `project_trust` 事件。handler 把
   `e.Trusted` 设成 `"yes"` / `"no"` 就算定了，`e.Remember` 让它写进 `trust.json`。
   项目自己的扩展此时还没加载——这正是判定要排在它们前面的原因。
2. **保存过的决定**：`~/.harness/trust.json` 里该目录的 `"yes"` / `"no"`。
3. **`config.json` 的 `trust_project: true`**：对每个项目都不问、直接信任。
4. **问用户**：交互式会话列出项目会加载什么，回答 `[y/N]` 并被记住。非交互
   （`-print`、JSON、RPC，或 stdin 不是终端）没有人可问，**不加载**项目资源，并在
   stderr 打一行说明——和权限层"无人可问就拒绝"是同一条规则。

`/trust` 查看当前决定和项目资源，`/trust yes|no` 保存决定，`/trust reset` 忘掉、
下次再问。决定按**绝对工作目录**记录，保存的决定和 `trust_project` 在下次启动时
生效（资源是在启动时装配的）。

项目级 agent profile 也遵守这个顺序。它会影响模型、系统提示词和插件选择，所以只有
项目已有保存的 `"yes"` 或 `trust_project: true` 时，`-profile <name>` 才会读取
`.harness/profiles/<name>.json`。首次交互信任提示发生在模型和会话装配之后；先在没有
profile 的运行里信任项目，下一次再选它的 profile。显式文件路径不受此限制。项目 profile
的 `plugin_dirs` / `skill_dirs` / `prompt_dirs` 可以是仓外路径，信任项目前应按审查扩展
的方式检查这些声明。

项目上下文文件（`AGENTS.md` / `SYSTEM.md`）不参与信任判定：它们是给模型的指示，
不会自己运行。信任只决定"项目自己的配置要不要读"，不决定"模型能做什么"——权限层
和沙箱照常对每一次调用生效。
