package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// echoTool is a tool the tests expose.
func echoTool() ServerTool {
	return ServerTool{
		Name:        "echo",
		Description: "Echo the text back.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"text": map[string]any{"type": "string"}},
			"required":   []any{"text"},
		},
		Call: func(ctx context.Context, args map[string]any) (ServerToolResult, error) {
			text, _ := args["text"].(string)
			if strings.TrimSpace(text) == "" {
				return ServerToolResult{Content: []Content{{Type: "text", Text: "text is required"}}, IsError: true}, nil
			}
			return TextResult("echo: " + text), nil
		},
	}
}

// runServer feeds lines through Serve and returns the responses.
func runServer(t *testing.T, input string, tools ...ServerTool) []map[string]any {
	t.Helper()
	server := NewServer(ServerOptions{Name: "test-server", Title: "Test", Version: "9.9.9", Tools: tools})
	var out bytes.Buffer
	if err := server.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var responses []map[string]any
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("response %q: %v", line, err)
		}
		responses = append(responses, decoded)
	}
	return responses
}

func TestServerHandshakeAndToolList(t *testing.T) {
	responses := runServer(t, strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"c","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
	}, "\n")+"\n", echoTool())

	if len(responses) != 3 {
		t.Fatalf("responses = %d: %v", len(responses), responses)
	}
	// The notification produced no answer.
	init := responses[0]["result"].(map[string]any)
	if init["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocol version = %v", init["protocolVersion"])
	}
	capabilities := init["capabilities"].(map[string]any)
	if _, ok := capabilities["tools"]; !ok {
		t.Fatalf("capabilities = %v", capabilities)
	}
	info := init["serverInfo"].(map[string]any)
	if info["name"] != "test-server" || info["version"] != "9.9.9" {
		t.Fatalf("server info = %v", info)
	}

	list := responses[1]["result"].(map[string]any)
	tools := list["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", tools)
	}
	first := tools[0].(map[string]any)
	if first["name"] != "echo" || first["description"] != "Echo the text back." {
		t.Fatalf("tool = %v", first)
	}
	schema := first["inputSchema"].(map[string]any)
	if schema["type"] != "object" {
		t.Fatalf("schema = %v", schema)
	}

	if len(responses[2]["result"].(map[string]any)) != 0 {
		t.Fatalf("ping = %v", responses[2])
	}
}

func TestServerToolCall(t *testing.T) {
	responses := runServer(t, strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`,
	}, "\n")+"\n", echoTool())

	ok := responses[0]["result"].(map[string]any)
	content := ok["content"].([]any)
	if text := content[0].(map[string]any)["text"]; text != "echo: hi" {
		t.Fatalf("content = %v", content)
	}
	if isError, _ := ok["isError"].(bool); isError {
		t.Fatalf("unexpected isError: %v", ok)
	}

	// A tool-level failure is a result with isError, not a protocol error.
	failed := responses[1]["result"].(map[string]any)
	if isError, _ := failed["isError"].(bool); !isError {
		t.Fatalf("failed = %v", failed)
	}

	// An unknown tool is a protocol error.
	rpcError := responses[2]["error"].(map[string]any)
	if code := rpcError["code"].(float64); code != -32602 {
		t.Fatalf("error = %v", rpcError)
	}
}

func TestServerRejectsUnknownMethodAndBadJSON(t *testing.T) {
	responses := runServer(t, strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{not json`,
	}, "\n")+"\n")

	if len(responses) != 2 {
		t.Fatalf("responses = %v", responses)
	}
	if code := responses[0]["error"].(map[string]any)["code"].(float64); code != -32601 {
		t.Fatalf("error = %v", responses[0])
	}
	if code := responses[1]["error"].(map[string]any)["code"].(float64); code != -32700 {
		t.Fatalf("error = %v", responses[1])
	}
}

func TestServerRecoversFromAToolPanic(t *testing.T) {
	boom := ServerTool{
		Name: "boom",
		Call: func(ctx context.Context, args map[string]any) (ServerToolResult, error) {
			panic("kaboom")
		},
	}
	responses := runServer(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"boom"}}`+"\n", boom)
	rpcError := responses[0]["error"].(map[string]any)
	if code := rpcError["code"].(float64); code != -32603 {
		t.Fatalf("error = %v", rpcError)
	}
	if message, _ := rpcError["message"].(string); !strings.Contains(message, "kaboom") {
		t.Fatalf("message = %v", rpcError)
	}
}

func TestServerSkipsBlankLinesAndEmptyInput(t *testing.T) {
	if responses := runServer(t, "\n\n"); len(responses) != 0 {
		t.Fatalf("responses = %v", responses)
	}
}

// TestServerHelperProcess is the child side of the end-to-end test: it runs
// the real server over stdin/stdout so the real client can talk to it.
func TestServerHelperProcess(t *testing.T) {
	if os.Getenv("AH_MCP_SERVER_HELPER") != "1" {
		return
	}
	server := NewServer(ServerOptions{
		Name:    "helper-server",
		Version: "1.2.3",
		Tools:   []ServerTool{echoTool()},
	})
	_ = server.Serve(context.Background(), os.Stdin, os.Stdout)
	os.Exit(0)
}

// TestClientTalksToOurServer is the compatibility check that matters: the
// harness's own MCP client drives the harness's own MCP server.
func TestClientTalksToOurServer(t *testing.T) {
	t.Setenv("AH_MCP_SERVER_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := Connect(ctx, ServerConfig{
		Name:    "self",
		Command: os.Args[0],
		Args:    []string{"-test.run=TestServerHelperProcess"},
		Timeout: 20,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	if info := client.ServerInfo(); info.Name != "helper-server" || info.Version != "1.2.3" {
		t.Fatalf("server info = %+v", info)
	}
	if !client.HasToolsCapability() {
		t.Fatal("the server should advertise tools")
	}
	tools := client.Tools()
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v", tools)
	}

	result, err := client.CallTool(ctx, "echo", map[string]any{"text": "roundtrip"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if result.IsError || result.TextResult() != "echo: roundtrip" {
		t.Fatalf("result = %+v", result)
	}

	if _, err := client.CallTool(ctx, "missing", nil); err == nil {
		t.Fatal("an unknown tool must fail")
	}
}
