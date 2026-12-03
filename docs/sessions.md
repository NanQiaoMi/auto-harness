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

## 会话 ID 格式

会话 ID 就是文件名去掉 `.jsonl`，由「定长时间戳 + 定长随机后缀」两段组成：

```
20261203-115742.123456789-9f2c0a1d4b6e8f30
└────── 时间戳（25 字符）──────┘ └─ 后缀（17 字符）─┘
```

- 时间戳：UTC，布局 `20060102-150405.000000000`，与旧版本完全一致，始终 25 字符；
- 后缀：`-` 加 16 位小写十六进制（8 字节 `crypto/rand`），始终 17 字符。

为什么要随机后缀：Windows 的系统时钟精度低，同一 tick 内连续创建两个会话会得到同一个
时间戳。会话文件用 `O_EXCL` 创建，第二个会话于是直接失败（CI 日志里的
`fork: open …: The file exists.`）。「新建会话后立刻分叉」和「并发创建子代理会话」都会
踩到；macOS/Linux 上概率低，但同样是时钟决定 ID 的竞态。随机后缀让同一 tick 的会话也
互不相同，ID 不再由时钟单独决定。

为什么不用「`O_EXCL` 冲突时递增重试」：重试仍然把时钟当成共享键，而且 `-2` / `-10`
长度不同，会让字典序把 `-10` 排在 `-2` 前面，得额外补零；随机后缀直接消掉冲突来源，
两个构造函数保持一次 `O_EXCL` 创建、失败就如实报错。

排序：时间戳在前且定长，后缀也定长，因此**普通字符串比较仍然是创建时间序**。同一 tick
内的两个会话谁先谁后不保证——它们本来就没有可区分的时间先后。旧 ID（纯时间戳）与新 ID
混排时，时间戳相同的情况下旧 ID 是新 ID 的前缀，会排在前面；同一时刻的先后没有意义，
不影响列表按时间排序。

兼容性：ID 格式只影响文件名，没有任何读取路径解析时间戳。

| 位置 | 是否解析 ID 格式 | 说明 |
|---|---|---|
| `session.Load` | 否 | 直接把 ID 拼成 `<id>.jsonl`，旧 ID 照常读取、追加、迁移 |
| `session.List` / `inspectFile` | 否 | ID 以 header 为准，文件名只作兜底；排序用 header 的 `timestamp` |
| `session` v1 迁移 | 否 | 备份名从文件名取 `<id>`，后缀里的 `-` 不影响 |
| `serve.validSessionID` | 否 | 只拒绝 `/`、`\`、`..`，新后缀能通过 |
| `-session <id>` | 否 | 原样传给 `session.Load` |
| RPC 的 `session.new` / `session.fork` | 否 | 返回 `Meta.ID`，客户端原样回传 |
