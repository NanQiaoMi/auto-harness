package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/version"
)

// Server exposes harness tools to another MCP host.
//
// The harness is usually the client: it connects out to database, browser and
// filesystem servers. This is the other direction — the harness becomes the
// server, so an editor, another agent or a desktop client can call the tools
// it already has. The transports differ (stdio here), the protocol does not.
//
// The surface is deliberately a whitelist. A tool that runs arbitrary
// commands is the most useful thing to expose and the most dangerous, so the
// caller decides explicitly what leaves the process; nothing is exposed by
// default.

// ServerTool is one tool the server offers.
type ServerTool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	// Call runs the tool. A returned error becomes a JSON-RPC error; a
	// result with IsError set is a tool-level failure the client sees.
	Call func(ctx context.Context, args map[string]any) (ServerToolResult, error)
}

// ServerToolResult is what a server tool returns.
type ServerToolResult struct {
	Content    []Content
	Structured json.RawMessage
	IsError    bool
}

// TextResult builds a text result.
func TextResult(text string) ServerToolResult {
	return ServerToolResult{Content: []Content{{Type: "text", Text: text}}}
}

// ServerOptions configures the MCP server.
type ServerOptions struct {
	// Name and Version identify the server in the handshake.
	Name    string
	Title   string
	Version string
	// Instructions are optional hints for the client's model.
	Instructions string
	// Tools is the exposed surface.
	Tools []ServerTool
	// Resources exposes read-only resources. A nil source leaves the
	// capability out of the handshake entirely, so a client never calls
	// resources/* on a server that cannot answer.
	Resources ResourceSource
	// Prompts exposes prompts. A nil source leaves the capability out.
	Prompts PromptSource
	// Logf receives diagnostics. They go to stderr, never to stdout: the
	// protocol owns stdout.
	Logf func(format string, args ...any)
}

// Server speaks MCP over a pair of streams.
type Server struct {
	opts ServerOptions

	// mu guards out. The protocol loop writes responses from one
	// goroutine, and a list_changed notification may arrive from another
	// (a reload path), so the stream needs one lock rather than one per
	// caller.
	mu  sync.Mutex
	out *bufio.Writer
}

// NewServer builds a server.
func NewServer(opts ServerOptions) *Server {
	if opts.Name == "" {
		opts.Name = "auto-harness"
	}
	if opts.Version == "" {
		opts.Version = version.Version
	}
	return &Server{opts: opts}
}

// Tools returns the exposed tools.
func (s *Server) Tools() []ServerTool { return s.opts.Tools }

// incoming is one JSON-RPC message from the client. A notification has no id.
type incoming struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// outgoing is one JSON-RPC message to the client.
type outgoing struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Serve runs the protocol loop until the input closes or ctx is cancelled.
//
// Calls are handled one at a time. MCP allows concurrency, but the tools this
// server exposes share a workspace, and a client that wants parallelism can
// open more than one connection; serializing here keeps the agent's own
// invariants (one writer per session) intact.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	writer := bufio.NewWriter(out)
	s.attach(writer)
	defer s.detach()

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var message incoming
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			// A parse error has no id to answer to; MCP says use null.
			zero := 0
			s.write(outgoing{ID: &zero, Error: &RPCError{Code: -32700, Message: "parse error"}})
			continue
		}
		if message.ID == nil {
			// A notification: act on it or ignore it, but never answer.
			s.handleNotification(message)
			continue
		}
		s.write(s.handle(ctx, message))
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return fmt.Errorf("mcp: read: %w", err)
	}
	return nil
}

// attach makes the stream writable for the life of one Serve call.
func (s *Server) attach(out *bufio.Writer) {
	s.mu.Lock()
	s.out = out
	s.mu.Unlock()
}

// detach releases the stream and flushes what is left in it.
//
// It runs before Serve returns, so a notification arriving afterwards finds
// no stream and is dropped rather than written to a closed pipe.
func (s *Server) detach() {
	s.mu.Lock()
	writer := s.out
	s.out = nil
	s.mu.Unlock()
	if writer != nil {
		_ = writer.Flush()
	}
}

// write sends one message to the client and reports whether it left the
// process. A notification asks for the answer; a response ignores it.
func (s *Server) write(message outgoing) bool {
	message.JSONRPC = "2.0"
	encoded, err := json.Marshal(message)
	if err != nil {
		return false
	}
	encoded = append(encoded, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out == nil {
		return false
	}
	if _, err := s.out.Write(encoded); err != nil {
		return false
	}
	return s.out.Flush() == nil
}

// NotifyResourcesListChanged tells the client the exposed resource list
// changed, as notifications/resources/list_changed.
//
// It reports whether the notification was written. A server built without a
// resource source never declares the capability, so it has nothing to
// announce.
//
// There is no watcher behind this call. The resources are enumerated when
// the client asks, and the application decides when the set moved: a
// reload, a new skills directory, an operator signal. Polling the
// filesystem would turn a workstation's editor saves into protocol traffic
// and still miss the case that matters.
func (s *Server) NotifyResourcesListChanged() bool {
	if s.opts.Resources == nil {
		return false
	}
	return s.write(outgoing{Method: MethodResourcesListChanged})
}

// NotifyPromptsListChanged tells the client the exposed prompt list
// changed, as notifications/prompts/list_changed.
//
// The same contract as the resource notification: it fires when the reload
// path says the set moved, never on a timer.
func (s *Server) NotifyPromptsListChanged() bool {
	if s.opts.Prompts == nil {
		return false
	}
	return s.write(outgoing{Method: MethodPromptsListChanged})
}

// handleNotification reacts to the client's notifications.
func (s *Server) handleNotification(message incoming) {
	if message.Method == MethodInitialized && s.opts.Logf != nil {
		s.opts.Logf("client finished the MCP handshake")
	}
}

// handle answers one request.
func (s *Server) handle(ctx context.Context, message incoming) outgoing {
	switch message.Method {
	case MethodInitialize:
		return outgoing{ID: message.ID, Result: s.initializeResult(message.Params)}
	case MethodPing:
		return outgoing{ID: message.ID, Result: map[string]any{}}
	case MethodToolsList:
		return outgoing{ID: message.ID, Result: ToolListResult{Tools: s.protocolTools()}}
	case MethodToolsCall:
		return s.callTool(ctx, message)
	case MethodResourcesList, MethodResourcesRead:
		// The method exists in the protocol whether or not this server
		// offers resources; answering "not found" keeps the reply honest,
		// and the handshake already told the client not to ask.
		if s.opts.Resources == nil {
			return unknownMethod(message)
		}
		return s.handleResource(ctx, message)
	case MethodPromptsList, MethodPromptsGet:
		if s.opts.Prompts == nil {
			return unknownMethod(message)
		}
		return s.handlePrompt(ctx, message)
	default:
		return unknownMethod(message)
	}
}

// unknownMethod is the -32601 reply.
func unknownMethod(message incoming) outgoing {
	return outgoing{ID: message.ID, Error: &RPCError{Code: -32601, Message: "method not found: " + message.Method}}
}

// initializeResult answers the handshake.
func (s *Server) initializeResult(params json.RawMessage) InitializeResult {
	negotiated := ProtocolVersion
	var request InitializeParams
	if err := json.Unmarshal(params, &request); err == nil && request.ProtocolVersion != "" {
		// Echo the client's version when we speak it; otherwise answer
		// with ours and let the client decide.
		if request.ProtocolVersion == ProtocolVersion {
			negotiated = request.ProtocolVersion
		}
	}
	return InitializeResult{
		ProtocolVersion: negotiated,
		Capabilities:    s.capabilities(),
		ServerInfo: Implementation{
			Name:    s.opts.Name,
			Title:   s.opts.Title,
			Version: s.opts.Version,
		},
		Instructions: s.opts.Instructions,
	}
}

// capabilities describes what this server actually answers.
//
// A capability is a promise: it is declared only when a source exists to
// back it. tools keeps listChanged false because the exposure list is
// fixed at startup; resources and prompts declare listChanged because the
// reload path can announce a new set.
func (s *Server) capabilities() map[string]any {
	capabilities := map[string]any{
		"tools": map[string]any{"listChanged": false},
	}
	if s.opts.Resources != nil {
		// subscribe is left undeclared: the server does not push changes
		// for one URI, only for the list.
		capabilities["resources"] = map[string]any{"listChanged": true}
	}
	if s.opts.Prompts != nil {
		capabilities["prompts"] = map[string]any{"listChanged": true}
	}
	return capabilities
}

// protocolTools converts the exposed tools to the wire form.
func (s *Server) protocolTools() []Tool {
	out := make([]Tool, 0, len(s.opts.Tools))
	for _, tool := range s.opts.Tools {
		schema := tool.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, Tool{
			Name:        tool.Name,
			Title:       tool.Title,
			Description: tool.Description,
			InputSchema: schema,
		})
	}
	return out
}

// callTool runs one tool.
func (s *Server) callTool(ctx context.Context, message incoming) outgoing {
	var params CallToolParams
	if err := json.Unmarshal(message.Params, &params); err != nil {
		return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: " + err.Error()}}
	}
	if params.Name == "" {
		return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: a tool name is required"}}
	}
	var target *ServerTool
	for index := range s.opts.Tools {
		if s.opts.Tools[index].Name == params.Name {
			target = &s.opts.Tools[index]
			break
		}
	}
	if target == nil {
		return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "unknown tool: " + params.Name}}
	}
	result, err := safeCall(ctx, *target, params.Arguments)
	if err != nil {
		return outgoing{ID: message.ID, Error: &RPCError{Code: -32603, Message: err.Error()}}
	}
	return outgoing{ID: message.ID, Result: CallToolResult{
		Content:           result.Content,
		StructuredContent: result.Structured,
		IsError:           result.IsError,
	}}
}

// safeCall turns a panic in a tool into an error, so one bad tool cannot take
// the server down.
func safeCall(ctx context.Context, tool ServerTool, args map[string]any) (result ServerToolResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("tool %s panicked: %v", tool.Name, recovered)
		}
	}()
	if args == nil {
		args = map[string]any{}
	}
	return tool.Call(ctx, args)
}
