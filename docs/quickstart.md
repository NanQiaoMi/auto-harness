# 快速开始与 CLI 全量命令

安装后的每一条常用命令与模式：模型/网关、one-shot、图片、JSON、RPC、profile、pack、插件、会话、评测、录制回放。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「快速开始」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 快速开始

```bash
# 需要 Go 1.22+
go build -o bin/harness ./cmd/harness

# 设置 API key（二选一，provider 会自动从模型名推断）
export ANTHROPIC_API_KEY=sk-ant-...        # claude-* 模型
export OPENAI_API_KEY=sk-...               # 其他模型（可配合 OPENAI_BASE_URL）

# 交互式 REPL
./bin/harness

# 指定模型
./bin/harness -model claude-opus-5-5

# 走 OpenAI 兼容网关（DeepSeek/Moonshot/vLLM/…）
./bin/harness -model deepseek-chat -base-url https://api.deepseek.com/v1

# OpenCode Go 订阅（注意：Go 订阅走 /inference/go/ 路由，不是 /inference/）
# 按量付费路由会报 402 余额不足；harness 会自动带 x-opencode-session 会话头
export OPENAI_API_KEY=oc_sk-...
./bin/harness -model deepseek-v4.1-flash -base-url https://opencode.ai/inference/go/openai/v1

# one-shot 模式（脚本/自动化）
./bin/harness -print "解释一下这个项目的结构"

# 附带图片（支持 PNG/JPEG/WebP/GIF；REPL/TUI 里也可直接写 @screenshot.png）
./bin/harness -print -image ./screenshot.png "排查这个界面的对齐问题"

# 一次运行最多花多少 token（输入+输出+缓存，默认不限）
./bin/harness -print -max-run-tokens 200000 "把这个仓库的测试跑一遍"

# JSON 输出模式：整次运行作为 JSON 事件流（会话头 → 事件 → agent_settled）
./bin/harness --mode json "解释一下这个项目的结构" | jq -r 'select(.type=="message_end") | .message.content'

# 显示推理模型的思考过程（stderr）
./bin/harness -show-thinking

# 差分渲染 TUI 模式（模型输出只重写变化的那一行，不刷屏）
./bin/harness -tui

# 工作区回退：默认在每次修改型工具前建立 Git 检查点
./bin/harness -checkpoint-limit 200
./bin/harness -no-git-checkpoints          # 只关闭自动快照，手动回退仍可用

# 委派子代理（默认启用；-no-subagents 关闭 agent 工具和后台任务）
./bin/harness -no-subagents

# 把插件子进程关进系统沙箱（macOS Seatbelt；默认关）
./bin/harness -sandbox-plugins

# RPC 模式：stdin 收 JSON 命令，stdout 吐 JSON 记录，被别的程序驱动
./bin/harness -rpc

# Agent 环境 profile：选择模型、工具面、插件、MCP、Skills 和压缩策略
./bin/harness -profile coding
./bin/harness -profile ./examples/agent-profiles/coding.json
./bin/harness -list-profiles

# 领域 Pack：一次选好某个领域的 profile、skills、prompts、权限和评测
./bin/harness pack init -name my-pack ./my-pack
./bin/harness pack validate ./packs/coding
./bin/harness pack install ./packs/coding
./bin/harness -pack coding
./bin/harness pack eval coding

# 文档阅读：PDF 文本/页面图像，以及 DOCX/PPTX/XLSX 纯 Go 提取
./bin/harness -print "用 document 读取 report.pdf，把关键数字写进 notes.md"

# 管理插件：签名 registry → 依赖解析 → SHA-256 校验 → 原子安装 → lockfile
./bin/harness -plugin-trust acme=./publisher.pub
./bin/harness -plugin-trust-list
./bin/harness -plugin-index ./registry.json -plugin-install pdf-tools@^1.2.0
./bin/harness -plugin-list
./bin/harness -plugin-verify

# 会话管理
./bin/harness -list-sessions
./bin/harness -session 20261111-153000.123456789   # 恢复会话

# 环境自检（配置、密钥是否存在、沙箱、MCP、插件、会话目录）
./bin/harness -doctor

# 跑评测套件，产出 success/cost/token 报表
./bin/harness -eval ./evals -eval-parallel 2 -eval-markdown eval-report.md

# 录制/回放 provider 交换（回放要求请求完全一致）
./bin/harness -record run.jsonl -print "fix the failing tests"
./bin/harness -replay run.jsonl -print "fix the failing tests"
```

REPL 内置命令：`/help` `/tools` `/profile` `/plugins` `/model <id>` `/models` `/sessions` `/context` `/compact` `/checkpoints` `/rewind` `/undo` `/quiet` `/extensions` `/reload` `/tree` `/fork` `/clone` `/mcp` `/telemetry` `/prompts` `/skills` `/exit`。

`.harness/prompts/` 里的模板和 skill 也注册成斜杠命令，和上面这些并列出现在 `/help` 里。

REPL 里以 `!` 开头的行是 shell 快捷：`!cmd` 跑命令并把结果放进对话，`!!cmd` 只给你看、
模型看不到。
