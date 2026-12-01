# 以客户端身份接入 MCP

连接 MCP server：`mcp.json` 配置、传输、工具命名 `mcp__server__tool`、resources 三件套与命令。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「MCP 接入」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## MCP 接入

支持 [Model Context Protocol](https://modelcontextprotocol.io)：harness 连接 MCP server，
把它们的工具注册成普通工具，模型像调用内置工具一样调用它们。

**配置**：`~/.harness/mcp.json`（用户级）和 `<项目>/.harness/mcp.json`（项目级，
项目被信任时读取，见「项目信任」）——格式与其他 MCP 客户端一致：

```jsonc
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "."],
      "env": { "TOKEN": "${MY_TOKEN}" }
    },
    "docs": {
      "url": "https://example.com/mcp",
      "headers": { "Authorization": "Bearer ${DOCS_TOKEN}" },
      "description": "Search the product documentation"
    }
  }
}
```

也支持在 `~/.harness/config.json` 里用 `mcp_servers` 声明（同名时以它为准）。

当 agent profile 带 `mcp_servers` 时，上面合并出来的 catalog 会再按这个白名单过滤：
列表里的 server 才连接，`[]` 表示完全不连接 MCP，profile 点名但 catalog 里不存在的
server 会启动失败，点名且存在的 server 连接失败也会终止启动。profile 的 `env` 会继承
给 stdio MCP 子进程，单 server 自己的 `env` 覆盖同名项；HTTP headers 和 profile
环境值都不会出现在 `/profile` / RPC 输出里。
`command` / `args` / `cwd` / `env` / `url` / `headers` 里的 `${NAME}` 会按同一套严格
规则展开（profile 值优先于进程环境，未定义且没有 `${NAME:-默认}` 就报错，不连接这个
server），所以 token 不需要写进 profile 或 mcp.json。

**传输**：stdio（`command`/`args`/`env`/`cwd` 子进程）和 streamable HTTP（`url`/`headers`）。
SSE 传输不支持。

**工具命名**：`mcp__<server>__<tool>`，非法字符替换为 `_`——不同 server 的工具不会冲突。

**MCP resources**：server 声明了 `resources` 能力时，harness 会额外注册三个工具，
沿用 pi 的命名（模型认得）：

| 工具 | 参数 | 说明 |
|------|------|------|
| `list_mcp_resources` | `server?`, `cursor?` | 列出所有（或指定）server 的资源 |
| `list_mcp_resource_templates` | `server?`, `cursor?` | 列出资源模板（RFC 6570 URI 模板） |
| `read_mcp_resource` | `server`, `uri` | 读取一个资源 |

不带 `server` 时覆盖所有带资源的 server；某个 server 列举失败不会挡住其他 server，
失败会出现在结果的 `errors` 里。二进制资源只描述、不下载（harness 的消息模型只有文本）。

**命令**：

```bash
./bin/harness -mcp-list          # 连接所有 server，打印状态和工具数
```

```
> /mcp                            # 查看已连接的 server
> /mcp add fs -- npx -y @modelcontextprotocol/server-filesystem .
> /mcp remove fs
```

**行为**：一个 server 连不上只会被报告，不影响其他 server；`enabled: false` 的条目保留
但不连接；单次请求超时默认 60 秒（`timeout` 可调）。

完整示例见 [examples/extensions/demo_mcp_server.py](../examples/extensions/demo_mcp_server.py)：

```bash
./bin/harness -mcp-list   # 用 ~/.harness/mcp.json 里的配置连接
```
