package tools

// ToolForgePromptRules is the static system-prompt section the agent adds
// while tool_forge is active.
//
// The rules describe the loop the tool enforces (write, test, install) and
// the one property the format depends on: argv only, never a shell. They are
// static so the prompt-cache prefix does not move when the tool is enabled.
const ToolForgePromptRules = `## Authoring tools

The tool_forge tool adds a declarative tool: one program, a JSON Schema for
its arguments, and self-test cases. Use it when a capability is missing and a
single program can provide it.

1. action="new" with name, description, command (an argv array) and
   parameters (JSON Schema). Every {placeholder} in command must be declared
   in parameters.properties, and every required parameter must appear in
   command.
2. action="test" runs the manifest's cases. ` + "`cases`" + ` are evidence: a manifest
   with none cannot be installed, and a failing case blocks installation.
3. action="install" swaps the tool in atomically and makes it callable in
   this run. A failed install leaves the previous version untouched.

Keep command argv-only: no "sh -c", no pipes, no redirection. If the work
needs a pipeline, write a plugin instead.`
