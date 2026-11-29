package contextmgr

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

func TestHeuristicEstimatorIsConservative(t *testing.T) {
	e := HeuristicEstimator{}

	if got := e.EstimateText(""); got != 0 {
		t.Fatalf("empty text = %d, want 0", got)
	}
	if got := e.EstimateText(string(make([]byte, 400))); got != 111 {
		t.Fatalf("400 ASCII bytes = %d, want the conservative 111", got)
	}
	if got := e.EstimateText("你好世界"); got != 5 {
		t.Fatalf("four non-ASCII runes = %d, want 5", got)
	}
}

func TestHeuristicEstimatorIncludesToolCallsAndSchemas(t *testing.T) {
	e := HeuristicEstimator{}
	plain := llm.Message{Role: llm.RoleAssistant, Content: "run it"}
	called := plain
	called.ToolCalls = []llm.ToolCall{{
		ID:        "call-1",
		Name:      "bash",
		Arguments: []byte(`{"command":"echo hello"}`),
	}}

	if e.EstimateMessage(called) <= e.EstimateMessage(plain) {
		t.Fatal("a tool call must add to the message estimate")
	}
	if e.EstimateTools(nil) != 0 {
		t.Fatal("no tools must cost no prompt tokens")
	}
	tools := []llm.ToolDefinition{{
		Name:        "bash",
		Description: "run a command",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{"type": "string"},
			},
		},
	}}
	if e.EstimateTools(tools) <= 0 {
		t.Fatal("a tool schema must have a positive estimate")
	}
}

func TestHeuristicEstimatorIncludesImages(t *testing.T) {
	e := HeuristicEstimator{}
	plain := llm.Message{Role: llm.RoleUser, Content: "see"}
	smallImg := plain
	smallImg.Images = []llm.Image{{MediaType: "image/png", Width: 100, Height: 100}}
	bigImg := plain
	bigImg.Images = []llm.Image{{MediaType: "image/png", Width: 3000, Height: 3000}}
	noDims := plain
	noDims.Images = []llm.Image{{MediaType: "image/png"}}

	if got, base := e.EstimateMessage(smallImg), e.EstimateMessage(plain); got <= base {
		t.Fatalf("small image estimate %d did not exceed plain %d", got, base)
	}
	if e.EstimateMessage(bigImg) <= e.EstimateMessage(smallImg) {
		t.Fatalf("big image %d should cost more than small image %d",
			e.EstimateMessage(bigImg), e.EstimateMessage(smallImg))
	}
	if e.EstimateMessage(noDims) <= e.EstimateMessage(plain) {
		t.Fatalf("dimensionless image %d should add fallback tokens over %d",
			e.EstimateMessage(noDims), e.EstimateMessage(plain))
	}
}

func TestAdaptiveEstimatorLearnsFromUsage(t *testing.T) {
	e := NewAdaptiveEstimator(HeuristicEstimator{})
	text := strings.Repeat("a", 4000)
	base := e.EstimateText(text)
	if base < adaptiveMinTokens {
		t.Fatalf("fixture estimate %d is below the sampling floor", base)
	}
	e.Observe(base*2, base)
	factor := e.Factor()
	if factor <= 1 || factor > adaptiveMaxFactor {
		t.Fatalf("factor = %v, want an increase within the clamp", factor)
	}
	if got := e.EstimateText(text); got <= base {
		t.Fatalf("estimate did not grow: %d -> %d", base, got)
	}
	if e.Samples() != 1 {
		t.Fatalf("samples = %d, want 1", e.Samples())
	}
}

func TestAdaptiveEstimatorIgnoresSmallRequestsAndClamps(t *testing.T) {
	e := NewAdaptiveEstimator(nil)
	e.Observe(500, adaptiveMinTokens-1)
	if e.Samples() != 0 {
		t.Fatal("a request below the sampling floor was used")
	}
	for i := 0; i < 200; i++ {
		e.Observe(100000, 1000)
	}
	if e.Factor() != adaptiveMaxFactor {
		t.Fatalf("factor = %v, want the upper clamp %v", e.Factor(), adaptiveMaxFactor)
	}
	for i := 0; i < 200; i++ {
		e.Observe(1, 1000)
	}
	if e.Factor() != adaptiveMinFactor {
		t.Fatalf("factor = %v, want the lower clamp %v", e.Factor(), adaptiveMinFactor)
	}
}

func TestAdaptiveEstimatorConcurrentObserve(t *testing.T) {
	e := NewAdaptiveEstimator(HeuristicEstimator{})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				e.Observe(2000, 1000)
				_ = e.EstimateText("concurrent")
				_ = e.Factor()
			}
		}()
	}
	wg.Wait()
	if e.Samples() != 32*100 {
		t.Fatalf("samples = %d, want %d", e.Samples(), 32*100)
	}
}

func TestManagerCalibratesFromObservedUsage(t *testing.T) {
	m := NewManager(testOptions(), nil, nil, nil)
	input := copyInput([]llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("x", 4000)},
	})
	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.TokensAfter < adaptiveMinTokens {
		t.Fatalf("fixture estimate %d is below the sampling floor", res.TokensAfter)
	}
	adaptive, ok := m.estimator.(*AdaptiveEstimator)
	if !ok {
		t.Fatalf("estimator = %T, want *AdaptiveEstimator", m.estimator)
	}
	before := adaptive.Factor()
	m.ObserveUsage(res.TokensAfter * 2)
	if adaptive.Factor() <= before {
		t.Fatalf("factor did not move: %v -> %v", before, adaptive.Factor())
	}
	if adaptive.Samples() != 1 {
		t.Fatalf("samples = %d, want 1", adaptive.Samples())
	}
	status := m.Status(input)
	if status.EstimateScale <= 1 || status.EstimateSamples != 1 {
		t.Fatalf("status scale=%v samples=%d", status.EstimateScale, status.EstimateSamples)
	}
}

func TestManagerCalibrationCanBeDisabled(t *testing.T) {
	off := false
	opts := testOptions()
	opts.CalibrateEstimator = &off
	m := NewManager(opts, nil, nil, nil)
	input := copyInput([]llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("x", 4000)},
	})
	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	m.ObserveUsage(res.TokensAfter * 2)
	adaptive := m.estimator.(*AdaptiveEstimator)
	if adaptive.Samples() != 0 || adaptive.Factor() != 1 {
		t.Fatalf("calibration off: samples=%d factor=%v", adaptive.Samples(), adaptive.Factor())
	}
}
