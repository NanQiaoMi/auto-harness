# skill 草案目录

这里放 `harness skill draft --from-report` 生成的 **SKILL.md 草案**。它们**不是已安装的 skill**：
harness 不从这个目录加载任何东西，`skilldraft` 的守卫也拒绝把草案写进任何 skill 安装目录
（`~/.harness/skills`、`.agents/skills`、pack 的 `skills/` 等）。草案要变成 skill，只有一条路：
**人审过之后手动搬过去**。

设计背景见 [design/self-improvement-loop.md](../design/self-improvement-loop.md)（方案 C：半自动闭环）。

## 目录约定

```text
docs/skill-drafts/
  README.md            本文件
  <slug>/SKILL.md      一份草案；slug 由任务名推导，重名时加 run_id 区分
```

每份草案的 frontmatter 带来源，任何人都能回到原始轨迹：

```yaml
generated_from:
  pack: coding                 # 失败任务所在的套件（pack）
  task: fix-parse              # 任务 id
  run_id: eval-fix-parse-2     # 失败那次运行
  report: eval-matrix.json     # 生成草案时读的报告
  generated_at: 2026-12-05T09:30:00Z
target_tasks: [fix-parse, …]   # 按同一 pack 的失败任务推断，人可以改
```

## 从失败到 skill：完整流程

```bash
# 1. 跑评测。失败那几次的事件流默认保存在 <报告目录>/traces/<套件>/<run_id>.jsonl，
#    路径记进报告（tasks[].failed_traces、runs[].trace_path），写盘前已脱敏
harness eval matrix -root packs -report out/before.json

# 2. 为每个失败任务生成一份草案（只写文件，不安装）
harness skill draft --from-report out/before.json --failed

# 3. 人审：读草案，对照轨迹改写或删除；只有确实有用的才留下
$EDITOR docs/skill-drafts/<slug>/SKILL.md

# 4. 手动搬进 skill 目录（这一步刻意没有命令）
mkdir -p .agents/skills/<slug> && cp docs/skill-drafts/<slug>/SKILL.md .agents/skills/<slug>/

# 5. 复测，逐任务对比：哪些修好了、哪些变差了
harness eval matrix -root packs -report out/after.json
harness eval compare out/before.json out/after.json --per-task --gate
```

## 审草案时看什么

- **草案描述的是那次失败的过程，不是正确做法。** 它只照实记录工具调用、退出码为 0 的命令和
  最初的请求；哪一步走错了、应该怎么做，要人从轨迹里判断后改写。
- **`target_tasks` 是推断**：同一 pack 内所有失败任务都会列进去，删掉和这份 skill 无关的。
- **再查一遍敏感信息。** 轨迹和草案在写盘前都过了 redactor，但它按形状匹配，认不出的密钥
  形状会漏；提交前人眼再看一遍。
- **没用的草案直接删目录。** 这里不是待办清单，留着只会让后来的人误以为它被采纳过。

## 和轨迹文件的关系

`eval` 用 `-traces failed|all|none`（`harness -eval` 是 `-eval-traces`）决定保存哪些运行的
事件流，默认只存失败的；没有 `-report` 时什么都不存。轨迹放在报告旁边而不是这里：它们是
证据，可能很大，也不该进仓库。报告挪了位置时，把 `traces/` 一起挪走即可——记录的是相对
报告目录的路径；轨迹在别处时用 `--trace-dir` 指过去。
