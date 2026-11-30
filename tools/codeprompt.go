package tools

// CodePromptRules is the static guidance shared by the coding tools
// (grep, repo_map and apply_patch). It is added to the system prompt
// only when at least one of those tools is active.
const CodePromptRules = `## Working in a codebase
- Start with repo_map in an unfamiliar repository, then read the files it points to.
- Use grep for exact names and call sites instead of opening files blindly.
- Prefer apply_patch for multi-line or multi-file edits; use edit for one exact replacement.
- apply_patch checks every file before writing, so a conflict means nothing changed: fix the reported hunk and resend the whole patch.
- Do not patch .git or credential paths; the tool refuses them.`
