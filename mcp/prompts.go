package mcp

// This file holds the prompt half of the protocol surface: the types
// prompts/list and prompts/get exchange. The client side never calls
// them — the harness's own model gets skills as a system prompt block, not
// as MCP prompts — so they exist for the server (harness mcp-serve).
//
// A prompt is a named template the host turns into messages. For the
// harness it is the natural shape of a skill: a name, a description that
// says when it applies, and instructions.

// Prompt is a prompt a server lists in prompts/list.
type Prompt struct {
	Name        string           `json:"name"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// PromptArgument is one argument a prompt accepts.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// ListPromptsResult is the response to prompts/list.
type ListPromptsResult struct {
	Prompts    []Prompt `json:"prompts"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

// GetPromptParams are the parameters of prompts/get.
//
// The values are decoded as any because a host may send a number where the
// schema says string; a strict map[string]string would turn that into a
// protocol error for no gain.
type GetPromptParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// PromptMessage is one message of a rendered prompt.
type PromptMessage struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// GetPromptResult is the response to prompts/get.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}
