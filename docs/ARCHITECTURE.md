# 系统架构说明（ARCHITECTURE）

## 1. 整体架构与分层

`auto-harness` 采用高内聚、低耦合的 Go 模块化分层架构，将**交互入口层**、**Agent 编排与上下文治理层**、**安全执行与扩展层**以及**模型与持久化基础设施层**清晰解耦，并通过 `rpc/` 与 `jsonout/` 对外暴露跨语言 SDK 契约。

```mermaid
flowchart TD
    subgraph Entry["交互与契约入口（cmd/harness）"]
        CLI["REPL / One-Shot (-print)"] --> RUN["Agent 运行调度"]
        TUI["差分渲染 TUI (-tui)"] --> RUN
        RPC["JSON-RPC (-rpc) / JSON 流 (-mode json)"] --> RUN
        SDK["Python & TypeScript SDK (sdk/)"] <--> RPC
    end

    subgraph Core["Agent 核心与上下文治理"]
        RUN --> AG["agent/<br/>ReAct 循环 · 工具分发 · Token 预算"]
        AG --> CM["contextmgr/<br/>上下文裁剪与摘要治理"]
        AG --> ORC["orchestrator/<br/>子代理委托与并发协调"]
        AG --> PRF["agentprofile/ & prompts/<br/>环境 Profile 与系统提示词"]
    end

    subgraph Exec["安全执行与扩展层"]
        AG --> TL["tools/ & mcp/<br/>内置工具与 MCP 服务接入"]
        TL --> PRM["perm/ & sandbox/<br/>最小权限策略 · OS 沙箱隔离"]
        TL --> PLG["plugins/ & ext/<br/>签名校验与托管插件运行时"]
        AG --> GK["gitkit/<br/>自动 Git 工作区检查点"]
    end

    subgraph Infra["模型与基础设施层"]
        AG --> LLM["llm/<br/>OpenAI / Anthropic 统一适配"]
        AG --> SES["session/<br/>会话持久化与恢复"]
        AG --> TEL["telemetry* /<br/>结构化事件与指标导出"]
    end
```

## 2. 专题设计文档索引

- Agent 环境 Profile：[`docs/agent-profiles.md`](agent-profiles.md)
- 上下文窗口治理：[`docs/context-governance.md`](context-governance.md)
- Git 工作区检查点：[`docs/git-checkpoints.md`](git-checkpoints.md)
- 子代理编排机制：[`docs/subagents.md`](subagents.md)
- 命令行参数速查：[`docs/CLI_REFERENCE.md`](CLI_REFERENCE.md)
