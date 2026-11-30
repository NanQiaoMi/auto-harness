---
name: coding
description: Work in an existing repository; use when the task changes code, tests or configuration.
---
# Repository work

1. Locate the code before changing it: `repo_map` for structure, `grep` for the symbol or message.
2. Read the file and its tests. State the root cause in one sentence.
3. Make the smallest change that fixes the cause; use `apply_patch` for an existing file.
4. Run the project's own check (`go test ./...`, `npm test`, `pytest`) and read the output.
5. Report what changed, what passed, and what you could not verify.
