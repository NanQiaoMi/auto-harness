package telemetry

// OpenTelemetry GenAI semantic conventions.
//
// The harness keeps its own vocabulary (`pi.harness.*`, the pi convention) and
// adds the GenAI names beside it. Both describe the same span: an OTel backend
// that knows the GenAI conventions charts model, tool and token usage without a
// mapping table, while the harness's own names stay stable for the vocabulary
// its tests and dashboards already use.
//
// The names are the attribute keys from the OpenTelemetry semantic conventions
// for generative AI. They are strings, not an imported package: the kernel is
// dependency-free, and a constant is the whole contract.
const (
	// AttrGenAISystem is the provider family: "anthropic", "openai",
	// "deepseek".
	AttrGenAISystem = "gen_ai.system"
	// AttrGenAIRequestModel is the model id the caller asked for.
	AttrGenAIRequestModel = "gen_ai.request.model"
	// AttrGenAIResponseModel is the model the provider actually served.
	AttrGenAIResponseModel = "gen_ai.response.model"
	// AttrGenAIOperationName is what the span did: "chat", "execute_tool".
	AttrGenAIOperationName = "gen_ai.operation.name"
	// AttrGenAIUsageInputTokens and AttrGenAIUsageOutputTokens are the
	// token counts.
	AttrGenAIUsageInputTokens  = "gen_ai.usage.input_tokens"
	AttrGenAIUsageOutputTokens = "gen_ai.usage.output_tokens"
	// AttrGenAIToolName is the tool's name.
	AttrGenAIToolName = "gen_ai.tool.name"
	// AttrGenAIToolCallID identifies one tool call.
	AttrGenAIToolCallID = "gen_ai.tool.call.id"
	// AttrGenAIAgentName identifies the agent (the harness profile).
	AttrGenAIAgentName = "gen_ai.agent.name"

	// OperationChat and OperationExecuteTool are the operation names.
	OperationChat        = "chat"
	OperationExecuteTool = "execute_tool"
)

// GenAIAttributes lists the keys this package actually emits, so a schema test
// can assert they are all declared.
//
// AttrGenAIResponseModel, AttrGenAIToolCallID and AttrGenAIAgentName are part
// of the convention but not emitted yet: a response model is only known when a
// gateway reports one, a tool call id adds cardinality the current dashboards
// do not use, and the agent name is the profile, which the harness records as
// pi.harness.profile. They stay as constants so the mapping is complete when
// something needs them.
func GenAIAttributes() []string {
	return []string{
		AttrGenAISystem,
		AttrGenAIRequestModel,
		AttrGenAIOperationName,
		AttrGenAIUsageInputTokens,
		AttrGenAIUsageOutputTokens,
		AttrGenAIToolName,
	}
}

// GenAISystem maps the harness's provider name onto the convention's system
// value. An unknown provider is passed through: a backend that sees an
// unexpected value records it rather than losing it.
func GenAISystem(provider string) string {
	switch provider {
	case "anthropic", "openai", "deepseek", "gemini", "mistral", "ollama":
		return provider
	case "":
		return "unknown"
	}
	return provider
}

// RequestAttributes are the GenAI attributes of a model request span.
func RequestAttributes(provider, model string) SpanAttributes {
	return SpanAttributes{
		AttrGenAISystem:        GenAISystem(provider),
		AttrGenAIRequestModel:  model,
		AttrGenAIOperationName: OperationChat,
	}
}

// UsageAttributes are the GenAI token counts.
func UsageAttributes(input, output int) SpanAttributes {
	return SpanAttributes{
		AttrGenAIUsageInputTokens:  input,
		AttrGenAIUsageOutputTokens: output,
	}
}

// ToolAttributes are the GenAI attributes of a tool span.
func ToolAttributes(name string) SpanAttributes {
	return SpanAttributes{
		AttrGenAIToolName:      name,
		AttrGenAIOperationName: OperationExecuteTool,
	}
}
