# CLI 参数参考（CLI_REFERENCE）

主入口为 `cmd/harness`（构建产物 `harness`）。以下参数均经 `go run ./cmd/harness -h` 实测确认。

## 运行模式与模型配置

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-print` | `false` | 单次执行模式：运行传入的 prompt 后直接退出 |
| `-tui` | `false` | 启用差分渲染终端 TUI 交互界面 |
| `-rpc` | `false` | 启用 RPC 模式（stdin 接收 JSON 命令，stdout 输出记录） |
| `-mode string` | `""` | 输出模式，设为 `json` 时在 stdout 输出单次 JSON 事件流 |
| `-quiet` | `false` | 抑制工具与 Hook 提示，仅输出模型文本 |
| `-provider string` | 自动推断 | 指定模型供应商：`openai` 或 `anthropic` |
| `-model string` | `claude-sonnet-5-5` | 指定模型 ID（未传时读取配置或默认值） |
| `-base-url string` | `""` | 覆盖供应商 API Base URL |
| `-system string` | `""` | 覆盖默认系统提示词 |
| `-image value` | 无 | 附加图片文件（可重复传入，支持 PNG / JPEG / WebP / GIF） |
| `-show-thinking` | `false` | 将模型思考过程实时输出至 stderr |

## 预算、会话与环境 Profile

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-max-turns int` | `25` | 单次运行最大 Agent 循环轮数 |
| `-max-tokens int` | 供应商默认 | 单次补全最大输出 Token 数 |
| `-max-run-tokens int` | 无限制 | 单次运行累计 Token 上限（含缓存） |
| `-profile string` | `""` | 指定 Agent 环境 Profile（名称或 JSON 路径） |
| `-list-profiles` | `false` | 列出可用 Agent Profile 并退出 |
| `-session string` | `""` | 恢复指定 ID 的历史会话 |
| `-list-sessions` | `false` | 列出已保存的会话并退出 |

## 检查点、子代理与 MCP 控制

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-no-git-checkpoints` | `false` | 禁用自动 Git 工作区检查点 |
| `-checkpoint-limit int` | `100` | 保留的工作区检查点数量上限 |
| `-no-subagents` | `false` | 禁用后台子代理委托 |
| `-no-mcp` | `false` | 本次运行禁用 MCP 服务器 |
| `-mcp-list` | `false` | 列出已配置的 MCP 服务器并退出 |

## 插件管理、信任链与沙箱

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-sandbox-plugins` | `false` | 使用 OS 原生沙箱（Seatbelt / Landlock）隔离插件子进程 |
| `-plugin-list` | `false` | 列出已安装的托管插件并退出 |
| `-plugin-install string` | `""` | 安装托管插件（格式：`name[@version]`） |
| `-plugin-remove string` | `""` | 移除指定托管插件 |
| `-plugin-verify` | `false` | 校验托管插件锁文件与目录树完整性 |
| `-plugin-index string` | `""` | 指定插件仓库索引路径或 HTTPS URL |
| `-plugin-allow-unsigned` | `false` | 允许未签名的远端插件索引 |
| `-plugin-trust string` | `""` | 信任发布者公钥（格式：`publisher=/path/to/public-key`） |
| `-plugin-trust-list` | `false` | 列出受信任的插件发布者与公钥 |
| `-plugin-untrust string` | `""` | 移除指定插件发布者的信任 |
| `-version` | `false` | 打印版本信息并退出 |
