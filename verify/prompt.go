package verify

// PromptRules is the static guidance added to the system prompt when
// verification is active. It is stable text so the prefix cache keeps
// working; the changing state (the failure output) arrives as a
// separate message.
const PromptRules = `## Verification
The harness runs the project's checks after you change workspace files. A failing check means the work is not done.
- Treat a failing check as unfinished work: read the output, fix the cause, and let the harness run the checks again.
- Do not weaken, delete or bypass tests to make them pass.
- Never claim the task is complete while the last verification failed.
- If a check cannot run in this environment, say so explicitly instead of assuming success.`
