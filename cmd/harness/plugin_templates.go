package main

import (
	"fmt"
	"strings"
)

// pluginFile is one file a scaffold writes.
type pluginFile struct {
	Name string
	Body string
	Mode uint32
}

// scaffoldPlugin builds the files for one extension skeleton.
//
// Every template is dependency-free on purpose: the Python and Node files
// use only their standard library, and the Go file uses only stdlib too.
// A scaffold that needs a module resolve, an SDK install or a build step
// before it runs is a scaffold nobody runs; this one speaks the protocol the
// moment it is written, which is also what makes `harness plugin test`
// meaningful.
func scaffoldPlugin(name, description, language, toolName string) ([]pluginFile, error) {
	if toolName == "" {
		toolName = "greet"
	}
	if description == "" {
		description = "TODO: say what this extension adds, in one sentence."
	}
	toolDescription := "Greet someone by name. Replace this with the tool you actually need."
	command, files, err := pluginTemplate(language, name, description, toolName, toolDescription)
	if err != nil {
		return nil, err
	}
	manifest := fmt.Sprintf(`{
  "schema_version": 1,
  "name": %s,
  "version": "0.1.0",
  "description": %s,
  "command": [%s],
  "capabilities": ["tools"]
}
`, mustJSON(name), mustJSON(description), quoteAll(command))
	readme := pluginReadme(name, language, toolName)
	out := []pluginFile{
		{Name: "plugin.json", Body: manifest, Mode: 0o644},
		{Name: "README.md", Body: readme, Mode: 0o644},
	}
	return append(out, files...), nil
}

// pluginTemplate returns the launch command and the source files for one
// language.
func pluginTemplate(language, name, description, toolName, toolDescription string) ([]string, []pluginFile, error) {
	switch language {
	case "python", "py":
		return []string{"python3", "extension.py"}, []pluginFile{{
			Name: "extension.py",
			Body: pythonTemplate(
				escapeDouble(name), escapeDouble(description),
				escapeDouble(toolName), escapeDouble(toolDescription)),
			Mode: 0o755,
		}}, nil
	case "node", "js", "typescript", "ts":
		return []string{"node", "extension.js"}, []pluginFile{{
			Name: "extension.js",
			Body: nodeTemplate(
				escapeSingle(name), escapeSingle(description),
				escapeSingle(toolName), escapeSingle(toolDescription)),
			Mode: 0o755,
		}}, nil
	case "go":
		return []string{"./" + name}, []pluginFile{
			{Name: "main.go", Body: goTemplate(
				escapeDouble(name), escapeDouble(description),
				escapeDouble(toolName), escapeDouble(toolDescription)), Mode: 0o644},
			{Name: "go.mod", Body: "module " + goModuleName(name) + "\n\ngo 1.21\n", Mode: 0o644},
		}, nil
	}
	return nil, nil, fmt.Errorf("unknown language %q: use python, node or go", language)
}

// escapeDouble escapes a value for a double-quoted literal in Python or Go.
func escapeDouble(value string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\t", "\\t").Replace(value)
}

// escapeSingle escapes a value for a single-quoted JavaScript literal.
func escapeSingle(value string) string {
	return strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n", "\r", "\\r", "\t", "\\t").Replace(value)
}

// goModuleName turns a plugin name into a valid module path.
func goModuleName(name string) string {
	sanitized := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, name)
	return "example.com/" + sanitized
}

// quoteAll renders argv entries as a JSON array body.
func quoteAll(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, mustJSON(value))
	}
	return strings.Join(parts, ", ")
}

// pythonTemplate is a complete, dependency-free extension.
func pythonTemplate(name, description, tool, toolDescription string) string {
	return strings.NewReplacer(
		"__NAME__", name,
		"__DESCRIPTION__", description,
		"__TOOL__", tool,
		"__TOOL_DESCRIPTION__", toolDescription,
	).Replace(`#!/usr/bin/env python3
"""__NAME__: an auto-harness extension.

The protocol is one JSON object per line on stdin and stdout. To try the
handshake without the harness:

    echo '{"id":1,"method":"manifest"}' | python3 extension.py

Read it, then replace the greet tool with the one you need.
"""

import json
import sys

NAME = "__NAME__"
DESCRIPTION = "__DESCRIPTION__"


def send(message):
    """Write one protocol record."""
    sys.stdout.write(json.dumps(message) + "\n")
    sys.stdout.flush()


def manifest():
    """Describe this extension to the harness."""
    return {
        "name": NAME,
        "description": DESCRIPTION,
        "tools": [
            {
                "name": "__TOOL__",
                "description": "__TOOL_DESCRIPTION__",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "name": {
                            "type": "string",
                            "description": "Who to greet. Defaults to world.",
                        }
                    },
                },
            }
        ],
    }


def execute(params):
    """Run one tool call and return the result record."""
    arguments = params.get("arguments") or {}
    who = arguments.get("name") or "world"
    return {"content": "Hello, %s!" % who}


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        message = json.loads(line)
        method = message.get("method")
        message_id = message.get("id")
        if method == "manifest":
            send({"id": message_id, "result": manifest()})
        elif method == "tool.execute":
            send({"id": message_id, "result": execute(message.get("params") or {})})
        elif method == "shutdown":
            send({"id": message_id, "result": {}})
            return
        elif method == "event":
            # A notification from the harness needs no reply.
            continue
        elif message_id is not None:
            send({"id": message_id, "error": {"code": -32601, "message": "unknown method: %s" % method}})


if __name__ == "__main__":
    main()
`)
}

// nodeTemplate is the same extension in Node, standard library only.
func nodeTemplate(name, description, tool, toolDescription string) string {
	return strings.NewReplacer(
		"__NAME__", name,
		"__DESCRIPTION__", description,
		"__TOOL__", tool,
		"__TOOL_DESCRIPTION__", toolDescription,
	).Replace(`#!/usr/bin/env node
// __NAME__: an auto-harness extension.
//
// One JSON object per line on stdin and stdout. Try the handshake by hand:
//
//   echo '{"id":1,"method":"manifest"}' | node extension.js
//
// Replace the greet tool with the one you need.

'use strict';

const readline = require('node:readline');

const NAME = '__NAME__';
const DESCRIPTION = '__DESCRIPTION__';

function send(message) {
  process.stdout.write(JSON.stringify(message) + '\n');
}

function manifest() {
  return {
    name: NAME,
    description: DESCRIPTION,
    tools: [
      {
        name: '__TOOL__',
        description: '__TOOL_DESCRIPTION__',
        parameters: {
          type: 'object',
          properties: {
            name: { type: 'string', description: 'Who to greet. Defaults to world.' },
          },
        },
      },
    ],
  };
}

function execute(params) {
  const args = (params && params.arguments) || {};
  const who = args.name || 'world';
  return { content: 'Hello, ' + who + '!' };
}

function handle(line) {
  const trimmed = line.trim();
  if (!trimmed) {
    return true;
  }
  let message;
  try {
    message = JSON.parse(trimmed);
  } catch (err) {
    return true; // A malformed record must not kill the session.
  }
  const id = message.id;
  switch (message.method) {
    case 'manifest':
      send({ id: id, result: manifest() });
      return true;
    case 'tool.execute':
      send({ id: id, result: execute(message.params) });
      return true;
    case 'shutdown':
      send({ id: id, result: {} });
      return false;
    case 'event':
      return true;
    default:
      if (id !== undefined && id !== null) {
        send({ id: id, error: { code: -32601, message: 'unknown method: ' + message.method } });
      }
      return true;
  }
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
let running = true;
rl.on('line', function (line) {
  if (!running) {
    return;
  }
  running = handle(line);
  if (!running) {
    process.exit(0);
  }
});
`)
}

// goTemplate is the same extension in Go, stdlib only.
func goTemplate(name, description, tool, toolDescription string) string {
	return strings.NewReplacer(
		"__NAME__", name,
		"__DESCRIPTION__", description,
		"__TOOL__", tool,
		"__TOOL_DESCRIPTION__", toolDescription,
	).Replace(`// Command __NAME__ is an auto-harness extension.
//
// The protocol is one JSON object per line on stdin and stdout. Try the
// handshake by hand:
//
//	echo '{"id":1,"method":"manifest"}' | go run .
//
// Replace the greet tool with the one you need.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const (
	name        = "__NAME__"
	description = "__DESCRIPTION__"
	toolName    = "__TOOL__"
)

type request struct {
	ID     json.RawMessage ` + "`json:\"id\"`" + `
	Method string          ` + "`json:\"method\"`" + `
	Params struct {
		Arguments json.RawMessage ` + "`json:\"arguments\"`" + `
	} ` + "`json:\"params\"`" + `
}

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		var req request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue // A malformed record must not kill the session.
		}
		switch req.Method {
		case "manifest":
			reply(out, req.ID, manifest())
		case "tool.execute":
			reply(out, req.ID, execute(req.Params.Arguments))
		case "shutdown":
			reply(out, req.ID, map[string]any{})
			out.Flush()
			return
		case "event":
			// A notification from the harness needs no reply.
		default:
			if len(req.ID) > 0 {
				reply(out, req.ID, map[string]any{
					"error": map[string]any{"code": -32601, "message": "unknown method: " + req.Method},
				})
			}
		}
		out.Flush()
	}
}

func manifest() map[string]any {
	return map[string]any{
		"name":        name,
		"description": description,
		"tools": []any{
			map[string]any{
				"name":        toolName,
				"description": "__TOOL_DESCRIPTION__",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{
							"type":        "string",
							"description": "Who to greet. Defaults to world.",
						},
					},
				},
			},
		},
	}
}

func execute(arguments json.RawMessage) map[string]any {
	var args struct {
		Name string ` + "`json:\"name\"`" + `
	}
	if len(arguments) > 0 {
		_ = json.Unmarshal(arguments, &args)
	}
	who := args.Name
	if who == "" {
		who = "world"
	}
	return map[string]any{"content": fmt.Sprintf("Hello, %s!", who)}
}

func reply(out *bufio.Writer, id json.RawMessage, result map[string]any) {
	record := map[string]any{"result": result}
	if len(id) > 0 {
		record["id"] = json.RawMessage(id)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	out.Write(encoded)
	out.WriteByte('\n')
}
`)
}

// pluginReadme explains the shape and the loop.
func pluginReadme(name, language, toolName string) string {
	build := ""
	switch language {
	case "go":
		build = "\n## Build\n\n```bash\ngo build -o " + name + " .\n```\n\n`harness plugin test` builds it for you when `go.mod` is present.\n"
	case "node", "js", "typescript", "ts":
		build = "\nRequires Node 18 or newer; no packages to install.\n"
	default:
		build = "\nRequires Python 3.8 or newer; nothing to install.\n"
	}
	return "# " + name + "\n\n" +
		"An auto-harness process extension. `plugin.json` says how to launch it;\n" +
		"the program speaks the extension protocol on stdin/stdout — one JSON object\n" +
		"per line, no framing, no handshake version to negotiate.\n" +
		build + "\n## Check it\n\n```bash\n" +
		"harness plugin validate .     # static checks, spawns nothing\n" +
		"harness plugin test .         # handshake, schema check, smoke call\n" +
		"```\n\n" +
		"## The protocol in one screen\n\n" +
		"| harness sends | extension answers |\n" +
		"|---|---|\n" +
		"| `{\"id\":1,\"method\":\"manifest\"}` | `{\"id\":1,\"result\":{\"name\":…,\"tools\":[…]}}` |\n" +
		"| `{\"id\":2,\"method\":\"tool.execute\",\"params\":{\"name\":\"" + toolName + "\",\"arguments\":{…}}}` | `{\"id\":2,\"result\":{\"content\":\"…\"}}` |\n" +
		"| `{\"id\":3,\"method\":\"shutdown\"}` | `{\"id\":3,\"result\":{}}` then exit |\n\n" +
		"Notifications (`method: \"event\"`) carry no id and need no reply. An\n" +
		"unknown method with an id must answer `{\"error\":{\"code\":-32601,…}}`.\n\n" +
		"## Capabilities\n\n" +
		"`plugin.json` grants `tools`, `commands`, `hooks` or `events`. A manifest\n" +
		"that advertises a surface it was not granted is a load error, so keep the\n" +
		"list honest. The harness fails closed on consult hooks: declare `consults`\n" +
		"only for the events you really answer.\n"
}
