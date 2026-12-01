# 覆盖率基线

这份文档只**产出**数字，不设门：CI 上传报告，不做阈值判定。门的阈值应该在有了一串
真实历史之后由人定，而不是今天拍一个数再让所有改动去够它。

表里的每个数字都来自 `go test -coverprofile` 按包折叠，脚本重算，不手抄。

## 采集方式

| 项 | 值 |
|---|---|
| 命令 | `go test -count=1 ./... -coverprofile=cover.out` |
| 范围 | 模块内全部 56 个包（`go list ./...`），无白名单；`evals/*/workspace/` 是评测夹具，不是 Go 包，不参与 |
| 工具链 | go1.26.7 darwin/amd64 |
| 耗时 | 193s（约 3 分 13 秒，56 个包并行，热构建缓存）；首次冷缓存 323s |
| 结果 | 54 个包 ok、1 个包 FAIL（`cmd/harness`）、1 个包无测试文件（`cmd/mockllm`），合计 **71.1%**（两次独立全量运行的逐包数字一致；仅 `telemetrybackend` 在 84.5% 与 84.7% 之间浮动、合计 statements 随之在 20757/20758 间差 1 条，像是时间相关的分支） |
| 重算 | `bash scripts/coverage.sh`（markdown 打到 stdout）或 `bash scripts/coverage.sh --write`（就地刷新下表） |

脚本默认**不设门**：测试失败也会把表生成出来，失败包在「备注」列标成 `**FAIL**`，退出码仍是 0。
需要拿测试退出码的地方加 `--strict`。

<!-- coverage:begin -->

### 覆盖率表（`scripts/coverage.sh` 生成，勿手改本块）

| 项 | 值 |
|---|---|
| 采集命令 | `go test -count=1 ./... -coverprofile=cover.out` |
| go 版本 | `go1.26.7` |
| 采集日期（UTC） | 2026-12-01 |
| 耗时 | 193s |

| 包 | 覆盖率 | 备注 |
|---|---:|---|
| `cmd/mockllm` | 0.0% | 无测试文件 |
| `jsonschema` | 34.2% | ok 15.993s |
| `runtime` | 43.7% | ok 41.383s |
| `cmd/harness` | 46.8% | **FAIL** 37.394s |
| `cmd/plugin-registry-sign` | 53.6% | ok 9.457s |
| `tui` | 64.4% | ok 22.746s |
| `pack` | 64.6% | ok 14.884s |
| `agentprofile` | 68.2% | ok 4.316s |
| `secret` | 69.2% | ok 17.767s |
| `session` | 69.4% | ok 22.633s |
| `perm` | 70.3% | ok 15.590s |
| `contextmgr` | 71.2% | ok 11.481s |
| `gitkit` | 72.9% | ok 182.081s |
| `orchestrator` | 72.9% | ok 17.496s |
| `skills` | 74.3% | ok 23.253s |
| `config` | 74.5% | ok 10.376s |
| `plugins` | 74.6% | ok 16.219s |
| `eval` | 74.8% | ok 100.957s |
| `sdk/go/rpcclient` | 74.9% | ok 16.883s |
| `knowledge` | 75.7% | ok 16.381s |
| `mcp` | 76.5% | ok 23.226s |
| `toolsmith` | 76.6% | ok 28.334s |
| `llm` | 77.4% | ok 16.406s |
| `telemetry` | 77.6% | ok 24.279s |
| `sdk/go/extsdk` | 78.1% | ok 17.894s |
| `executor` | 78.4% | ok 171.911s |
| `verify` | 79.6% | ok 22.380s |
| `rpc` | 79.7% | ok 15.305s |
| `tools` | 80.2% | ok 86.047s |
| `audit` | 80.6% | ok 6.283s |
| `sandbox` | 81.1% | ok 22.399s |
| `telemetrybackend/snappy` | 81.4% | ok 47.998s |
| `envprobe` | 81.6% | ok 13.702s |
| `memory` | 81.7% | ok 16.765s |
| `ext` | 82.9% | ok 44.756s |
| `serve` | 83.0% | ok 22.289s |
| `web` | 83.4% | ok 20.814s |
| `projcontext` | 84.2% | ok 15.908s |
| `workflow` | 84.5% | ok 20.728s |
| `telemetrybackend` | 84.7% | ok 59.436s |
| `frontmatter` | 85.8% | ok 17.894s |
| `shellext` | 86.5% | ok 24.378s |
| `prompts` | 86.8% | ok 14.660s |
| `traceview` | 86.9% | ok 22.348s |
| `toolforge` | 87.2% | ok 27.908s |
| `toolspec` | 87.3% | ok 25.977s |
| `todo` | 87.4% | ok 28.680s |
| `jsonout` | 88.4% | ok 15.338s |
| `agent` | 88.8% | ok 3.268s |
| `skilldraft` | 89.2% | ok 22.909s |
| `telemetrybackend/prompb` | 89.9% | ok 52.551s |
| `telemetryext` | 90.3% | ok 21.204s |
| `envsubst` | 90.9% | ok 14.651s |
| `egress` | 93.1% | ok 12.664s |
| `textutil` | 100.0% | ok 26.426s |
| `sdk/schemas` | — | 无 statements · 16.137s |
| **合计** | **71.1%** | 20758/29174 statements |

<!-- coverage:end -->

## 低于 50% 的包

核心包清单（`agent` `runtime` `serve` `eval` `executor` `perm` `session` `tools` `mcp`
`audit` `config` `plugins` `workflow` `egress` `secret`）里只有 **`runtime` 一个低于 50%**，
其余在 69.2%–93.1% 之间。下表把全仓低于 50% 的四个包都列出来，包括两个不在核心清单里的。

| 包 | 覆盖率 | 语句 | 性质 |
|---|---:|---:|---|
| `jsonschema` | 34.2% | 77/225 | 单文件校验器，工具参数的守门人 |
| `runtime` | 43.7% | 1263/2893 | 核心包：装配根，32 个源文件 + 26 个测试 |
| `cmd/harness` | 46.8% | — | CLI 入口，`main` 与 REPL 未被进程内调用 |
| `cmd/mockllm` | 0.0% | — | 只有 `main.go`，无测试文件 |

### `runtime` 43.7% —— 装配根没人测

**为什么低。** 这个包有 214 个函数，其中 **80 个是 0%**，缺口高度集中：

| 文件 | 覆盖率 | 说明 |
|---|---:|---|
| `runtime.go` | 3.3%（14/421） | `Build` / `Start` / `Close` 整条装配链 |
| `commands.go` | 0.0%（0/206） | 28 个内建斜杠命令的注册 |
| `telemetry.go` | 0.0%（0/88） | 遥测导出器装配 |
| `agent_commands.go` | 0.0%（0/68） | `/agents` 一类子命令 |
| `ext_stats.go` | 6.1%（2/33） | 扩展统计 |
| `permissions.go` | 32.2%（29/90） | 权限模式的运行时切换 |

根因是一句话：**没有任何测试调用 `runtime.Build`**。全仓 `grep` 下来，`Build` 的 5 个调用点
（`main.go`、`mcp_cli.go`、`serve_cli.go`、`serve_workflow.go`、`workflow_cli.go`）全在
`cmd/harness`，而 `cmd/harness/main.go` 自己就是 0% —— 一条腿都没落地。

现有 26 个测试文件走的是另一条路：它们直接构造 `profileSetup`、`mcpSetup`、`trustSetup` 这类内部
结构体，所以 `profile.go` 35%、`mcp.go` 44%、`trust.go` 71% 这些**子装配**有覆盖，而把它们串
起来的 `Build` 没有。这不是「难测」，是「没人从入口测」。

**下一步补什么。**

1. `TestBuildWithMinimalConfig`：`t.Setenv("HOME", t.TempDir())` + 内存里拼一个
   `config.Config{Provider: "mock", Model: "mock"}` 传进 `Options.Config`，`Workdir` 指到临时目录，
   断言 `Build` 返回的 `Config`/`LLM`/`Tools`/`Session`/`Commands` 都非 nil，再 `Close()` 返回 nil。
   一条测试就能走穿 `runtime.go` 421 条语句里的绝大部分（约 +10 个百分点）。
2. `TestBuildCleansUpOnFailure`：让 `cfg.Providers` 里塞一个非法 provider 触发中途错误，断言
   返回 err 且 `Close` 被执行（`defer` 里的清理路径现在是 0%，泄漏会话/子进程的回归测不出来）。
3. `TestRegisterCommandsCoversEveryCommand`：拿到一个装配好的 Runtime 后调 `RegisterCommands`，
   断言注册表里 28 个命令名齐备，再用 `bytes.Buffer` 驱动 `/help`、`/model`、/quit 的 handler。
   `commands.go` + `agent_commands.go` 的 274 条语句目前一条没跑，这一项约 +7 个百分点。
4. `telemetry.go`：`loadTelemetry` 的「未配置」与「端点不可达」两个分支在包内直接测；
   真正的 OTLP/Prometheus 导出路径现在只在 `e2e/telemetry_test.go`（`-tags e2e`）里，
   默认 `go test ./...` 不计入覆盖率 —— 把 `httptest` 版本下沉到包内即可。

### `jsonschema` 34.2% —— 校验逻辑本身没有断言

**为什么低。** 单文件 225 条语句，现有 4 个测试全是**边界守卫**：nil schema、错误数上限、
root 路径、`Decode` 拒绝尾随数据。真正的关键字校验（`type` / `enum` / `minimum` / `maximum` /
`pattern` / `items` / `required` / `additionalProperties`）以及 `numericValue`、`schemaEnum`、
`describeJSONValue`、`matchesAnyType` 这些辅助函数，一条断言都没有 —— 未覆盖区间正好是
`validate.go:148-230`（四个 validateXxx）和 `235-345`（类型名与数值规范化）。

**为什么值得补。** 这个包是所有工具调用的参数闸门：`tools/schema.go:41` 校验模型给的
`arguments`，`llm/structured.go:202` 校验结构化输出，`toolspec/toolspec.go:535` 校验声明式工具入参。
它出错的形态是「模型传错了参数却被放行 / 传对了却被拒」，两种都不会让别的测试变红。

**下一步补什么。** 一组表驱动用例，每个关键字一组正反例：

- `type`：单值、多值数组、未知类型名（`knownTypeName` 的 false 分支）、数字的 int/float/json.Number 各变体；
- `enum`：字符串命中、数字跨类型相等（`jsonValuesEqual` + `canonicalJSONValue` 归一化）、未命中；
- `minimum`/`maximum`：等于边界（不算错）、越界、schema 侧写成字符串（应忽略）；
- `pattern`：命中、不命中、非法正则（走「schema pattern is invalid」分支）；
- `items`：嵌套数组、元素错误路径 `a[0]` 的拼接；
- `required` + `additionalProperties`：缺失键、`false` 时多余键报错、`true` 时放行、
  schema 形式递归校验、以及 `patternProperties` 存在时**跳过**多余键检查的那条注释分支；
- 深度上限：构造 `maxDepth+1` 层嵌套 schema，断言报 "nested too deeply"。

补到 80% 以上大约是 60 行表的量，是这个仓库性价比最高的测试缺口之一。

### `cmd/harness` 46.8% —— CLI 入口与 REPL 不在进程内

已覆盖的是 `workflow_cli.go` 57.1%、`doctor.go` 57.6%、`mcp_cli.go` 42.3% —— 测试只驱动了
这三个子命令。`main.go`（292 条语句）、`tui_repl.go`（143 条）、`render.go`、`output.go`、
`json.go`、`rpc.go`、`trace_cli.go`、`eval_cmd.go`、`audit_cli.go` **全部 0%**：`main()` 是一次性
入口，没有 `run(args []string) int` 这样的接缝；REPL 需要真终端或管道 stdin。

补法：把 `main()` 拆出一个可测的 `run(ctx, args, stdin, stdout, stderr) int`（纯重构，行为不变），
再用管道 stdin 驱动 `runREPL` / `handleCommand` 覆盖 `/help`、`/exit`、未知命令三条路径。
这一步同时会把 `runtime.Build` 的 5 个调用点纳入覆盖，是 `runtime` 那节的乘数。

### `cmd/mockllm` 0.0% —— 只有 `main.go`

它是 e2e 与 SDK 契约测试用的假模型服务，被当作二进制启动（`MOCKLLM_BIN`），测试从不 import 它，
所以 0%。要么加一个 `httptest` 包内测试覆盖它的 SSE 分支，要么在文档里明确「由 SDK 契约测试
间接覆盖」——现在的 0% 是「没测」，不是「不需要测」。

## 未验证项与已知失败

1. **`cmd/harness` 的 `TestPluginNewGoBuilds` 在全量并行下稳定复现**：
   三次全量运行里 `cmd/harness` 每次都红，其中两次留了日志，失败点相同 ——
   `plugin_cli_test.go:61: test: handshake failed: … timed out after 10s`，失败时该测试已跑 12.8–13.1s。
   单独跑 `go test ./cmd/harness -run TestPluginNewGoBuilds -count=1` → **5.5s 通过**。
   判断是负载敏感的 flake：它内部要 `go build` 一个 Go 插件，56 个包并行编译时 10s 握手超时被挤爆。
   本次改动只新增 `scripts/coverage.sh` 与本文档，不碰任何 Go 源文件，所以这个红与本次改动无关。
   它值得单独一张卡：放宽该测试的握手超时，或在 56 包并行下串行化它，否则 CI 的
   `go test ./...` 会稳定红。`cmd/harness` 的 46.8% 因此来自失败运行的 profile —— 覆盖率
   数据本身不受 FAIL 影响，测试已执行的语句照样计入。
2. **`-race` 未采集**：`go test -race ./...` 在 CI 里另有一步，这次没有带 `-race` 跑覆盖率
   （race 模式会显著拉长耗时，且覆盖率数字不可比）。
3. **`-tags e2e` 未计入**：`e2e/` 与 `runtime` 的遥测导出路径需要的 live 环境在默认构建里被跳过，
   所以 `runtime` 里那部分 0% 有一部分是「只在 e2e 下可测」，见上一节第 4 条。
4. **`sdk/schemas` 无 statements**：只有常量与类型，表里以 `—` 列出，不参与合计。
5. **平台**：本次是 darwin/amd64（go1.26.7）。CI 跑 ubuntu 与 macos 两个矩阵，个别包
   （`executor`、`gitkit`、`shellext`）的数字在 Linux 上会不同，属于预期差异，不是回归。

## CI step（由总控合入 `ci.yml`，不设门）

放在 `build` job 的 `test` step 之后即可：只上传，`continue-on-error` 保证测试失败也能拿到 profile。

```yaml
      - name: coverage profile
        # Baseline only: the profile is uploaded for trending, there is no
        # threshold. A failing package still produces a profile, so this step
        # does not repeat the test gate above.
        continue-on-error: true
        run: |
          set -o pipefail
          # "|| true" so the one-line summary below still prints when a
          # package fails; the real test gate is the earlier `test` step.
          go test ./... -coverprofile=coverage.out -timeout 15m 2>&1 | tee coverage.log || true
          go tool cover -func=coverage.out | tail -1

      - name: coverage report
        # The table in docs/coverage-baseline.md is regenerated here from the
        # profile rather than committed, so the artifact cannot drift from the
        # numbers it was produced from.
        if: always()
        continue-on-error: true
        run: bash scripts/coverage.sh --no-run --profile coverage.out --log coverage.log > coverage.md
        env:
          TMPDIR: ${{ runner.temp }}

      - name: upload the coverage profile
        if: always()
        uses: actions/upload-artifact@v4
        with:
          name: coverage-${{ matrix.os }}
          path: |
            coverage.out
            coverage.md
            coverage.log
```

`--no-run` 让 CI 只折叠已经跑过的 `coverage.out`，不重复跑一遍测试；本地没有 profile 时直接
`bash scripts/coverage.sh` 即可，它自己会跑测试并把表格打到 stdout。
