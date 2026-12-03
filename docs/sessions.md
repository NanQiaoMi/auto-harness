# 会话树：分支、分叉与位置指针

会话文件的树格式：`/tree` / `/fork` / `/clone`、`leaf_pointer`、v1 → v2 迁移。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「会话树（分支与分叉）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 会话树（分支与分叉）

会话文件里的每条记录都是树上的一个节点（`id` / `parentId`），因此回到某个更早的点不会
抹掉你离开的那条分支——离开的分支仍然留在文件里。

| 命令 | 作用 | 什么时候用 |
|---|---|---|
| `/tree` | 在当前会话文件内移动，列出当前分支和可选的替代分支 | 相关备选方案放在一起 |
| `/tree <序号>` | 切到某个分支（模型上下文随之切换） | 换个思路继续 |
| `/fork [序号]` | 从某个更早的**用户消息**分叉出一个**新会话文件** | 替代方案是独立的工作 |
| `/clone [名字]` | 把当前分支整体复制成新会话 | 想要一份当前状态的副本 |

```
> /tree
session 20261111-170506.385055000 — 3 messages, 2 branch(es)

  [1] 000000025c88  BRANCH first question
  [2] 0000000539a0  BRANCH alternative answer
→ [3] 00000006d4c0  mockllm branch answer (user messages: 2)

alternative branches:
  [4] 00000003d240    mockllm branch answer (user messages: 1)

use /tree <index> to switch to a branch
```

分叉出的会话是独立文件，原会话不受影响；新会话的 header 里记着 `parentSession`，可以
用 `harness -session <id>` 继续。

会话文件格式（v2）在 pi 的格式基础上做了简化：entry 类型有 `message` / `model_change` /
`compaction` / `branch_summary` / `session_info`，外加一个 `leaf_pointer` 记录当前所在
分支的位置（重载会话时能回到你正在走的那条分支）。旧的 v1 线性格式在加载时迁移成树
（内存里），并在**首次写入前**写回文件、留下 `<id>.jsonl.v1.bak` 备份（细节见
[config.md](config.md)）。
