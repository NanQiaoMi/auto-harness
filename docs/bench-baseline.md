# 性能基线：怎么测、测到什么、还差什么

没有数字的「优化」是猜测。这份基线记录**本机真实跑出来的**结果，以及一条可复现的命令；
它不是承诺，是下次改动的对照物。

## 复现

```bash
scripts/bench.sh            # 6 轮，写 /tmp/harness-bench.txt
scripts/bench.sh 10 out.txt # 自定义轮数/输出

# 对比两份结果（需要 golang.org/x/perf，本仓库不引入依赖）
benchstat before.txt after.txt
```

`scripts/bench.sh` 覆盖六个包：contextmgr、eval、plugins、rpc、telemetrybackend/snappy、
telemetrybackend/prompb、session、tools。`-benchmem` 打开，`-count` 由参数决定。

## 基线（2026-12-01，darwin/amd64，12 CPU，Go 1.26.7，单轮）

| 基准 | ns/op | 内存 | 分配 | 说明 |
|---|---:|---:|---:|---|
| `contextmgr` HeuristicEstimatorMessages | 207,720 | 986 MB/s | 0 | 估算 12 条消息的 token 数 |
| `contextmgr` HeuristicEstimatorTools | 51,032 | 21 KB | 456 | 工具 schema 的 token 估算 |
| `contextmgr` BuildUnchanged | 2,085 | 416 B | 1 | 历史未变时的预算检查 |
| `contextmgr` BuildCompaction | 368,911 | 79 KB | 372 | 触发压缩的预算检查 |
| `eval` ParseStream | 1,879,051 | 45.6 MB/s | 917 KB | 解析子进程的 JSONL 事件流 |
| `plugins` ExtractArchive | 1,860,976 | 0.18 MB/s | 72 KB | 解包插件 tar（校验每一条路径） |
| `rpc` ReadRecords | 14,789 | 392 MB/s | 78 KB | JSONL 分帧读取 |
| `rpc` WriteRecord | 783 | 321 B | 6 | 单条协议记录写出 |
| `snappy` Encode | 34,177 | 1.3 GB/s | 57 KB | 遥测 Protobuf 压缩 |
| `snappy` Decode | 82,622 | 545 MB/s | 49 KB | 同上，解压 |
| `prompb` Marshal | 5,210 | 7.8 KB | 149 | Prometheus remote write 编码 |
| `prompb` Decode | 5,911 | 173 MB/s | 5.3 KB | 同上，解码 |

读法：**`plugins` ExtractArchive 的 0.18 MB/s 是有意的**——它逐条校验路径、拒绝穿越、限制
大小，安全边界比吞吐重要；`rpc`/`snappy` 的量级才代表正常热路径。

## 大仓库守卫

`tools/scale_test.go` 在 **3000 个 Go 文件 / 300 个包**上跑 `repo_map` 与 `grep`：

- `repo_map` 必须 ≤30s 完成、遵守 4000 token 预算（输出 ≤64 KiB）、包含仓库地图头；
- `grep`（纯 Go 兜底后端）必须 ≤30s 找到目标符号。

本机实测：整个测试 0.74s。`-short` 下跳过。

## 还差什么（不假装有）

- **CI 趋势未接**：`bench.sh` 能产 benchstat 输入，但没有 workflow 定期跑并归档。
- **启动时间**：没有测量；MCP/插件连接是顺序的（`runtime.Build` 里逐个 `Setup`），
  并行化没做。
- **并发运行压测**：serve 能同时跑多个 run，但没有压测脚本与数字。
- **百万元素级会话**：没有测过超大 JSONL 会话的加载与压缩。
- 基线只反映**这台机器**；换机器必须重测，别拿这里的数字做绝对判断。
