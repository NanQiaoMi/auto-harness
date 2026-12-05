# 权限与沙箱：谁能执行什么

权限守卫挂在 `tool_call` 上：内置 deny 底线、规则来源顺序、三种结果、`permissions.json`、平台沙箱与按插件最小权限。

> 本文件由 R3-1 README 瘦身建立：原先写在根 `README.md` 里的章节整节迁到这里，正文逐字保留（仅把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只保留概述与指向本文件的链接。

> 迁移自根 `README.md`「权限与沙箱」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

## 权限与沙箱

pi 的内核没有内置权限系统——「以什么权限读写执行」是留给扩展的一层空白。
harness 沿用这个设计：权限守卫是一个扩展，挂在 `tool_call` 钩子上，
可以在工具真正执行前放行、拦截或改写参数。

**判定流程**（[perm/](../perm/)）：

1. **内置 deny 规则先判**——`rm -rf`、磁盘操作、`sudo`/`su`/`doas`、
   写 `.git/`、`.env`、`~/.ssh/`、`~/.aws/credentials` 一律拒绝。
   这几条是**安全底线**，配置里的 allow 规则抬不动它们。
2. 其余规则按顺序**首个命中即决定**。顺序按来源排：
   `config.json` 的 `permissions` → 用户级 `permissions.json` → 项目级
   `permissions.json` → 内置默认值——越具体的来源越靠前。
3. 都没命中就用 `default`（默认 `ask`）。

**三种结果**：`allow` 直接执行；`ask` 问用户；`deny` 拦截。被拦截的调用
会作为工具错误结果回给模型，模型能看到「为什么被拒」并换一条路。

**配置**：`~/.harness/permissions.json`（用户级）和
`<项目>/.harness/permissions.json`（项目级，项目被信任时读取）：

```jsonc
{
  "default": "ask",
  "rules": [
    { "name": "allow my project shell", "tools": ["bash"], "action": "allow" },
    {
      "name": "never touch the deploy script",
      "tools": ["write", "edit"],
      "paths": ["(^|/)deploy\\.sh$"],
      "action": "deny",
      "reason": "the deploy script is off limits"
    },
    {
      "name": "ask before force-pushing",
      "tools": ["bash"],
      "args": { "command": "(?i)git\\s+push\\s+.*--force" },
      "action": "ask"
    }
  ]
}
```

规则的每个字段都是可选的：空 `tools` 匹配所有工具，`args` 按参数名做正则
匹配，`paths` 对目标路径做正则匹配。

**路径分隔符**：`paths` 一律按 `/` 来写（内置的受保护路径规则就是 `(^|/)\.git/` 这种写法）。在
Windows 上，目标路径会先按本地形式（`C:\repo\.git\config`）匹配一次，再换成 `/`
（`C:/repo/.git/config`）匹配一次，任一形式命中即算命中。所以用 `/` 写的规则在 Windows 上同样生效，
保存为本地绝对路径的「允许这个文件」规则也仍然能精确命中。macOS 和 Linux 上只有一种形式，行为不变。
R6-17 之前 Windows 上只比较本地形式，内置的 `.git`、`.env`、`.ssh`、`.aws/credentials` 写入拒绝
匹配不到，会落到下一条「写文件需确认」规则。

**交互确认**：需要确认时 REPL 会提示 `allow? [y/N]`。REPL 和提示框共用
同一个输入流，所以提示框不会吃掉你下一条命令；TUI 模式下提示框直接进
转录区，不和差分渲染打架。**没有交互会话时（`-print`、管道输入）默认拒绝**
——pi 的原则是「没人能确认就拦下来」，绝不静默放行。

**命令**：

```
> /permissions                    # 打印当前生效的规则、sandbox 状态和计数
> /permissions allow ./build      # 把某个路径加入 allow 规则（写回用户级文件）
```

**沙箱**（[sandbox/](../sandbox/)）：通过可插拔 `sandbox.Backend` 接口支持多平台进程级隔离——macOS 上使用 Seatbelt (`sandbox-exec`)，Linux 上使用原生无特权 Landlock LSM（内核 >= 5.13）+ seccomp BPF 网络过滤。默认**写白名单**（工作目录）+ **读黑名单**（`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.config/gh`、`~/.kube`、`~/.docker`），网络默认关闭。Seatbelt 规则按「先 deny 后 allow」顺序生效；Linux 侧由无特权 re-exec 包装在自身进程落地只读/写路径规则及祖先目录只读穿透语义。

```jsonc
{
  "sandbox": true,
  "sandbox_write_paths": ["/Users/me/project"],  // 默认是工作目录
  "sandbox_allow_network": false                 // 默认关闭
}
```

插件还可在 `plugin.json` 中通过 `sandbox` 字段声明独立策略（`write_paths`、`deny_read_paths`、`allow_network`），与宿主全局配置按最小权限取交集（插件只能收紧、不能提权；`write_paths` 会做路径边界校验防止越界）。

沙箱不可用时（如不支持的平台、缺少 `sandbox-exec` 或 Linux 内核不支持 Landlock）工具输出会明确标注
`[no sandbox available: the command ran unrestricted]`，不会假装受控。
