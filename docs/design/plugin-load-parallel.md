# 设计文档：插件加载并行化（R2-8）

> 状态：**已拍板（2026-12-03）：先测量再决定**，执行见 [roadmap-v3 R6-1](../roadmap-v3.md)（roadmap-v3 §6 R2-8）
> 日期：2026-12-02　作者：lead
> 结论先行：**建议先测量、再决定做不做**；如果做，采用"两阶段 Setup + 按扩展名分区"方案，需要一次 `ext.Extension` 接口变更，属于跨包破坏性改动，收益取决于插件数量。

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
