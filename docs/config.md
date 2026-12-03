# 配置与会话的版本化

配置（`config.json`）和会话转录（JSONL）都是会被用户长期保存、跨 harness 版本反复读取
的文件。在版本化之前，格式一变就只能靠「读不出来就报错」发现：用户看到的就是一条
`json: cannot unmarshal ...`，而 harness 没有任何办法判断这是一份旧文件、一份写错了的
文件，还是一份更新的 harness 写的文件。

这一轮给两个文件都加上显式版本号，并把「迁移」和「写盘」拆成两件事。

## 配置文件的版本

优先级没有变：内置默认 < `~/.harness/config.json`（或 `HARNESS_CONFIG` 指定的文件）<
环境变量 < CLI flag。

| 版本 | 含义 |
|---|---|
| 省略 `version` | 版本 1：加版本号之前写下的文件 |
| `1` | 同上，显式写出 |
| `2` | 当前格式 |

加载路径（`config.Load`、`config.LoadFile`、`config.Parse`）对版本 1 的文件做**只读迁移**：

- 解析在内存里完成，得到的是当前结构的 `Config`（`Config.Version == 2`）；
- 用户的原文件一个字节都不动，也不会产生备份；
- 之后的运行、`doctor`、评测子进程都用这份内存里的配置。

v1 → v2 这一步本身只引入 `version` 键：所有字段名、含义都没变。它仍然是一个有名字的
迁移步骤，而不是一句赋值，因为下一步（v2 → v3 或更后面的重命名）要有地方落笔，见
「版本演进规则」。

**未知的更高版本直接拒绝**，不做尽力解析：

```text
harness config: config: /home/u/.harness/config.json: this config is from a newer harness: file version 3, this build reads up to 2
```

猜一个没见过的版本的语义，结果就是悄悄改写用户的配置。所以 `> VersionCurrent` 是错误，
不是警告；文件不解析、不备份、不重写。

加载时未知键仍然是忽略的（回滚到旧构建时，旧构建不认识的键不该让新文件读不出来）；
但它们不会永远隐形：`migrate` 会把 schema 里没有的顶层键列出来。

## `harness config migrate`

这是**唯一**会把迁移结果写回磁盘的路径：

```bash
harness config migrate                  # HARNESS_CONFIG 或 ~/.harness/config.json
harness config migrate -config ./team/ci.json
harness config migrate -dry-run         # 只报告，不写盘、不备份
```

写回的顺序：

1. 读取并解析原文件；解析失败就停在这里，不会留下半截备份。
2. 把原始字节复制到 `config.json.bak.<UTC 时间戳>`（同目录，`O_EXCL` 创建，
   已有备份绝不覆盖）。
3. 通过同目录临时文件 + `rename` 原子替换原文件，保留原文件权限。

输出示例：

```text
config: /home/u/.harness/config.json
version: 1 -> 2
backup: /home/u/.harness/config.json.bak.20261202T031500.123456789Z
unknown keys (ignored): approval
```

幂等：文件已经是当前版本时，`migrate` 只打印 `version: 2 (current)`，不写、不备份、
不重新格式化。`migrate` 不是格式化工具，用户没要求改的文件就保持原样。

写回的边界（诚实说明）：

- 迁移经由 typed schema 重新生成文件：顶层未知键会被列出并丢弃，**嵌套块里 schema 不认识
  的键会被静默丢弃**。所以 `migrate` 适合用在已知格式的配置上，不适合给「带扩展字段」的
  文件做保真搬运。
- 输出按字段名排序、统一两空格缩进，键顺序不保留（JSON 的键顺序本来也没有语义）。
- 备份名用 UTC 时间戳；同一纳秒内重复调用会加 `-1`、`-2` 后缀，已有备份不会被覆盖。
- 配置文件是符号链接时（dotfiles 仓库的常见做法），写回落在真实文件上，链接仍是链接；
  备份放在你指定路径旁边。
- 两个进程同时 `migrate` 同一份文件没有加锁；先备份后原子替换保证不会写出半截文件，但
  后写者赢。正常使用（一个用户、一次升级）不会碰到。

## 版本演进规则

改配置格式时按这几条走：

1. **字段改名、改类型、改语义、搬进别的块**都算破坏性变更，必须升版本；不许在同一个
   版本号下悄悄换含义。
2. `config.VersionCurrent` 加一，并在 `config/version.go` 的 `migrations` 里加一步
   `migrateVNToVN+1`：把旧写法在**原始 JSON 层**折叠成新写法（`map[string]json.RawMessage`
   是迁移边界，typed struct 不是兼容承诺）。
3. 迁移链必须逐跳完整：`migrateRaw` 从文件声明的版本一路走到当前版本，缺一步就报错，
   不许跳版本。
4. 老代码读新文件：拒绝。新代码读老文件：必须能读，因为它带着完整的迁移链。
5. 迁移只改内存；写盘只发生在 `config migrate`，且必须先备份。
6. 每个版本配一份 v1 夹具 JSON 和测试，断言三件事：迁移后的结构正确、原文件字节没变、
   `migrate` 的备份内容等于原文。
7. **删字段**分两步：先在某个版本里停止使用但继续解析（弃用），下一个版本再删。

`config/version_test.go` 就是这套规则的模板：`TestDetectVersion`、`TestParseVersion1MigratesInMemory`、
`TestMigrateFileBacksUpAndStamps`、`TestMigrateFileLeavesCurrentVersionAlone`、
`TestLoadRejectsNewerConfigVersion`。

## 会话转录的版本

会话是 JSONL：第一行是 `{"type":"session",...}` header，后面是树形 entry。header 一直有
`version` 字段，现在的规则是显式按它解析：

| 首行 | 解释 |
|---|---|
| header 带 `version: 2` | 当前树形格式 |
| header 没有 `version` | 当前树形格式（兼容早期只写 header 的构建） |
| header 带 `version: 1` | v1 线性格式，`kind` 记录，读入时在内存里迁移成树，首次写入前改写文件 |
| 首行是 `kind` 记录、没有 header | v1 线性格式文件，同上 |
| header 的 `version > 2` | 拒绝：`this session is from a newer harness` |

- header 必须是第一条记录：中途再出现一个 header 会静默重置已经读到的树，所以现在直接
  报错。
- 树形会话里混进 `kind` 记录同样报错，而不是丢掉其中一种读法能读到的内容。
- `Load` 只读：**读取时不改写任何现有会话文件**。v1 文件被读进来后，内存里就是当前树形
  结构；写回磁盘发生在第一次追加之前，见下一节。
- 新会话用 `session.VersionTree` 写 header，`Fork` 出来的会话同理。
- 会话 ID 本身是「定长时间戳 + 定长随机后缀」，与文件格式版本无关；格式、排序保证与
  旧 ID 兼容性见 [sessions.md](sessions.md#会话-id-格式)。

### v1 在首次写入前迁移成树格式并留 `.v1.bak` 备份

从前 `Append` 直接把树 entry 追加到 v1 文件末尾，于是同一个文件里前半段是 `kind` 记录、
后半段是 `type` entry，第二次 `Load` 就报 `line N: entry before header`，整个会话打不开。
现在迁移发生在**第一次写之前**（`Append` / `SetModel` / `SetName` / `SetTodos` 都会先走
`session.ensureWritable`），`Load` 依旧只读：只是打开看一眼、或者 `-list-sessions` 的
会话，文件保持原样。

重写顺序与 `harness config migrate` 一致：

1. 先把迁移前的原文备份成 `<id>.jsonl.v1.bak`：`O_EXCL` 创建并 `fsync`，已有备份不会被
   覆盖，重复迁移退到带时间戳的名字（`.v1.bak.<stamp>-<n>`）；
2. 把整棵树（header + 按追加顺序的全部 entry，header 的 `version` 写 2）写入**同目录**的
   临时文件 `.<id>.jsonl.migrate-*`，`fsync` 后 `chmod` 回原文件权限；
3. `rename` 覆盖原文件——只有这一步会动会话文件，`rename` 是原子的，之后顺手 `fsync`
   目录项；
4. 以追加模式打开原文件，`Append` 再照常写新 entry。

v1 meta 记录里的 `model`、`name`、`parent_session` 会被补成 `model_change` /
`session_info` entry 和 header 字段，所以迁移后重新加载仍然能拿到模型和名字（否则会话
列表里这两项会消失）。

失败路径：备份、临时文件、`fsync`、`rename` 任一步出错，或者在 `Load` 之后文件大小变了
（说明别的进程写过它，重写会丢掉那条记录），迁移**不做任何替换**——原文件逐字节不变、
临时文件删除、会话仍然可读，但此后每次写都返回带原因的错误：

```
session <id>: not writable: the v1 transcript was not migrated, the file is unchanged: <cause>
```

不会留下「一半 v1 一半树」的半写文件；要重来，重新 `Load` 即可。

## 兼容与回滚

- v2 配置文件与 v1 的差别只有多了一个 `version` 键，字段名一律没变。因此**旧构建
  （版本化之前的 harness）能直接读 v2 文件**：它没有 `version` 字段，`encoding/json`
  会忽略这个键。回滚 = 把二进制换回去，或者用 `config.json.bak.*` 覆盖回来。
- 只有「版本比当前构建更高」的文件会被拒绝，这正是想要的：拒绝发生在用户升级了 harness、
  后来又降级的时候，而不是误伤存量配置。
- 会话文件同理：v2 的 header 形状没有变。
- 回滚一份被迁移过的 v1 会话：`<id>.jsonl.v1.bak` 就是迁移前的原文，把它覆盖回
  `<id>.jsonl` 即可（每次迁移在备份名没被占用时只生成一份，不会被后一次迁移覆盖）。

## 测试

```bash
go test ./config/ -count=1 -run 'Version|Migrat|Backup' -v
go test ./session/ -count=1 -run 'Version|Header|Mixed|Legacy'
go test ./cmd/harness/ -count=1 -run 'Config(Migrate|Command)'
```

`config/version_test.go` 覆盖版本识别、只读迁移、迁移备份、幂等、dry-run 和更高版本拒绝；
`session/version_test.go` 覆盖三种可接受的首行、更高版本拒绝、header 顺序与混用记录；
`session/migrate_test.go` 覆盖 v1（有无 `version: 1` header 两种）在首次写入时迁移成树、
消息顺序、`.v1.bak` 内容等于迁移前原文，以及只读目录下迁移失败时原文件不变、追加报错；
`session/migrate_atomic_test.go` 用注入失败的 `rename` 覆盖替换的最后一步；
`cmd/harness/config_cli_test.go` 覆盖 `migrate` 的备份、默认路径、dry-run 和拒绝路径。
