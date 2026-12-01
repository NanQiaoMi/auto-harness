package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/NanQiaoMi/auto-harness/skills"
)

// This file is the server half of the prompt surface: the source
// interface, the skills-backed implementation behind harness mcp-serve, and
// the handler.
//
// A prompt is a named template that renders to messages. A skill is already
// that shape — a name, a description that says when it applies, and
// instructions — so exposing the skills as prompts costs one adapter and
// gives another host the same library the harness's own model sees.

// ErrUnknownPrompt marks a prompt name a source does not expose. The server
// reports it as -32602 (invalid params): the request named something that
// does not exist, which is a bad argument rather than a server failure.
var ErrUnknownPrompt = errors.New("unknown prompt")

// promptArgumentsName is the argument every skill prompt accepts: the
// request the instructions are applied to.
const promptArgumentsName = "args"

// PromptSource lists prompts and renders one.
type PromptSource interface {
	// ListPrompts returns the prompts the client may see.
	ListPrompts(ctx context.Context) ([]Prompt, error)
	// GetPrompt renders one prompt. An error wrapping ErrUnknownPrompt is
	// reported to the client as -32602.
	GetPrompt(ctx context.Context, name string, args map[string]any) (GetPromptResult, error)
}

// handlePrompt answers prompts/list and prompts/get.
func (s *Server) handlePrompt(ctx context.Context, message incoming) outgoing {
	switch message.Method {
	case MethodPromptsList:
		prompts, err := s.opts.Prompts.ListPrompts(ctx)
		if err != nil {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32603, Message: err.Error()}}
		}
		if prompts == nil {
			prompts = []Prompt{}
		}
		return outgoing{ID: message.ID, Result: ListPromptsResult{Prompts: prompts}}

	case MethodPromptsGet:
		var params GetPromptParams
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: " + err.Error()}}
		}
		if strings.TrimSpace(params.Name) == "" {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: a prompt name is required"}}
		}
		result, err := s.opts.Prompts.GetPrompt(ctx, params.Name, params.Arguments)
		if err != nil {
			code := -32603
			if errors.Is(err, ErrUnknownPrompt) {
				code = -32602
			}
			return outgoing{ID: message.ID, Error: &RPCError{Code: code, Message: err.Error()}}
		}
		if result.Messages == nil {
			result.Messages = []PromptMessage{}
		}
		return outgoing{ID: message.ID, Result: result}
	}
	return unknownMethod(message)
}

// SkillPrompts exposes the harness's skills as MCP prompts.
//
// The skill list is read on every call rather than snapshotted at startup:
// the runtime decides what a skill set is, and a reload that changes it
// should be visible to the next prompts/list without a restart. Announcing
// the change is the reload path's job — see Server.NotifyPromptsListChanged.
type SkillPrompts struct {
	// Skills returns the skills to expose, in the order they should be
	// listed. A nil function exposes nothing.
	Skills func(ctx context.Context) ([]*skills.Skill, error)
}

// ListPrompts lists one prompt per skill.
func (p *SkillPrompts) ListPrompts(ctx context.Context) ([]Prompt, error) {
	loaded, err := p.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Prompt, 0, len(loaded))
	for _, skill := range loaded {
		if skill == nil || strings.TrimSpace(skill.Name) == "" {
			continue
		}
		out = append(out, Prompt{
			Name:        PromptName(skill.Name),
			Title:       skill.Name,
			Description: skill.Description,
			Arguments: []PromptArgument{{
				Name:        promptArgumentsName,
				Description: "Optional request to apply the skill's instructions to. Omit to load the instructions alone.",
			}},
		})
	}
	return out, nil
}

// GetPrompt renders a skill as one user message.
//
// The message is the same block the /skill:name command produces: the
// skill's instructions with its location, so relative references resolve.
// The caller's arguments follow as the request those instructions apply to.
func (p *SkillPrompts) GetPrompt(ctx context.Context, name string, args map[string]any) (GetPromptResult, error) {
	loaded, err := p.list(ctx)
	if err != nil {
		return GetPromptResult{}, err
	}
	for _, skill := range loaded {
		if skill == nil || PromptName(skill.Name) != name {
			continue
		}
		block, err := skill.Block()
		if err != nil {
			return GetPromptResult{}, fmt.Errorf("prompt %s: %w", name, err)
		}
		text := block
		if request := stringArgument(args, promptArgumentsName); request != "" {
			text += "\n\nThe user's request, to apply these instructions to:\n" + request
		}
		return GetPromptResult{
			Description: skill.Description,
			Messages: []PromptMessage{{
				Role:    "user",
				Content: Content{Type: "text", Text: text},
			}},
		}, nil
	}
	return GetPromptResult{}, fmt.Errorf("%w: %s", ErrUnknownPrompt, name)
}

func (p *SkillPrompts) list(ctx context.Context) ([]*skills.Skill, error) {
	if p.Skills == nil {
		return nil, nil
	}
	return p.Skills(ctx)
}

// PromptName maps a skill name to a prompt name the protocol accepts.
//
// A skill name is already restricted to lowercase letters, digits and
// hyphens, so this is a guard rather than a conversion: anything the
// protocol does not allow becomes an underscore instead of making
// prompts/list emit a name the client cannot ask for.
func PromptName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

// stringArgument reads one string argument, tolerating a host that sent a
// number where the schema says string.
func stringArgument(args map[string]any, name string) string {
	value, ok := args[name]
	if !ok || value == nil {
		return ""
	}
	if text, isText := value.(string); isText {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
