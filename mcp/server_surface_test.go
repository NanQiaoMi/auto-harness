package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/skills"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// This file covers the server's resource and prompt surface end to end.
//
// Two clients are used on purpose. wireClient speaks raw JSON-RPC over
// in-memory pipes, because the cases that matter — an out-of-workspace read
// and a list_changed notification arriving out of band — are exactly what a
// packaged client hides. TestClientReadsWorkspaceResources then drives the
// same server with the harness's own MCP client in a child process, so the
// two halves of the protocol are checked against each other.

// wireClient is one JSON-RPC connection to a Server.
type wireClient struct {
	t        *testing.T
	server   *Server
	in       *io.PipeWriter
	messages chan map[string]any
	pending  []map[string]any
	nextID   atomic.Int64
}

// startWireClient serves a server on pipes and returns a client for it.
func startWireClient(t *testing.T, opts ServerOptions) *wireClient {
	t.Helper()
	server := NewServer(opts)
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, inReader, outWriter)
		_ = outWriter.Close()
	}()

	client := &wireClient{
		t:        t,
		server:   server,
		in:       inWriter,
		messages: make(chan map[string]any, 64),
	}
	go func() {
		scanner := bufio.NewScanner(outReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(line), &decoded); err != nil {
				continue
			}
			client.messages <- decoded
		}
		close(client.messages)
	}()

	t.Cleanup(func() {
		cancel()
		_ = inWriter.Close()
		<-done
		_ = outReader.Close()
	})
	return client
}

// send writes one message.
func (c *wireClient) send(message map[string]any) {
	c.t.Helper()
	encoded, err := json.Marshal(message)
	if err != nil {
		c.t.Fatalf("encode: %v", err)
	}
	if _, err := c.in.Write(append(encoded, '\n')); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

// call sends a request and returns its response.
func (c *wireClient) call(method string, params any) map[string]any {
	c.t.Helper()
	id := int(c.nextID.Add(1))
	request := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	c.send(request)

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case message, ok := <-c.messages:
			if !ok {
				c.t.Fatalf("%s: the server closed the stream", method)
			}
			if number, _ := message["id"].(float64); int(number) == id {
				return message
			}
			c.pending = append(c.pending, message)
		case <-deadline.C:
			c.t.Fatalf("%s: no response", method)
		}
	}
}

// notification waits for one server-initiated message.
func (c *wireClient) notification(method string) map[string]any {
	c.t.Helper()
	for index, message := range c.pending {
		if message["method"] == method {
			c.pending = append(c.pending[:index], c.pending[index+1:]...)
			return message
		}
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case message, ok := <-c.messages:
			if !ok {
				c.t.Fatalf("%s: the server closed the stream", method)
			}
			if message["method"] == method {
				return message
			}
			c.pending = append(c.pending, message)
		case <-deadline.C:
			c.t.Fatalf("no %s notification", method)
		}
	}
}

// resultOf returns the result object of a response.
func resultOf(t *testing.T, message map[string]any) map[string]any {
	t.Helper()
	result, ok := message["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected a result, got %v", message)
	}
	return result
}

// rpcErrorOf returns the code and message of an error response.
func rpcErrorOf(t *testing.T, message map[string]any) (int, string) {
	t.Helper()
	payload, ok := message["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected an error, got %v", message)
	}
	code, _ := payload["code"].(float64)
	text, _ := payload["message"].(string)
	return int(code), text
}

// resourceFixture is a temporary workspace served as resources.
type resourceFixture struct {
	root      string
	resources *WorkspaceResources
}

// newResourceFixture builds a workspace whose size limit is small enough
// that the oversized case costs nothing.
func newResourceFixture(t *testing.T) *resourceFixture {
	t.Helper()
	root := t.TempDir()
	local := executor.NewLocal(root)
	return &resourceFixture{
		root: root,
		resources: &WorkspaceResources{
			Root:     root,
			MaxBytes: 64,
			MaxDepth: 3,
			Resolve:  func(path string) (string, error) { return tools.ResolveToolPath(root, path, local) },
			ReadFile: local.ReadFile,
		},
	}
}

// write creates a file in the workspace and returns its path.
func (f *resourceFixture) write(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(f.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestServerResourceListAndRead walks the resource surface: what is listed,
// what is read, and what is refused with which error.
func TestServerResourceListAndRead(t *testing.T) {
	fixture := newResourceFixture(t)
	notes := fixture.write(t, "notes.md", "# Notes\n\nhello\n")
	fixture.write(t, "docs/guide.txt", "guide\n")
	fixture.write(t, "docs/deep/nested/x.txt", "too deep\n")
	fixture.write(t, "big.txt", strings.Repeat("x", 200))
	fixture.write(t, "blob.bin", "\x00\x01\x02binary")
	fixture.write(t, ".hidden/secret.txt", "secret\n")
	fixture.write(t, "node_modules/dep/index.js", "module.exports = 1\n")

	client := startWireClient(t, ServerOptions{Name: "resource-server", Resources: fixture.resources})

	list := resultOf(t, client.call(MethodResourcesList, nil))
	listed := map[string]map[string]any{}
	for _, entry := range list["resources"].([]any) {
		resource := entry.(map[string]any)
		listed[resource["name"].(string)] = resource
	}
	want := []string{"docs/guide.txt", "notes.md"}
	if len(listed) != len(want) {
		t.Fatalf("listed = %v, want %v", listed, want)
	}
	for _, name := range want {
		if _, ok := listed[name]; !ok {
			t.Fatalf("listed = %v, want %s", listed, name)
		}
	}
	if mime := listed["notes.md"]["mimeType"]; mime != "text/markdown" {
		t.Fatalf("notes.md mimeType = %v", mime)
	}
	if uri := listed["notes.md"]["uri"]; uri != ResourceURI(notes) {
		t.Fatalf("notes.md uri = %v, want %v", uri, ResourceURI(notes))
	}

	read := resultOf(t, client.call(MethodResourcesRead, map[string]any{"uri": ResourceURI(notes)}))
	contents := read["contents"].([]any)
	first := contents[0].(map[string]any)
	if first["text"] != "# Notes\n\nhello\n" {
		t.Fatalf("text = %q", first["text"])
	}
	if first["mimeType"] != "text/markdown" {
		t.Fatalf("mimeType = %v", first["mimeType"])
	}
	if first["uri"] != ResourceURI(notes) {
		t.Fatalf("uri = %v", first["uri"])
	}

	cases := []struct {
		name    string
		uri     string
		code    int
		message string
	}{
		{"oversized", ResourceURI(fixture.root + "/big.txt"), resourceErrorCode, "exceeds"},
		{"binary", ResourceURI(fixture.root + "/blob.bin"), resourceErrorCode, "binary"},
		{"missing", ResourceURI(fixture.root + "/nope.txt"), resourceErrorCode, notExistText(t, fixture.root+"/nope.txt")},
		{"scheme", "https://example.com/notes.md", -32602, "file://"},
		{"host", "file://elsewhere/notes.md", -32602, "must not name a host"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			code, message := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{"uri": testCase.uri}))
			if code != testCase.code {
				t.Fatalf("code = %d (%s), want %d", code, message, testCase.code)
			}
			if !strings.Contains(message, testCase.message) {
				t.Fatalf("message = %q, want it to contain %q", message, testCase.message)
			}
		})
	}

	// A read without a uri is a bad request, not a missing resource.
	if code, _ := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{})); code != -32602 {
		t.Fatalf("empty uri code = %d", code)
	}
}

// TestServerResourceReadConfinesToTheWorkspace is the containment test: an
// outside path must be refused with a message that does not answer "does
// this file exist?", and the rule must be the tool layer's rule, not a
// second copy of it.
func TestServerResourceReadConfinesToTheWorkspace(t *testing.T) {
	fixture := newResourceFixture(t)
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("top secret\n"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	link := filepath.Join(fixture.root, "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	client := startWireClient(t, ServerOptions{Resources: fixture.resources})

	code, existing := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{"uri": ResourceURI(outside)}))
	if code != resourceErrorCode {
		t.Fatalf("outside read code = %d (%s)", code, existing)
	}
	if !strings.Contains(existing, "outside the delegated workspace") {
		t.Fatalf("message = %q", existing)
	}
	// The refusal must not leak existence: words that would answer the
	// question are absent, and the same path with the file gone answers
	// exactly the same.
	for _, leak := range []string{"no such file", "not exist", "permission denied"} {
		if strings.Contains(existing, leak) {
			t.Fatalf("message leaks existence with %q: %q", leak, existing)
		}
	}
	// A symlink inside the workspace that points out is an escape too,
	// even though the path itself is inside. It is checked while the target
	// exists: after the removal below the link dangles, and the resolver's
	// dangling-symlink error is a different, honest answer about the link.
	code, escaped := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{"uri": ResourceURI(link)}))
	if code != resourceErrorCode || !strings.Contains(escaped, "outside the delegated workspace") {
		t.Fatalf("symlink escape = %d %q", code, escaped)
	}

	if err := os.Remove(outside); err != nil {
		t.Fatalf("remove: %v", err)
	}
	_, missing := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{"uri": ResourceURI(outside)}))
	if existing != missing {
		t.Fatalf("existing %q and missing %q must be identical", existing, missing)
	}

	// The same rule as the tool layer: the read tool refuses the same path
	// with the same words.
	toolResult, err := tools.NewReadToolAt(fixture.root).Execute(
		context.Background(), "containment", json.RawMessage(fmt.Sprintf(`{"path":%q}`, outside)), nil)
	if err != nil {
		t.Fatalf("read tool: %v", err)
	}
	if !toolResult.IsError {
		t.Fatal("the read tool should refuse an outside path")
	}
	if toolResult.Content != existing {
		t.Fatalf("the tool layer says %q, the resource layer says %q", toolResult.Content, existing)
	}

	// Traversal in the URI is just a path to the resolver.
	code, traversal := rpcErrorOf(t, client.call(MethodResourcesRead, map[string]any{"uri": "file:///../../etc/hosts"}))
	if code != resourceErrorCode || !strings.Contains(traversal, "outside the delegated workspace") {
		t.Fatalf("traversal = %d %q", code, traversal)
	}
}

// TestServerPromptListAndGet exposes a real skill file as an MCP prompt.
func TestServerPromptListAndGet(t *testing.T) {
	dir := t.TempDir()
	skillPath := filepath.Join(dir, "demo-skill", skills.FileName)
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	content := "---\nname: demo-skill\ndescription: Does the demo thing.\n---\n\n# Demo\n\nFollow these steps.\n"
	if err := os.WriteFile(skillPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
	loaded, diagnostics := skills.Load(skillPath)
	if loaded == nil || len(diagnostics) != 0 {
		t.Fatalf("load skill = %v, diagnostics = %v", loaded, diagnostics)
	}
	source := &SkillPrompts{
		Skills: func(context.Context) ([]*skills.Skill, error) { return []*skills.Skill{loaded}, nil },
	}

	client := startWireClient(t, ServerOptions{Name: "prompt-server", Prompts: source})

	list := resultOf(t, client.call(MethodPromptsList, nil))
	prompts := list["prompts"].([]any)
	if len(prompts) != 1 {
		t.Fatalf("prompts = %v", prompts)
	}
	prompt := prompts[0].(map[string]any)
	if prompt["name"] != "demo-skill" || prompt["description"] != "Does the demo thing." {
		t.Fatalf("prompt = %v", prompt)
	}
	arguments := prompt["arguments"].([]any)
	if len(arguments) != 1 || arguments[0].(map[string]any)["name"] != "args" {
		t.Fatalf("arguments = %v", arguments)
	}

	rendered := resultOf(t, client.call(MethodPromptsGet, map[string]any{
		"name":      "demo-skill",
		"arguments": map[string]any{"args": "用中文回答"},
	}))
	messages := rendered["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages = %v", messages)
	}
	message := messages[0].(map[string]any)
	if message["role"] != "user" {
		t.Fatalf("role = %v", message["role"])
	}
	body := message["content"].(map[string]any)["text"].(string)
	for _, want := range []string{"demo-skill", "Follow these steps.", "用中文回答", skillPath} {
		if !strings.Contains(body, want) {
			t.Fatalf("message body is missing %q:\n%s", want, body)
		}
	}
	// The frontmatter is not part of the instructions the model reads.
	if strings.Contains(body, "description: Does the demo thing.") {
		t.Fatalf("the frontmatter leaked into the prompt:\n%s", body)
	}

	// Without arguments the instructions alone are still a valid prompt.
	plain := resultOf(t, client.call(MethodPromptsGet, map[string]any{"name": "demo-skill"}))
	plainText := plain["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"].(string)
	if strings.Contains(plainText, "The user's request") {
		t.Fatalf("plain prompt = %q", plainText)
	}

	code, failure := rpcErrorOf(t, client.call(MethodPromptsGet, map[string]any{"name": "missing-skill"}))
	if code != -32602 || !strings.Contains(failure, "unknown prompt") {
		t.Fatalf("unknown prompt = %d %q", code, failure)
	}
	if code, _ := rpcErrorOf(t, client.call(MethodPromptsGet, map[string]any{})); code != -32602 {
		t.Fatalf("empty name code = %d", code)
	}
}

// TestServerCapabilitiesAndListChanged checks the handshake tells the truth
// and that the reload path can announce a new set.
func TestServerCapabilitiesAndListChanged(t *testing.T) {
	fixture := newResourceFixture(t)
	source := &SkillPrompts{
		Skills: func(context.Context) ([]*skills.Skill, error) { return nil, nil },
	}
	client := startWireClient(t, ServerOptions{Resources: fixture.resources, Prompts: source})

	init := resultOf(t, client.call(MethodInitialize, map[string]any{
		"protocolVersion": ProtocolVersion,
		"clientInfo":      map[string]any{"name": "test", "version": "1"},
	}))
	capabilities := init["capabilities"].(map[string]any)
	for _, name := range []string{"tools", "resources", "prompts"} {
		if _, ok := capabilities[name]; !ok {
			t.Fatalf("capabilities = %v, missing %s", capabilities, name)
		}
	}
	if changed := capabilities["resources"].(map[string]any)["listChanged"]; changed != true {
		t.Fatalf("resources.listChanged = %v", changed)
	}
	if changed := capabilities["prompts"].(map[string]any)["listChanged"]; changed != true {
		t.Fatalf("prompts.listChanged = %v", changed)
	}
	if changed := capabilities["tools"].(map[string]any)["listChanged"]; changed != false {
		t.Fatalf("tools.listChanged = %v", changed)
	}

	if !client.server.NotifyResourcesListChanged() {
		t.Fatal("the resource notification should be sent")
	}
	notification := client.notification(MethodResourcesListChanged)
	if _, ok := notification["id"]; ok {
		t.Fatalf("a notification must not carry an id: %v", notification)
	}

	if !client.server.NotifyPromptsListChanged() {
		t.Fatal("the prompt notification should be sent")
	}
	client.notification(MethodPromptsListChanged)

	// list still answers after the announcement.
	if list := resultOf(t, client.call(MethodResourcesList, nil)); list["resources"] == nil {
		t.Fatalf("resources = %v", list)
	}
}

// TestServerWithoutSourcesDeclaresNothing keeps the handshake honest: a
// capability that is not backed by a source is not advertised, and the
// method answers "not found".
func TestServerWithoutSourcesDeclaresNothing(t *testing.T) {
	client := startWireClient(t, ServerOptions{})

	init := resultOf(t, client.call(MethodInitialize, map[string]any{"protocolVersion": ProtocolVersion}))
	capabilities := init["capabilities"].(map[string]any)
	for _, name := range []string{"resources", "prompts"} {
		if _, ok := capabilities[name]; ok {
			t.Fatalf("capabilities = %v, %s must not be declared", capabilities, name)
		}
	}
	for _, method := range []string{MethodResourcesList, MethodResourcesRead, MethodPromptsList, MethodPromptsGet} {
		code, message := rpcErrorOf(t, client.call(method, map[string]any{}))
		if code != -32601 || !strings.Contains(message, "method not found") {
			t.Fatalf("%s = %d %q", method, code, message)
		}
	}
	if client.server.NotifyResourcesListChanged() || client.server.NotifyPromptsListChanged() {
		t.Fatal("a server without sources must not claim a change")
	}
}

// TestServerResourceHelperProcess is the child side of the client test: it
// serves a real workspace over stdio.
func TestServerResourceHelperProcess(t *testing.T) {
	if os.Getenv("AH_MCP_RESOURCE_HELPER") != "1" {
		return
	}
	root := os.Getenv("AH_MCP_RESOURCE_ROOT")
	local := executor.NewLocal(root)
	server := NewServer(ServerOptions{
		Name:    "resource-helper",
		Version: "1.0.0",
		Resources: &WorkspaceResources{
			Root:     root,
			Resolve:  func(path string) (string, error) { return tools.ResolveToolPath(root, path, local) },
			ReadFile: local.ReadFile,
		},
	})
	_ = server.Serve(context.Background(), os.Stdin, os.Stdout)
	os.Exit(0)
}

// TestClientReadsWorkspaceResources drives the server with the harness's own
// MCP client, in a child process: client and server each changing half of
// the resource protocol is what this catches.
func TestClientReadsWorkspaceResources(t *testing.T) {
	root := t.TempDir()
	notePath := filepath.Join(root, "hello.md")
	if err := os.WriteFile(notePath, []byte("# hello\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("do not serve\n"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	t.Setenv("AH_MCP_RESOURCE_HELPER", "1")
	t.Setenv("AH_MCP_RESOURCE_ROOT", root)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := Connect(ctx, ServerConfig{
		Name:    "self-resources",
		Command: os.Args[0],
		Args:    []string{"-test.run=TestServerResourceHelperProcess"},
		Timeout: 20,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	if !client.HasResourcesCapability() {
		t.Fatal("the server should advertise resources")
	}
	resources, err := client.ListResources(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(resources) != 1 || resources[0].URI != ResourceURI(notePath) {
		t.Fatalf("resources = %+v", resources)
	}
	read, err := client.ReadResource(ctx, resources[0].URI)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(read.Contents) != 1 || read.Contents[0].Text != "# hello\n" {
		t.Fatalf("contents = %+v", read.Contents)
	}
	if _, err := client.ReadResource(ctx, ResourceURI(outside)); err == nil {
		t.Fatal("an outside path must not be readable")
	}
}

// notExistText is the OS's own wording for a missing file: "no such file
// or directory" on Unix, "The system cannot find the file specified." on
// Windows. The resource error carries it through unchanged.
func notExistText(t *testing.T, path string) string {
	t.Helper()
	_, err := os.Stat(path)
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("stat %s: want a missing-file error, got %v", path, err)
	}
	return pathErr.Err.Error()
}
