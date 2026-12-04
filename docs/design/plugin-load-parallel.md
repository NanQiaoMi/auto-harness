# 设计文档：插件加载并行化（R2-8）

> 状态：**已拍板（2026-12-03）：先测量再决定 → 已测量（R6-1，2026-12-05）：R2-8 关闭**，数据见 §8
> 日期：2026-12-02　作者：lead（§8 测量：2026-12-05）
> 测量结论（§8）：典型 3–5 个插件热启动串行加载 25–265ms，低于 §4 的 300ms 线，**方案 A 保持现状，不提方案 C 的卡**。原生插件安装/升级后第一次启动在 macOS 上每个多约 0.5s，属于系统的一次性检查，不是加载器的串行开销（§8.4）。
> 结论先行（原文）：**建议先测量、再决定做不做**；如果做，采用"两阶段 Setup + 按扩展名分区"方案，需要一次 `ext.Extension` 接口变更，属于跨包破坏性改动，收益取决于插件数量。

---

## 1. 问题

`runtime/extensions.go` 目前**串行**加载每个插件：`extensionLoader.build()` 收集扩展，`ext.Manager.Load` 逐个调用 `Setup(api)`。每个进程插件在 Setup 时启动子进程、握手、注册工具。

- 单插件启动 ~50–200ms（进程启动 + 握手）；
- 装了 8 个插件的用户每次启动要串行等 0.4–1.6s；
- `serve` 每次新建运行时都会走这条路，启动延迟直接变成接口延迟。

## 2. 为什么不能直接 `go func(){ ext.Setup(api) }()`

`ext.API` 是**共享且可变**的：`Setup` 期间扩展会往统一注册表里注册工具、命令、hook、skill，写 scope 栈（`api.Scope` / 权限上下文）。并发调用会造成：

- 注册表写入竞争（现在只有一个 mutex 保护注册，但 scope 栈是"当前扩展"的语义状态，并发下会串）；
- 扩展 A 的 scope 泄漏给扩展 B（安全问题：插件 B 拿到插件 A 的权限上下文）；
- 失败回滚语义丢失（部分注册需要撤销）。

`ext.Manager` 的 `loaded []loadedExtension` 与 Teardown 逆序释放也依赖顺序。

## 3. 方案对比

### 方案 A：保持串行（0 改动）

- 优点：零风险。
- 缺点：启动延迟随插件数线性增长。
- 适用：插件数 ≤ 3 时，收益小于改动成本。

### 方案 B：两阶段 Setup + 每扩展独立 scope（推荐，若要做）

把 `Setup` 拆成两步：

```go
type Extension interface {
    Name() string
    // Stage 在独立 scope 里准备资源，允许并发。
    Stage(scope *Scope) error
    // Commit 把准备好的注册项按确定顺序合并进主注册表，串行。
    Commit(api *API) error
}
```

- `Stage` 并发执行（启进程、握手、收集要注册的工具定义，但不落全局注册表）；
- `Commit` 串行执行，顺序与现在的 `sort` 结果一致（保证工具顺序、hook 顺序稳定）；
- 兼容层：只实现 `Setup` 的旧扩展用 `Setup` 包成 `Stage=no-op, Commit=Setup`，**行为与顺序完全不变**；
- scope 由 `Scope` 类型承载（只读的配置视图 + 延迟提交的注册队列），不存在"当前扩展"的全局状态。

风险：接口变更影响 `ext/`、`runtime/extensions.go`、`sdk/go/extsdk`、`examples/extensions/*`、所有测试。属于**跨包 + SDK 破坏性改动**，需要版本化（`sdk/schemas` 已有 schema 版本机制）。

### 方案 C：只并行进程启动，Setup 仍串行

`ProcessExtension.Start()` 提到并发阶段（进程启动+握手），`Setup` 里的注册仍串行。

- 优点：不改 `Extension` 接口，收益大约是总延迟的 60–70%（进程启动占大头）。
- 缺点：setup 本身的 JSON-RPC 交互仍串行；实现上要引入"预启动句柄"，把 `ProcessExtension` 的生命周期切成两段，复杂度并不低。

## 4. 推荐

先做**测量**，再决定：如果典型配置（3–5 个插件）的加载时间 < 300ms，方案 A 保持现状；如果 ≥ 800ms，做方案 C（改动小、不改接口）；只有在插件生态起来（≥ 8 个常用插件）时才做方案 B。

测量方式（一个分支、一张小卡）：

```
go test ./runtime/ -run PluginLoad -bench . -benchtime 5x
# 或者：harness -plugin-* 启动到第一次模型请求的耗时（用 fake provider）
```

输出：插件数 × 加载耗时曲线，写进 `docs/observability.md`。

## 5. 对既有约束的影响（方案 B）

| 约束 | 影响 |
|---|---|
| 零外部依赖 | 无 |
| 安全 | scope 隔离**改善**了现状（现在没有隔离）；但 Commit 阶段若漏做权限校验会引入提升风险，必须在 Commit 里复用现有 perm 检查 |
| 兼容 | 旧扩展自动降级为串行行为；SDK 需要 minor 版本升级并保留 `Setup` 适配层 |
| 可回滚 | 接口变更是"加法"（新增方法）+ 适配层，回滚只需 revert |

## 6. 验收（如果决定做）

1. 旧扩展（只实现 `Setup`）行为与顺序完全不变：现有全部测试不改一行通过；
2. 8 个假插件（每个 sleep 100ms）加载时间从 ~800ms 降到 ~250ms（测量脚本）；
3. 并发 Stage 下 `-race` 通过；scope 隔离测试：插件 A 拿不到插件 B 的权限上下文；
4. 失败回滚：任一 Stage 失败，已启动的进程全部 Teardown，不残留子进程。

## 7. 需要所有者拍板的点（2026-12-03 已决定：1 = 先测量；2、3 按建议，方案 B 暂不做）

1. 先测量（推荐）还是直接做方案 C？
2. 若做方案 B，是否接受 `ext.Extension` 接口变更 + SDK minor 升级？
3. 插件数量达到多少时值得做？（建议阈值：常用插件 ≥ 8 个，或启动耗时 ≥ 800ms）

---

## 8. 测量结果（R6-1，2026-12-05）

### 8.1 环境

| 项 | 值 |
|---|---|
| Go | go1.26.7 darwin/amd64 |
| 机器 | macOS 13.7.8 / Intel Core i7-8750H @ 2.20GHz / 12 逻辑核 |
| python3 | `/usr/bin/python3` → Command Line Tools 的 Python 3.9.6 |
| 宿主负载 | 测量前后 1 分钟 load average 3.6–4.5（共享机器，非空闲） |
| 命令 | `go test ./runtime/ -run '^$' -bench PluginLoad -benchtime 6x -count 3 -v` |

### 8.2 方法

- **夹具是真实插件进程**，实现真实握手协议（`manifest` 声明 1 个工具，`shutdown` / EOF 退出），不是 sleep：
  - `native`：`runtime/testdata/pluginfixture/main.go` 用 `extsdk` 编译出的 Go 二进制；
  - `python3`：同目录 `plugin.py`，只用标准库。
- **走生产路径**：`extensionLoader.build()`（目录发现 + `plugin.json` 解析）→ `loadExtensionSet()`（逐个 `Manager.Load` → `Setup`，即现在的串行实现）。计时从 `build()` 前到最后一个 `Setup` 返回。
- **判定加载成功**：`loadExtensionSet` 返回 nil，且每个进程插件都满足 `ProcessExtensionLoaded` 与 `Manifest().Name != ""`，数量等于 N；任一不满足 benchmark 直接失败，不会把「没起来」算成「很快」。
- **隔离**：harness 自己的 `HOME` 指向空目录（不混进本机装的插件），但通过 `plugin.json` 的 `env` 把真实 `HOME` 交给插件子进程。原因：空 `HOME` 会让 python3 启动多 30ms 左右（实测 `python3 -c pass`：真实 HOME 20ms，空 HOME 50ms），那是真实用户不会付的代价。第一版没做这一步，python 每个插件测出约 115ms，属于测量误差。
- **每个规模 6 次加载 × 3 轮**：第 1 次单独报 `cold-ms`（新写出的插件文件第一次启动），其余 5 次报中位数 `warm-median-ms`；表中取 3 轮的中位数。

### 8.3 数据（3 轮中位数，单位 ms）

| 插件数 | native 热启动 | python3 热启动 | native 冷启动（首启） | python3 冷启动 |
|---:|---:|---:|---:|---:|
| 1 | 11.0 | 51.4 | 590 | 52.5 |
| 3 | 25.7 | 154.1 | 1494 | 155.3 |
| 5 | 45.5 | 256.4 | 2571 | 257.2 |
| 8 | 71.4 | 411.3 | 4258 | 410.7 |

三轮原始值（`warm-median-ms`）：native 1→8.1/11.0/13.2，3→26.6/25.7/25.5，5→45.5/46.5/42.2，8→68.5/71.4/73.7；python3 1→51.5/51.4/51.5，3→154.6/153.7/154.1，5→255.1/256.4/265.0，8→409.1/411.3/425.4。

每个插件的成本基本线性：native 约 9ms，python3 约 51ms（其中解释器启动约 20–40ms）。加载器自身的开销（发现、解析、注册）包含在 native 的 9ms 里，量级很小。

### 8.4 native 冷启动：macOS 对新二进制的一次性检查

native 冷启动每个插件多约 0.5s。单独验证（不经 harness）：

```
cp fx fx-a; cp fx fx-b
fx-a 0.50s → fx-a 0.01s → fx-a 0.01s → fx-b 0.63s → fx-b 0.01s
```

同一个文件只在**第一次执行**慢，换一个新拷贝又慢一次。这是 macOS 对新出现的未公证可执行文件做的首次检查，按文件付一次，与插件数量、加载顺序无关。真实用户只会在**安装或升级 Go/Rust 这类原生插件后的第一次启动**遇到；python 等解释型插件不受影响（解释器早已检查过）。

方案 C（并行启动进程）能否让这段检查重叠没有测，即便能，也只省一次性的首启时间，不改变 §4 的判断依据（典型配置的日常启动）。如果以后要处理，更直接的做法是在 `harness plugin install` 结束时把新二进制启动一次「预热」，这是另一张卡，不在 R2-8 的范围内。

### 8.5 结论

| §4 阈值 | 实测（3–5 个插件，热启动） | 结论 |
|---|---|---|
| < 300ms → 方案 A 保持现状 | native 26–46ms，python3 154–256ms | **满足，R2-8 关闭** |
| ≥ 800ms → 做方案 C | 只有 native 首启（1.5–2.6s）超过，属于 §8.4 的一次性代价 | 不提方案 C 的卡 |

参考：8 个 python 插件热启动约 411ms，仍低于 800ms；§7 第 3 点的「常用插件 ≥ 8 个」到来之前不必重新评估。

### 8.6 局限

- 只测了一台 macOS（Intel）机器，负载非空闲；Linux 上进程启动通常更快，Windows 上按 R6-7 的清单插件目前发现不了（可执行位判定），无法测。
- 夹具只声明 1 个工具；声明很多工具的插件，握手 JSON 更大，但量级不会改变结论。
- 本次只新增 benchmark 与夹具（`runtime/plugin_load_bench_test.go`、`runtime/testdata/pluginfixture/`），**插件加载行为一行未改**。

