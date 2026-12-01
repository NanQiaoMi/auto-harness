# R3-6 包边界审视

> 卡号：R3-6　｜　目录：`/tmp/ah-r3-6-arch`（git worktree，detached HEAD `94c2919`）
> 性质：**只读审视**。本卡只产出本文件，不改任何产品代码（见 §7）。
> 数据来源：全部数字由 §1.2 的命令当场跑出，未凭印象。

---

## 0. 数据快照

| 指标 | 数值 | 出处 |
| --- | --- | --- |
| 默认包数（`go list ./...`） | **56** | A1 |
| 加 `e2e` build tag 后的包数 | **57** | A2 |
| 顶层命名空间（第一段路径） | **50**（`cmd` / `sdk` / `telemetrybackend` 各有子包） | A3 |
| 内部 import 边（包级，去重） | **159** | A4 |
| 56 个包的产品代码 | **74700 行 / 268 文件** | A8 |
| 56 个包的测试代码 | **46473 行 / 243 文件** | A8 |
| 全部 `.go`（`-not -path './evals/*'`，含 `e2e` 与 `packs/*/workspace` 夹具） | **124889 行** | A9 |
| 外部依赖 | **0**（`go.mod` 只有 module + go 行，无 `go.sum`） | A10 |
| 零内部依赖的包（出度 0） | **23 / 56** | A5 |

> **56 与卡面「57 个顶层包」的差异已对平**：`e2e/` 带 `//go:build e2e`，默认 `go list ./...` 不计入；`go list -tags e2e ./...` 恰为 **57**。另：`evals/` 下 12 个嵌套 `go.mod`、`packs/coding/evals/*/workspace` 下 5 个嵌套 `go.mod` 是 eval 夹具，属于独立模块，本来就不在 `./...` 里。

---

## 1. 方法

### 1.1 环境

```
go version go1.26.7 darwin/amd64
module github.com/NanQiaoMi/auto-harness
go 1.26.7
```

### 1.2 命令清单（原样，可直接复现）

**A1　包数**

```sh
go list ./... | wc -l                      # 56
go list -f '{{.ImportPath}}' ./... > /tmp/pkgs.txt   # 56 行
```

**A2　含 e2e tag 的包数**

```sh
go list -tags e2e ./... | wc -l            # 57
```

**A3　顶层命名空间**

```sh
go list ./... | sed 's#.*auto-harness/##' | cut -d/ -f1 | sort -u | wc -l   # 50
```

**A4　依赖关系原始数据**

```sh
go list -f '{{.ImportPath}}: {{join .Imports " "}}' ./... | head -20
```

输出前 20 行（报告里所有依赖结论都基于完整 56 行）：

```
github.com/NanQiaoMi/auto-harness/agent: bytes context crypto/sha256 encoding/hex encoding/json errors fmt github.com/NanQiaoMi/auto-harness/contextmgr github.com/NanQiaoMi/auto-harness/ext github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/session github.com/NanQiaoMi/auto-harness/tools github.com/NanQiaoMi/auto-harness/verify io regexp strings sync time
github.com/NanQiaoMi/auto-harness/agentprofile: bytes encoding/json fmt github.com/NanQiaoMi/auto-harness/config github.com/NanQiaoMi/auto-harness/envsubst github.com/NanQiaoMi/auto-harness/llm io os path/filepath regexp sort strings
github.com/NanQiaoMi/auto-harness/audit: crypto/sha256 encoding/hex encoding/json fmt os path/filepath strings sync time
github.com/NanQiaoMi/auto-harness/cmd/harness: bufio context encoding/json errors flag fmt github.com/NanQiaoMi/auto-harness/agent github.com/NanQiaoMi/auto-harness/audit github.com/NanQiaoMi/auto-harness/config github.com/NanQiaoMi/auto-harness/envprobe github.com/NanQiaoMi/auto-harness/eval github.com/NanQiaoMi/auto-harness/executor github.com/NanQiaoMi/auto-harness/ext github.com/NanQiaoMi/auto-harness/gitkit github.com/NanQiaoMi/auto-harness/jsonout github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/mcp github.com/NanQiaoMi/auto-harness/orchestrator github.com/NanQiaoMi/auto-harness/pack github.com/NanQiaoMi/auto-harness/perm github.com/NanQiaoMi/auto-harness/plugins github.com/NanQiaoMi/auto-harness/rpc github.com/NanQiaoMi/auto-harness/runtime github.com/NanQiaoMi/auto-harness/sandbox github.com/NanQiaoMi/auto-harness/serve github.com/NanQiaoMi/auto-harness/session github.com/NanQiaoMi/auto-harness/skilldraft github.com/NanQiaoMi/auto-harness/tools github.com/NanQiaoMi/auto-harness/toolspec github.com/NanQiaoMi/auto-harness/traceview github.com/NanQiaoMi/auto-harness/tui github.com/NanQiaoMi/auto-harness/workflow io os os/exec os/signal path/filepath runtime sort strconv strings sync sync/atomic syscall time
github.com/NanQiaoMi/auto-harness/cmd/mockllm: encoding/json flag fmt log net/http strings
github.com/NanQiaoMi/auto-harness/cmd/plugin-registry-sign: crypto/ed25519 crypto/rand crypto/x509 encoding/pem flag fmt github.com/NanQiaoMi/auto-harness/plugins os path/filepath strings
github.com/NanQiaoMi/auto-harness/config: encoding/json fmt github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/mcp github.com/NanQiaoMi/auto-harness/perm github.com/NanQiaoMi/auto-harness/secret net/url os path/filepath strings time
github.com/NanQiaoMi/auto-harness/contextmgr: context crypto/sha256 encoding/hex encoding/json fmt github.com/NanQiaoMi/auto-harness/llm math os path/filepath strings sync sync/atomic time unicode/utf8
github.com/NanQiaoMi/auto-harness/egress: fmt strings
github.com/NanQiaoMi/auto-harness/envprobe: bufio context encoding/json fmt os os/exec path/filepath regexp runtime sort strings sync time
github.com/NanQiaoMi/auto-harness/envsubst: fmt os strings
github.com/NanQiaoMi/auto-harness/eval: bufio bytes context encoding/json errors fmt github.com/NanQiaoMi/auto-harness/config github.com/NanQiaoMi/auto-harness/jsonout github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/perm github.com/NanQiaoMi/auto-harness/verify io io/fs os os/exec path/filepath regexp sort strconv strings sync time
github.com/NanQiaoMi/auto-harness/executor: bytes context crypto/rand encoding/hex errors fmt io io/fs os os/exec path path/filepath runtime strconv strings sync syscall time
github.com/NanQiaoMi/auto-harness/ext: bufio context encoding/json errors fmt github.com/NanQiaoMi/auto-harness/contextmgr github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/sandbox github.com/NanQiaoMi/auto-harness/tools io os os/exec path/filepath reflect sort strings sync time
github.com/NanQiaoMi/auto-harness/frontmatter: fmt strings
github.com/NanQiaoMi/auto-harness/gitkit: bytes context crypto/rand encoding/hex encoding/json errors fmt github.com/NanQiaoMi/auto-harness/tools os os/exec path/filepath sort strconv strings sync time
github.com/NanQiaoMi/auto-harness/jsonout: encoding/json fmt github.com/NanQiaoMi/auto-harness/ext github.com/NanQiaoMi/auto-harness/llm github.com/NanQiaoMi/auto-harness/session github.com/NanQiaoMi/auto-harness/todo github.com/NanQiaoMi/auto-harness/verify io strings sync
github.com/NanQiaoMi/auto-harness/jsonschema: bytes encoding/json fmt io math regexp sort strconv strings
github.com/NanQiaoMi/auto-harness/knowledge: bufio bytes context crypto/sha256 encoding/hex encoding/json fmt github.com/NanQiaoMi/auto-harness/textutil github.com/NanQiaoMi/auto-harness/web io/fs math net/url os path/filepath regexp sort strings sync time unicode/utf8
github.com/NanQiaoMi/auto-harness/llm: bufio bytes context crypto/sha256 encoding/base64 encoding/binary encoding/hex encoding/json errors fmt github.com/NanQiaoMi/auto-harness/jsonschema image image/gif image/jpeg image/png io net/http os path/filepath regexp sort strings sync time
```

**A5　入度（被多少个包 import，产品代码口径）**

```sh
go list -f '{{.ImportPath}} {{join .Imports " "}}' ./... \
  | cut -d' ' -f2- | tr ' ' '\n' \
  | grep '^github.com/NanQiaoMi/auto-harness/' \
  | sed 's#.*harness/##' | sort | uniq -c | sort -rn
```

> 注意：直接 `tr ' ' '\n'` 而不用 `cut -d' ' -f2-` 会把每行首字段（包自己的路径）也算进去，结果一律 +1。本报告用上面的写法。

**A6　出度（直接 import 的内部包数）**

```sh
go list -f '{{.ImportPath}} {{join .Imports " "}}' ./... \
  | awk '{n=0; for(i=2;i<=NF;i++) if($i ~ /^github\.com\/NanQiaoMi\/auto-harness\//) n++; if(n>0) printf "%d %s\n", n, $1}' \
  | sed 's#github.com/NanQiaoMi/auto-harness/##' | sort -rn
```

**A7　传递闭包与 cmd/harness 可达集**

```sh
go list -deps ./cmd/harness > /tmp/deps_cmd_harness.txt
go list -deps ./cmd/harness | grep -c '^github.com/NanQiaoMi/auto-harness/'   # 51（含自身）
for p in ./runtime ./eval ./config ./tools ./sdk/go/rpcclient; do
  echo "$p: $(go list -deps $p | grep -c '^github.com/NanQiaoMi/auto-harness/')"
done
# ./runtime: 45   ./eval: 21   ./config: 16   ./tools: 10   ./sdk/go/rpcclient: 24
```

**A8　按包的代码量（产品 / 测试）**

```sh
prod=0; prodf=0; tst=0; tstf=0
for p in $(cat /tmp/pkgs.txt); do
  d=${p#github.com/NanQiaoMi/auto-harness/}
  for f in $d/*.go; do
    [ -e "$f" ] || continue
    n=$(wc -l < "$f")
    case "$f" in
      *_test.go) tst=$((tst+n)); tstf=$((tstf+1)) ;;
      *)         prod=$((prod+n)); prodf=$((prodf+1)) ;;
    esac
  done
done
echo "products=$prod files=$prodf; tests=$tst files=$tstf"
# products=74700 files=268; tests=46473 files=243
```

**A9　过胖文件排行（卡面指定命令）**

```sh
find . -name '*.go' -not -path './evals/*' -not -path './.git/*' | xargs wc -l | sort -rn | head -15
```

```
  124889 total
    1673 ./gitkit/checkpoint.go
    1637 ./agent/agent.go
    1255 ./eval/run.go
    1139 ./rpc/rpc_test.go
    1085 ./runtime/runtime.go
    1040 ./telemetry/memory.go
    1030 ./rpc/server.go
    1012 ./orchestrator/manager.go
     920 ./gitkit/gitkit_test.go
     912 ./contextmgr/contextmgr.go
     885 ./agent/agent_test.go
     849 ./tools/document.go
     817 ./perm/perm_test.go
     809 ./tools/process.go
```

**A10　无外部依赖**

```sh
cat go.mod        # module + go 两行
ls go.sum         # 不存在
find . -name go.mod -not -path './.git/*' | wc -l   # 18 = 1 根 + 17 个 eval 夹具
```

### 1.3 口径说明

- **入度**只算产品代码（`go list .Imports` 不含 `_test.go` 的 import）。把测试导入也算进来会整体 +1 到 +3，但 Top 10 的排序与本报告结论不变。
- **闭包**指 `go list -deps <pkg>` 里本模块的包个数（含自身）。
- 顶层包数 56/57 的差异见 §0 注。

---

## 2. 依赖图结论

### 2.1 入度表（前 10）

| # | 包 | 入度 | 谁 import 它（A5 输出） |
| --- | --- | --- | --- |
| 1 | `llm` | **19** | agent, agentprofile, cmd/harness, config, contextmgr, eval, ext, jsonout, mcp, memory, orchestrator, perm, rpc, runtime, session, shellext, telemetryext, tools, verify |
| 2 | `ext` | **11** | agent, cmd/harness, jsonout, perm, plugins, rpc, runtime, sdk/go/extsdk, shellext, telemetryext, verify |
| 2 | `tools` | **11** | agent, cmd/harness, ext, gitkit, mcp, orchestrator, runtime, shellext, toolforge, toolspec, verify |
| 4 | `config` | **6** | agentprofile, cmd/harness, eval, pack, runtime, verify |
| 4 | `executor` | **6** | cmd/harness, runtime, tools, toolsmith, toolspec, verify |
| 6 | `contextmgr` | **5** | agent, ext, memory, rpc, runtime |
| 6 | `perm` | **5** | cmd/harness, config, eval, pack, runtime |
| 6 | `session` | **5** | agent, cmd/harness, jsonout, rpc, runtime |
| 9 | `plugins` | **4** | cmd/harness, cmd/plugin-registry-sign, pack, runtime |
| 9 | `sandbox` | **4** | cmd/harness, ext, plugins, runtime |

并列第 9（同为 4）还有 `todo`、`toolspec`、`verify`。
入度为 0 的 6 个包：`cmd/harness`、`cmd/mockllm`、`cmd/plugin-registry-sign`、`sdk/go/extsdk`、`sdk/go/rpcclient`、`sdk/schemas`（全是入口或对外 SDK，符合预期）。

**读法**：`llm` 是唯一的高入度中枢（19/56 = 34% 的包依赖它），但它的闭包只有 **2**（`llm` + `jsonschema`）——这是**健康的扇入**：大家都依赖它，它谁也不依赖。`executor` 同理（入度 6、出度 0），是干净的底层。

### 2.2 出度：`runtime` 是唯一的装配根

| 包 | 出度 | 闭包 | 产品行数 / 文件 |
| --- | --- | --- | --- |
| `runtime` | **37** | 45 | 6883 / 32 |
| `cmd/harness` | **26** | 51 | 6023 / 23 |
| `tools` | 8 | 10 | 6721 / 20 |
| `rpc` | 7 | 23 | 1668 / 3 |
| `pack` | 7 | 28 | 1397 / 6 |
| `verify` | 6 | 18 | 787 / 7 |
| `agent` | 6 | 20 | 2467 / 5 |
| `jsonout` | 5 | 20 | 495 / 5 |

`runtime` 直接 import 了 37 个内部包（占 56 的 66%），而它自己的入度是 **1**（只有 `cmd/harness`）。这就是"装配根"的典型形状：**所有知识汇到一点**。它本身不是问题（composition root 就该这样），但它有两个副作用：

1. `runtime` 无法被任何别的包复用或替换，任何"想用 runtime 但换一种驱动"的需求最后都只能落到 `cmd/harness`；
2. `runtime` 与 `cmd/harness` 合起来占了 **63 条出边**（37 + 26，全图 159 条边的 40%）。任何新增能力默认都会从这两个地方穿过，代码评审的分辨率会随规模下降。

配套证据：**56 个包里有 14 个只有一个上游消费者**（A5 反查）：

- 只被 `runtime` 用：`projcontext`、`shellext`、`egress`、`toolforge`、`telemetryext`、`telemetrybackend`
- 只被 `cmd/harness` 用：`serve`、`tui`、`workflow`、`skilldraft`、`traceview`、`runtime`
- 只被 `telemetrybackend` 用：`telemetrybackend/prompb`、`telemetrybackend/snappy`

即 1/4 的包处在"单消费者"状态。这不是错误，但说明这些包的**边界是"文件组织的延伸"，不是"独立契约"**——可能合并，也可能只是没人复用。

### 2.3 `cmd/harness` 的接线规模

| 指标 | 数值 |
| --- | --- |
| 直接 import 的内部包 | **26** |
| 传递可达的内部包（含自身） | **51 / 56** |
| 不可达的 5 个 | `cmd/mockllm`、`cmd/plugin-registry-sign`、`sdk/go/extsdk`、`sdk/go/rpcclient`、`sdk/schemas` |
| 产品代码 | 6023 行 / 23 文件 |
| 测试代码 | 1760 行 / 15 文件 |
| 最大文件 | `main.go` 651、`workflow_cli.go` 517、`plugin_cli.go` 511、`doctor.go` 504 |

`cmd/harness` 是整个图里**最大的接线处**：26 条出边 + 51 包闭包。它一个人承担了 CLI 分发、serve 适配（`serve_cli.go` 338 + `serve_workflow.go` 155）、tui 适配（`tui_repl.go` 258）、RPC 适配（`rpc.go` 139）、MCP 适配（`mcp_cli.go` 258）、workflow 适配（`workflow_cli.go` 517）。**这是本卡发现的最大结构性负债**（见 §5.6）。

### 2.4 循环

**编译期循环：0 个。** 全图 159 条边，无 `A→B` 且 `B→A` 的对（A4 数据直接判定）。

**逻辑循环（软环）：4 处，其中 2 处已被源码主动断开。**

已被断开的（源码自证，属于**正确**的设计动作，不建议合并回去）：

| 潜在环 | 断法 | 证据 |
| --- | --- | --- |
| `toolspec ⇄ tools` | 把"给模型用的 forge 工具"提到独立包 `toolforge` | `toolforge/toolforge.go:10`：「It lives outside `tools/` on purpose: toolspec imports tools, so a forge inside tools would be an import cycle.」 |
| `session ⇄ tools` | 把计划类型提到零依赖包 `todo` | `todo/todo.go:7`：「It deliberately depends on nothing else in the harness, so the session and tool packages can both use it without an import cycle.」 |

仍然存在的软环（不是 import 环，是**知识反向流动**：下层需要的能力，实现挂在上层）：

| # | 软环 | 现在的形态 | 见 |
| --- | --- | --- | --- |
| L1 | `config` → `mcp` → `tools` | `config` 为了一个 struct 字段 import 了 `mcp`，而 `mcp` 又 import `tools` / `llm` | §5.2 |
| L2 | `config` / `eval` / `pack` ⇄ `ext`（经 `perm`） | 它们只要 `perm.Set` 这个数据类型，却把 `perm → ext → tools` 整条链拉进来 | §5.3 |
| L3 | `runtime` ⇄ `serve` | **没有 import 边**：`serve` 出度 0，靠 `Backend`/`Run`/`Approver` 接口反转；但真实实现住在 `cmd/harness`（493 行），所以"runtime 能跑 serve"这件事在库里不成立 | §5.6 |
| L4 | 表现层 ⇄ 执行栈 | `jsonout`（渲染器）import `ext` + `verify` | §5.4 |

L1/L2/L4 是**可以在不动行为的前提下拆掉**的（见 §6 P0/P1）；L3 是**接口位置问题**，成本最高、优先级最低。

### 2.5 健康的部分（不要动）

- **23 / 56 个包出度 0**：`executor`、`web`、`workflow`、`serve`、`tui`、`egress`、`projcontext`、`secret`、`sandbox`、`todo`、`textutil`、`envsubst`、`envprobe`、`audit`、`jsonschema`、`frontmatter`、`telemetry`、`skilldraft`、`traceview`、`telemetrybackend/prompb`、`telemetrybackend/snappy`、`sdk/schemas`、`cmd/mockllm`。这是本仓库最值钱的资产：底盘干净，任何重构都有落脚点。
- **`executor`（1831 行）零内部依赖却入度 6**：命令执行/沙箱/进程管理的全部能力，谁都能用，谁都不必拖家带口。
- **`serve`（1934 行 / 7 文件）零内部依赖**：HTTP + SSE + 审批队列完全靠接口反转，可独立测试。

---

## 3. 小包合并候选

筛选条件（卡面）：**只被 1 个包 import 且产品代码 < 300 行**。

| 包 | 产品行数 | 文件数 | 唯一 importer | 测试行数 | 内容 | 建议 |
| --- | --- | --- | --- | --- | --- | --- |
| `projcontext` | **136** | 1 | `runtime` | 161 | 向上查找 `AGENTS.md` / `SYSTEM.md` 并套进系统提示 | **合并**（→ `runtime`） |
| `shellext` | **180** | 1 | `runtime` | 267 | `!` / `!!` 行内 shell 快捷方式 | **合并**（→ `runtime`） |
| `egress` | **240** | 1 | `runtime` | 124 | 出网域名白/黑名单策略 | **保留** |
| `traceview` | **284** | 1 | `cmd/harness` | 117 | JSONL 事件流 → 单文件 HTML 时间线 | **保留** |

边界候选（入度 2，< 300 行，一并列出供参考）：

| 包 | 产品行数 | importer | 结论 |
| --- | --- | --- | --- |
| `audit` | 250 | `cmd/harness`, `runtime` | 保留（追加写日志，语义独立） |
| `secret` | 218 | `config`, `runtime` | 保留（安全原语，被 config 依赖，合并会把 `secret://` 解析塞进 config） |
| `toolsmith` | 273 | `runtime`, `toolforge` | 保留（`toolspec` 的安装器，被 forge 复用；合并到 toolforge 会让 forge 变胖且语义混淆） |

### 3.1 合并收益与风险（逐个）

**`projcontext` → `runtime`（推荐）**

- 收益：-1 包、-1 边；零内部依赖，合并后 `runtime` 闭包不变（45）。语义上它和 `runtime/prompts.go`（218 行，系统提示拼装）是同一件事——`runtime/prompts.go:117` 调 `projcontext.Load(workdir)`、`:182` 调 `projcontext.Apply(base, p.files)`，两者已经在同一个流程里。
- 成本：297 行搬移（产品 136 + 测试 161），`runtime/prompts.go` 接纳后约 354 行，仍在合理区间。
- 风险：低。唯一注意点是 `projcontext` 的文档注释说明这是"数据不是代码"的安全前提，搬移时必须把包注释一起搬到新文件头，否则这句话会丢。

**`shellext` → `runtime`（推荐）**

- 收益：-1 包、-1 边。它是 `!` 快捷方式的实现，`runtime/runtime.go:131` 把 `*shellext.Shortcut` 直接挂在 `Runtime` 结构体上，`runtime/checkpoint_runner.go:24` 用 `shellext.Runner`。本质是 `Runtime` 的一个字段的实现细节被外置成了包。
- 成本：447 行搬移（含测试）；`runtime` 已经 32 个产品文件，加 1 个不成问题。
- 风险：低。注意 `shellext` 的注释强调"不走模型权限门，但走沙箱"——这是安全语义，搬移时注释必须保留。

**`egress` 不合并**

- 理由：它是**纯决策表**（0 内部依赖、240 行、124 行测试），而 `web`（唯一的策略执行者）在 `web/fetch.go:37` 用 `Allow func(rawURL string) error` 回调接收它，`runtime/egress.go:36` 做桥接。同时 `web` 自己已经有一套地址级检查（loopback / link-local / 云元数据，见 `web/fetch.go` 的 `safeDialContext`）。把 `egress` 并进 `web` 会让**域名策略**和**地址策略**两个机制混在一个包里，反而更难审。并进 `perm` 更糟：`perm` import `ext`，会让所有想用出网策略的地方被迫拖进扩展宿主。
- 结论：保持独立，它的成本就是一个包名。

**`traceview` 不合并**

- 理由：唯一 importer 是 `cmd/harness`，合并只能并进 `cmd/harness`（已 6023 行）或 `jsonout`（唯一语义邻居：也是事件流的呈现）。并进 `jsonout` 会让 `eval` 连带编译进 HTML 渲染（`jsonout` 的 importer 是 `cmd/harness` 和 `eval`），是净损失。并进 `cmd/harness` 是往最大的包里再塞 401 行。
- 结论：保持独立。它 0 内部依赖 + 单文件 + 自带测试，是一个很好的"工具型包"样本。

---

## 4. 过胖文件

数据源 A9（14 个文件，`head -15` 含合计行）。判据：不只看行数，看**单个函数的长度**、**关注的混合度**、**包内已有文件的组织程度**。

| # | 文件 | 行数 | 包内占比 | 最长的函数 | 判断 | 建议拆 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | `gitkit/checkpoint.go` | 1673 | 66%（/2548） | `restoreRefs` 107 | **关注点堆叠**：58 个函数塞了 6 件事——类型+Manager（L27-99）、git 子命令只读判定（L122-273）、快照捕获（L467-640）、恢复（L641-928）、ref 恢复（L929-1162）、index/stash（L1163-1221）、路径与 blob（L1222-1673） | **是** |
| 2 | `agent/agent.go` | 1637 | 66%（/2467） | `a.run` **325** | **单函数过大**：`a.run` 325 行（L528-853）＋`a.complete` 188 行是主体；包内已有 5 个产品文件（guard/fallback/retry…），说明作者本就在拆，这是剩下的核心循环 | **部分**（先拆 `a.run`） |
| 3 | `eval/run.go` | 1255 | 57%（/2214） | `r.runOne` 184 | **四件事**：套件执行（RunSuite/runOne）、子进程流解析（parseStream/streamStats/cappedBuffer）、检查器（runChecks/runCommandCheck/runFileMatchCheck/runJudgeCheck）、报告（buildReport 119 + markdownReport 99 + writeReport） | **是** |
| 4 | `rpc/rpc_test.go` | 1139 | 测试 | — | 测试文件，按协议面聚合合理 | 否 |
| 5 | `runtime/runtime.go` | 1085 | 16%（/6883） | `Build` **732** | **单函数过大**：文件只有 16 个函数，`Build`（L170-902）一个占 732 行＝文件的 67%；它不是乱，是"长"——40 段带注释的顺序装配，注释写着隐式顺序契约（"loads before the trust decision"、"joins the extension set last"、"registers after"） | **是（只按有序步骤拆）** |
| 6 | `telemetry/memory.go` | 1040 | 46%（/2270） | `Now` 60 | **宽而不深**：61 个函数、最长仅 60 行；但四类信号混在一个文件——trace（memorySpan/memorySpanHandle L141-）、metrics（memoryMetrics/memoryCounter/memoryHistogram L556-）、propagation（memoryPropagation/remoteParent L638-）、事件记录（RecordedEvent L16-） | **是**（成本最低） |
| 7 | `rpc/server.go` | 1030 | 62%（/1668） | `s.emitEvent` 104 | 44 个方法，本身不算失控；真正的问题是**协议与服务器同包**（§5.5），`server.go`+`commands.go` 已占包内 85% | **是（为分层，不为行数）** |
| 8 | `orchestrator/manager.go` | 1012 | 82%（/1238） | `m.Spawn` 98 | 包只有 2 个产品文件（`manager.go` 1012 + `tool.go` 226），manager.go 占全包 82%；任务生命周期（spawn/run/persist/report）没有分文件 | **是** |
| 9 | `gitkit/gitkit_test.go` | 920 | 测试 | — | 测试文件 | 否 |
| 10 | `contextmgr/contextmgr.go` | 912 | 60%（/1512） | `o.withDefaults` **146** | 包内已拆 estimator/summarizer/artifact/units，这里剩 Manager 主体 + Options 默认值；`withDefaults` 146 行是选项默认化，不是逻辑 | **弱建议**（挪 `withDefaults` 到 `options.go`） |
| 11 | `agent/agent_test.go` | 885 | 测试 | — | 测试文件 | 否 |
| 12 | `tools/document.go` | 849 | 13%（/6721） | `parseSheet` 91 | 两类关注点混装：工具定义+渲染（`newDocumentTool` 87、`d.render` 67）与 **OOXML 解析**（`extractWorkbookXML`、`parseSharedStrings`、`parseSheet`、`parseDocumentPages`，用 `archive/zip`+`encoding/xml`） | **是**（解析拆到 `tools/ooxml.go`） |
| 13 | `perm/perm_test.go` | 817 | 测试 | — | 测试文件 | 否 |
| 14 | `tools/process.go` | 809 | 12%（/6721） | `m.Start` 89 | 两类关注点：进程生命周期（Start/Stop/StopAll）与输出管道（`processSink` L493、`ringBuffer` L528） | **可选**（拆 `process_output.go`） |

### 4.1 拆不动的说明

- **`agent/agent.go` 的 `a.run`（325 行）拆得起，但文件级拆分不值得**：剩下的代码全是 `Agent` 的方法，把它们分散到 `agent_run.go` / `agent_complete.go` 只是把同一个接收者的方法摊开，读者仍要在两处之间跳。真正的收益在**把 `a.run` 内部的三段（收流 / 工具段 / settle 判定）变成三个方法**。风险中等：`a.run` 是主循环，`agent_test.go` 885 行覆盖密集，拆错会被测试抓到，属于"可控的中风险"。
- **`runtime.Build`（732 行）拆得起，但必须按"有序步骤"拆**：那些注释是隐式契约，抽成互相调用的函数会让人有机会乱序调用。正确姿势是抽成 `buildXxx` 但**只在一个地方顺序调用**。风险中偏高（信任决策 / 扩展注册顺序属于安全语义）。
- **`telemetry/memory.go` 是收益/成本比最好的一刀**：61 个函数、最长 60 行，说明它没有纠缠逻辑，纯粹是按信号类别堆在一个文件里。按 trace/metrics/propagation/records 拆 4 个文件，编译器全兜底。

---

## 5. 分层问题

### 5.1 现状（按闭包与出度还原的分层）

```
装配层      cmd/harness (出26, 闭包51)  ──  CLI / serve 适配 / tui 适配 / rpc 适配 / MCP 适配 / workflow 适配
              │
编排层      runtime (出37, 闭包45)      ──  唯一装配根；入度 1
              │           ├─ pack (闭包28)   ├─ rpc (闭包23)   ├─ eval (闭包21)
              │
能力层      agent(20)  ext(12)  tools(10)  jsonout(20)  verify(18)  mcp(11)  plugins(14)  gitkit(11)
              │
策略/数据   llm(2)  config(16)  perm(13)  session(4)  contextmgr(3)  memory(5)  knowledge(3)  ...
              │
底盘        23 个出度 0 的包：executor, web, serve, tui, workflow, egress, secret, sandbox, todo, textutil, ...
```

括号内是**闭包大小**（含自身的内部包数）。可以看到"能力层"的闭包普遍 10-20，"底盘"普遍 1-3——分层的主干是清楚的。

### 5.2 反向依赖 #1：`config` → `mcp` / `perm`（最值得修的一处）

**证据**（`config` 的全部内部 import，共 4 个）：

```go
// config/config.go
import (
    "github.com/NanQiaoMi/auto-harness/llm"
    "github.com/NanQiaoMi/auto-harness/mcp"     // ← 只为 mcp.ServerConfig
    "github.com/NanQiaoMi/auto-harness/perm"    // ← 只为 perm.Set
    "github.com/NanQiaoMi/auto-harness/secret"
)
```

两处使用点，全文仅此两处：

```
config/config.go:121:  MCPServers map[string]mcp.ServerConfig  `json:"mcp_servers,omitempty"`
config/config.go:132:  Permissions *perm.Set                   `json:"permissions,omitempty"`
```

**后果**（A7 实测）：`go list -deps ./config` = **16** 个内部包。其中下面这些**完全是因为这两个字段**被拉进来的：`mcp`、`perm`、`ext`、`tools`、`executor`、`sandbox`、`knowledge`、`memory`、`contextmgr`、`web`、`textutil`、`todo`。（`jsonschema` 不算：它由 `llm` 带来，修完仍在。）

也就是说：**一个读 JSON 配置的包，编译时依赖了命令执行器、出网抓取器和沙箱**。

**修法**：把 `mcp.ServerConfig`（`mcp/client.go:15`）与 `perm.Set` / `perm.Rule` / `perm.Action*`（`perm/perm.go:49,173`）这两个**纯数据类型**移到零依赖的叶子包，`mcp` / `perm` 反过来引用它。
预期 `config` 闭包 16 → **约 6**（估算，本卡未实测；剩下 `config` + `llm` + `jsonschema` + `secret` + 2 个新叶子包）。受益者不止 `config`：`agentprofile`、`eval`、`pack`、`verify`、`runtime`、`cmd/harness` 这 6 个上游全部跟着瘦。

### 5.3 反向依赖 #2：`perm` → `ext`（策略引擎依赖扩展宿主）

**证据**：

```
perm/guard.go:200:  func (g *Guard) Setup(api *ext.API) error
perm/guard.go:201:      api.On(ext.EventToolCall, func(e *ext.Event) error { ... })
perm/guard.go:227:      if workspace := ext.Workspace(e); workspace != "" {
```

`perm/guard.go` 共 12 处 `ext.` 引用。也就是说 `perm` 把自己的权限守卫实现成了 `ext.Extension`。

**后果**：`perm` 的 5 个上游里，只有 `runtime` 和 `cmd/harness` 需要"守卫"；`config`、`eval`、`pack` 只需要 `perm.Set` 这个数据类型（`eval/run.go:714-724` 就是把一个 `perm.Set` 序列化进隔离 config 的 JSON）。但因为 `perm → ext → tools → executor`，这些消费者被迫编译整个工具栈：**`eval` 闭包 = 21 包**。

**修法**：`perm`（Rule / Set / Decision 判定，零依赖）+ `permguard`（`ext.Extension` 适配器，由 `runtime` 注册）。与 §5.2 的 `perm.Set` 搬移可以合并成一步。

### 5.4 反向依赖 #3：`jsonout` → `ext` / `verify`

**证据**（`jsonout/jsonout.go`）：

```
:158  verify.Report
:160  ext.GuardReport
:305  ext.Bus
:312  ext.Event          :316 ext.AgentID        :331 ext.EventType
:333  ext.EventAgentStart      :337 ext.EventRetry      :343 ext.EventToolExecutionStart
... 共 20+ 个 ext 标识符
```

一个"把事件流渲染成 JSON"的包，依赖了扩展总线（`ext` 闭包 12）和自检器（`verify` 闭包 18）。它的 importer 是 `cmd/harness` 和 `eval`，所以 `eval` 的 21 包闭包里，有相当一部分是从 `jsonout` 这条边进来的。

**修法**：`jsonout` 只消费一个中立的 `Event` 结构（字段子集）与 `Report` 结构；`ext` / `verify` 在 `runtime` 侧做一次转换。代价是一次类型迁移，风险是**事件字段漂移会改变 `--mode json` 的输出**——这是外部契约（`sdk/schemas/jsonout.v1.schema.json` 就是它的 schema），必须对 schema 做逐字段比对。

### 5.5 协议与服务器同包：对外 SDK 拖 24 个内部包

**证据**：`sdk/go/rpcclient/client.go` 只用到 `rpc` 包的 wire 层符号：

```
rpc.Event, rpc.Response, rpc.Reader, rpc.SchemaVersion,
rpc.WriteCommand, rpc.RecordResponse
```

但 `go list -deps ./sdk/go/rpcclient` = **24** 个内部包。原因：`rpc` 包同时装了 `server.go`(1030) + `commands.go`(394) + `protocol.go`(244)，而 `server.go` import 了 `agent`、`ext`、`gitkit`、`llm`、`orchestrator`、`session`——闭包 23。

**结论**：这是**对外契约被对内实现污染**。任何 Go 用户 `import "…/sdk/go/rpcclient"` 都会把 `tools` → `executor` → `knowledge` → `web` 编译进自己的二进制。对一个"零外部依赖、主打轻量"的 SDK 来说，这是实质缺陷。

### 5.6 扩展点在下、实现在上：`serve` / `tui` / `workflow` 的适配器长在二进制里

**证据**：

| 包 | 出度 | 接口在哪 | 真实实现在哪 |
| --- | --- | --- | --- |
| `serve` | **0** | `serve/serve.go:84-110`：`Approver` / `Run` / `Backend` 三个接口 + `Options.Backend` | `cmd/harness/serve_cli.go`（338 行，`runtimeBackend` / `runtimeRun` / `runApprover`）+ `serve_workflow.go`（155 行，`StartWorkflow`） |
| `tui` | **0** | `tui/components.go:10` `Component`、`tui/screen.go:13` `Terminal` | `cmd/harness/tui_repl.go`（258 行） |
| `workflow` | **0** | 纯引擎，无内部依赖 | `cmd/harness/workflow_cli.go`（517 行） |

这**不是 import 环**（`serve` 和 `runtime` 之间一条边都没有），但它是**软环 L3**：要"用 runtime 跑一个 HTTP 服务"，必须经过 `cmd/harness`。后果直接体现在 §2.3：`cmd/harness` 6023 行、26 个直接内部依赖。

**为什么先不动**：把适配器下移会新增 `runtime → serve` 边，而 `runtime` 已经是出度 37。更稳妥的中间态是新建一个 `serving` 包承载这 493 行，`cmd/harness` 只负责调用——这样 `runtime` 的出度不增，第三方也能复用。

### 5.7 没有问题的分层（避免过度重构）

- `tools → executor`：工具层依赖执行器，方向正确。
- `agent → contextmgr/ext/session/tools/verify`：agent 是消费者，方向正确，且它不反向被任何能力包依赖（入度 3：cmd/harness、rpc、runtime）。
- `ext → sandbox/tools/contextmgr`：扩展宿主需要工具类型和沙箱，方向正确。
- 23 个零出度包里，除 `cmd/mockllm`（入口）外的 22 个全部位于底盘，没有"底盘反向依赖能力层"的例子。

---

## 6. 建议清单（按优先级）

> 全部为**建议**，本卡未执行任何一项。每条标注 收益 / 成本 / 风险。

### P0-1　把 `mcp.ServerConfig` 与 `perm.Set` 抽成零依赖数据类型

- **收益**：`config` 闭包 16 → 约 6（估算）；连带 6 个上游（`agentprofile`、`eval`、`pack`、`verify`、`runtime`、`cmd/harness`）一起瘦身；`config` 回归"只读配置"的语义。
- **成本**：新增 1-2 个叶子包；`config`、`mcp`、`perm`、`eval`、`pack` 约 20 处引用改名；不改任何行为。
- **风险**：**低**。纯类型搬移，编译器全兜底。唯一硬约束：JSON tag / 字段顺序必须逐字节保持不变，否则老配置文件静默失效——建议搬移后跑一遍带现有配置文件的加载测试。

### P0-2　`rpc` 拆 wire / server，让 SDK 客户端只依赖协议

- **收益**：`sdk/go/rpcclient` 闭包 24 → 约 3；对外 Go SDK 首次真正"零外部依赖 + 轻量"；`rpc` 自己的分层也顺了。
- **成本**：把 `rpc/protocol.go`(244) 提到 `rpc/wire`，`server.go` / `commands.go` / `client` / `cmd/harness` 改引用，约 30 处。
- **风险**：**低-中**。协议符号改名会影响 `sdk/schemas/rpc.v1.schema.json` 的对应关系；`rpc` 有 9 个测试文件（含 fuzz / bench），迁移后必须全绿。

### P1-1　`runtime.Build` 按"有序步骤"拆分

- **收益**：1085 行文件里的 732 行单函数 → 6-8 个 60-120 行的步骤函数；装配逻辑可被逐段评审；新人定位"某能力在哪一步装进来"从翻 700 行变成看函数名。
- **成本**：机械搬移，中；要点是保留**唯一的顺序调用链**。
- **风险**：**中偏高**。信任决策、扩展注册顺序、权限守卫"最后加入"都是隐式安全契约（源码注释自证）；拆错不会编译失败，只会静默改变语义。建议先补一个"装配顺序快照"测试（记录关键组件的相对注册顺序），再拆。

### P1-2　`perm` 拆 `perm`（策略）+ `permguard`（扩展适配器）

- **收益**：`eval` 闭包 21 → 约 8（估算）；`perm` 变成真正可复用的策略库；与 P0-1 的 `perm.Set` 搬移合并后，`config` 链条彻底断开。
- **成本**：`perm/guard.go` 418 行搬家 + `runtime` 注册处改 1 行；`perm/config.go`(343) 归属判定。
- **风险**：**低-中**。权限是安全面，`perm` 有 817 行测试兜底，风险主要在"守卫注册时机"（与 P1-1 耦合，两项别在同一批里做）。

### P1-3　`jsonout` 去掉对 `ext` / `verify` 具体类型的依赖

- **收益**：切断 `eval` 的另一条重边；渲染层可独立复用；`jsonout` 从闭包 20 降到个位数。
- **成本**：中-高。要设计一个中立事件结构，字段需要从 `ext.Event` 逐一对照（20+ 个标识符）。
- **风险**：**中**。`--mode json` 是外部契约（有 `sdk/schemas/jsonout.v1.schema.json`），字段漏一个就是兼容性回归。建议先写一个"schema 对齐"测试再动手。

### P2-1　小包合并：`projcontext` + `shellext` → `runtime`

- **收益**：-2 包、-2 边；两者都只有 `runtime` 一个消费者，且 `runtime/prompts.go` 已经在做同一件事。
- **成本**：低（产品 316 行 + 测试 428 行，共 744 行搬移）。
- **风险**：**低**（同包内无循环）。副作用：`runtime` 产品行数从 6883 → 7199（+316，测试另计 428），会加重"上帝包"观感——如果同时进行 P2-3，可以抵消这个感觉。

### P2-2　同包内文件级拆分（零 API 变化，成本最低）

- **对象**：`gitkit/checkpoint.go`(1673)、`telemetry/memory.go`(1040)、`eval/run.go`(1255)、`tools/document.go`(849)、`tools/process.go`(809)。
- **收益**：5 个 800+ 行文件 → 约 20 个 200-400 行文件；评审与 git blame 的分辨率线性提升。
- **成本**：**低**（同包搬移，无 import 变化，无 API 变化）。
- **风险**：**极低**（编译器兜底）。建议按 `telemetry/memory.go` → `eval/run.go` → `gitkit/checkpoint.go` 的顺序做，先易后难。

### P2-3　把 `serve` / `tui` / `workflow` 的适配器从 `cmd/harness` 移出

- **收益**：`cmd/harness` 减约 751 行（`serve_cli.go` 338 + `serve_workflow.go` 155 + `tui_repl.go` 258）；第三方 embedder 能复用 `runtime → serve` 这段接线。
- **成本**：中。需新建 `serving` 包（或类似），`cmd/harness` 改为调用。
- **风险**：**中**。直接下移到 `runtime` 会让 runtime 出度 37 → 38 且引入 `runtime → serve` 新边；走中间包可以避免，但多一个包。此项收益偏"将来"（目前没有第二个 embedder），优先级不宜高。

### P3-1　`orchestrator/manager.go`(1012) 与 `rpc/server.go`(1030) 按生命周期 / 方法族拆文件

- **收益**：两个包最大的文件降到 400-500 行。
- **成本**：低-中（同包搬移）。
- **风险**：**低**。`orchestrator` 是任务状态机（并发敏感），搬移时不要顺手改逻辑。

### P3-2　`agent/agent.go` 的 `a.run`（325 行）拆成三段方法

- **收益**：主循环可读性；`agent` 包内文件布局已经不错（guard/fallback/retry 已分家），只差这一段。
- **成本**：中。
- **风险**：**中**（主循环 + 885 行测试）。建议在 P2-2 之后做，先熟悉文件结构。

### 明确"不建议做"的

| 想法 | 为什么不 |
| --- | --- |
| 合并 `todo` 回 `session` 或 `tools` | `todo` 是**为了断环**才独立出来的：`todo/todo.go:7` 明说「It deliberately depends on nothing else in the harness, so the session and tool packages can both use it without an import cycle」——两个包都要用它，合进任一边就等于撤销这次断环 |
| 合并 `toolforge` 回 `tools` | 同理，`toolforge/toolforge.go:10` 自证；合回去触发 `toolspec ⇄ tools` 环 |
| 合并 `egress` 进 `web` 或 `perm` | `web` 已有地址级策略，混进来会让两套策略难分；`perm` import `ext`，会把扩展宿主拖进所有出网调用方 |
| 合并 `traceview` 进 `jsonout` | 会让 `eval` 连带编译 HTML 渲染器，净亏损 |
| 给 `runtime` 再增加 import | 它已经是出度 37 的唯一装配根；新增能力优先考虑"由调用方注入"而非"runtime 内建" |
| 把 23 个零出度包也做"归并整理" | 它们是本仓库最健康的部分，价值在"可单独测试 + 可单独复用"，动它们是负收益 |

---

## 7. 本卡未改任何产品代码

- 本卡开始前 `git status --porcelain` 为**空**；结束时唯一新增文件是 `docs/architecture-review.md`。
- 未执行 `go test`（按卡面要求）。
- 未修改 `go.mod`；未切换分支（worktree 保持 detached HEAD `94c2919`）；未 `git commit` / `git push`。
- 未触碰主仓库 `/Users/maomaodexiaomaomao/Projects/auto-harness`。
- §6 的每一条建议都是**待办**，不在本卡范围内执行。
