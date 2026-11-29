package contextmgr

import (
	"encoding/json"
	"math"
	"sync/atomic"
	"unicode/utf8"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// Estimator estimates how many tokens a request will occupy.
//
// The default implementation is deliberately conservative: ASCII text is
// counted at roughly four characters per token, while non-ASCII runes
// are counted as one token each. A safety multiplier covers the fact
// that providers do not share one tokenizer.
type Estimator interface {
	EstimateText(string) int
	EstimateMessage(llm.Message) int
	EstimateMessages([]llm.Message) int
	EstimateTools([]llm.ToolDefinition) int
}

// HeuristicEstimator is a dependency-free token estimate.
type HeuristicEstimator struct {
	// Safety scales the estimate. Values below one are clamped to one;
	// zero means the default 1.10.
	Safety float64
}

func (e HeuristicEstimator) safety() float64 {
	if e.Safety <= 0 {
		return 1.10
	}
	if e.Safety < 1 {
		return 1
	}
	return e.Safety
}

// EstimateText estimates a string's token count.
func (e HeuristicEstimator) EstimateText(s string) int {
	if s == "" {
		return 0
	}
	var units float64
	for _, r := range s {
		if r < utf8.RuneSelf {
			units += 0.25
		} else {
			units++
		}
	}
	return int(math.Ceil(units * e.safety()))
}

// EstimateMessage estimates one message, including its envelope,
// image attachments and any tool-call arguments.
func (e HeuristicEstimator) EstimateMessage(m llm.Message) int {
	total := 6 + e.EstimateText(m.Content)
	for _, img := range m.Images {
		total += e.estimateImage(img)
	}
	for _, call := range m.ToolCalls {
		total += 8 + e.EstimateText(call.Name) + e.EstimateText(string(call.Arguments))
	}
	return total
}

func (e HeuristicEstimator) estimateImage(img llm.Image) int {
	base := 1024
	if img.Width > 0 && img.Height > 0 {
		pxTokens := int(math.Ceil(float64(img.Width*img.Height) / 750.0))
		if pxTokens < 256 {
			pxTokens = 256
		}
		if pxTokens > 2048 {
			pxTokens = 2048
		}
		base = pxTokens
	}
	return int(math.Ceil(float64(base) * e.safety()))
}

// EstimateMessages estimates a message sequence.
func (e HeuristicEstimator) EstimateMessages(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		total += e.EstimateMessage(m)
	}
	return total
}

// EstimateTools estimates the JSON-schema cost of the tool definitions.
func (e HeuristicEstimator) EstimateTools(tools []llm.ToolDefinition) int {
	total := 0
	for _, tool := range tools {
		data, err := json.Marshal(tool)
		if err != nil {
			total += 32
			continue
		}
		total += 8 + e.EstimateText(string(data))
	}
	return total
}

// AdaptiveEstimator wraps an estimator with a correction factor learned
// from provider-reported prompt usage.
//
// Providers do not publish their tokenizer, and the neutral usage shape
// excludes cache reads and writes from the input count. Comparing the
// estimate with the real prompt size after each request absorbs both
// errors. The factor is clamped to a narrow band, so a misreported usage
// cannot silently shrink the effective budget.
type AdaptiveEstimator struct {
	base    Estimator
	factor  atomic.Uint64 // math.Float64bits; zero means 1.0
	samples atomic.Int64
}

const (
	adaptiveMinTokens = 256
	adaptiveAlpha     = 0.2
	adaptiveMinFactor = 0.8
	adaptiveMaxFactor = 1.6
)

// NewAdaptiveEstimator wraps base. A nil base uses the heuristic
// estimator.
func NewAdaptiveEstimator(base Estimator) *AdaptiveEstimator {
	if base == nil {
		base = HeuristicEstimator{}
	}
	return &AdaptiveEstimator{base: base}
}

// Factor returns the current correction factor.
func (e *AdaptiveEstimator) Factor() float64 {
	if bits := e.factor.Load(); bits != 0 {
		return math.Float64frombits(bits)
	}
	return 1
}

// Samples returns how many usage observations were applied.
func (e *AdaptiveEstimator) Samples() int64 {
	return e.samples.Load()
}

// Observe updates the factor from one successful request. actual is the
// prompt tokens the provider reported; estimated was this estimator's
// prediction for the same request. Tiny requests are ignored because
// their fixed provider overhead dominates the ratio.
func (e *AdaptiveEstimator) Observe(actual, estimated int) {
	if actual <= 0 || estimated < adaptiveMinTokens {
		return
	}
	ratio := float64(actual) / float64(estimated)
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return
	}
	factor := e.Factor() * math.Pow(ratio, adaptiveAlpha)
	if factor < adaptiveMinFactor {
		factor = adaptiveMinFactor
	}
	if factor > adaptiveMaxFactor {
		factor = adaptiveMaxFactor
	}
	e.factor.Store(math.Float64bits(factor))
	e.samples.Add(1)
}

func (e *AdaptiveEstimator) scale(n int) int {
	if n <= 0 {
		return n
	}
	return int(math.Ceil(float64(n) * e.Factor()))
}

// EstimateText implements Estimator.
func (e *AdaptiveEstimator) EstimateText(s string) int {
	return e.scale(e.base.EstimateText(s))
}

// EstimateMessage implements Estimator.
func (e *AdaptiveEstimator) EstimateMessage(m llm.Message) int {
	return e.scale(e.base.EstimateMessage(m))
}

// EstimateMessages implements Estimator.
func (e *AdaptiveEstimator) EstimateMessages(msgs []llm.Message) int {
	return e.scale(e.base.EstimateMessages(msgs))
}

// EstimateTools implements Estimator.
func (e *AdaptiveEstimator) EstimateTools(tools []llm.ToolDefinition) int {
	return e.scale(e.base.EstimateTools(tools))
}
