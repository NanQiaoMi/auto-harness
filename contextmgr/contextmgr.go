// Package contextmgr keeps an agent request inside a model's context
// window while preserving the parts of the transcript that matter.
//
// It is a small, pluggable foundation rather than a single summarizer:
// an Estimator decides how large a request is, an ArtifactStore can
// move oversized tool output out of the prompt, and a Summarizer turns
// older messages into a context capsule. The manager applies those
// layers in order and always leaves a deterministic hard-trim fallback.
package contextmgr

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/NanQiaoMi/auto-harness/llm"
)

const (
	DefaultContextWindow     = 128000
	DefaultMaxOutputTokens   = 8192
	DefaultReserveTokens     = 512
	DefaultCompactAt         = 0.75
	DefaultRecentMessages    = 8
	DefaultSummaryMaxTokens  = 2048
	DefaultSummaryChunkToken = 16000
	DefaultArtifactThreshold = 8000
	DefaultArtifactPreview   = 1500
)

// Options configures a Manager.
type Options struct {
	// ContextWindow is the model's total window. Zero falls back to the
	// input or DefaultContextWindow.
	ContextWindow int
	// MaxOutputTokens is reserved for the completion.
	MaxOutputTokens int
	// ReserveTokens is an extra safety margin for provider tokenizers.
	ReserveTokens int
	// CompactAt is the fraction of the prompt budget at which compaction
	// starts. Zero means DefaultCompactAt.
	CompactAt float64
	// KeepRecentTokens is the approximate recent transcript budget.
	// Zero derives a conservative share of the prompt budget.
	KeepRecentTokens int
	// KeepRecentMessages is the minimum number of recent units kept.
	KeepRecentMessages int
	// SummaryMaxTokens bounds one summary completion.
	SummaryMaxTokens int
	// SummaryChunkTokens bounds one summarizer input chunk.
	SummaryChunkTokens int
	// ArtifactThreshold is the byte size at which tool output is moved
	// to the artifact store.
	ArtifactThreshold int
	// ArtifactPreview is the number of bytes shown in the prompt.
	ArtifactPreview int
	// CalibrateEstimator enables learning the estimate correction factor
	// from provider-reported prompt usage. Nil means enabled.
	CalibrateEstimator *bool
}

func (o Options) withDefaults() Options {
	if o.ContextWindow <= 0 {
		o.ContextWindow = DefaultContextWindow
	}
	if o.MaxOutputTokens <= 0 {
		o.MaxOutputTokens = DefaultMaxOutputTokens
	}
	if o.ReserveTokens <= 0 {
		o.ReserveTokens = DefaultReserveTokens
	}
	if o.CompactAt <= 0 || o.CompactAt >= 1 {
		o.CompactAt = DefaultCompactAt
	}
	if o.KeepRecentMessages <= 0 {
		o.KeepRecentMessages = DefaultRecentMessages
	}
	if o.SummaryMaxTokens <= 0 {
		o.SummaryMaxTokens = DefaultSummaryMaxTokens
	}
	if o.SummaryChunkTokens <= 0 {
		o.SummaryChunkTokens = DefaultSummaryChunkToken
	}
	if o.ArtifactThreshold <= 0 {
		o.ArtifactThreshold = DefaultArtifactThreshold
	}
	if o.ArtifactPreview <= 0 {
		o.ArtifactPreview = DefaultArtifactPreview
	}
	return o
}

// Input is one request to size and, if needed, compact.
type Input struct {
	SystemPrompt    string
	Messages        []llm.Message
	Tools           []llm.ToolDefinition
	Model           string
	ContextWindow   int
	MaxOutputTokens int
	// State is transient context for this request that is not part of
	// the transcript, such as the current plan. A summary carries a
	// snapshot of it so a compacted session still knows what was in
	// progress; the per-turn state block remains authoritative.
	State string
}

// Result is the request to send and, when a summary was produced, the
// new persistent history that should replace the old one.
type Result struct {
	Messages     []llm.Message
	NewHistory   []llm.Message
	Compacted    bool
	Summary      string
	TokensBefore int
	TokensAfter  int
	PromptBudget int
	Warnings     []string
	Artifacts    []string
	// Deduped is the number of tool results sent as references to an
	// earlier identical result instead of being repeated in full.
	Deduped int
	// Trimmed reports that the outgoing request differs from the stored
	// transcript because it had to be cut to fit (artifacts or
	// truncation). Anything the model read earlier may no longer be in
	// this request.
	Trimmed bool
}

// CompactionStatus describes the most recent successful compaction.
type CompactionStatus struct {
	// Automatic distinguishes automatic request compaction from the
	// explicit /compact command.
	Automatic bool `json:"automatic"`
	// TokensBefore and TokensAfter are the request estimates on either
	// side of the compaction.
	TokensBefore int `json:"tokensBefore"`
	TokensAfter  int `json:"tokensAfter"`
	// SummaryBytes is the size of the generated context capsule.
	SummaryBytes int `json:"summaryBytes"`
	// Artifacts counts the large outputs moved out of the prompt.
	Artifacts int `json:"artifacts"`
	// At is when the compaction completed.
	At time.Time `json:"at"`
}

// Status is a read-only snapshot for UI and RPC clients. It deliberately
// excludes message and summary content: the inspector answers "how much
// room is left", not "what did the user say".
type Status struct {
	Model                  string  `json:"model,omitempty"`
	ContextWindow          int     `json:"contextWindow"`
	MaxOutputTokens        int     `json:"maxOutputTokens"`
	ReserveTokens          int     `json:"reserveTokens"`
	PromptBudget           int     `json:"promptBudget"`
	EstimatedTokens        int     `json:"estimatedTokens"`
	CompactAt              float64 `json:"compactAt"`
	CompactThresholdTokens int     `json:"compactThresholdTokens"`
	KeepRecentTokens       int     `json:"keepRecentTokens"`
	KeepRecentMessages     int     `json:"keepRecentMessages"`
	SummaryMaxTokens       int     `json:"summaryMaxTokens"`
	ArtifactDir            string  `json:"artifactDir,omitempty"`
	// EstimateScale is the learned correction factor (1 means the raw
	// heuristic), and EstimateSamples counts the usage observations that
	// shaped it.
	EstimateScale   float64           `json:"estimateScale,omitempty"`
	EstimateSamples int64             `json:"estimateSamples,omitempty"`
	LastCompaction  *CompactionStatus `json:"lastCompaction,omitempty"`
}

// Builder is the interface the agent depends on, so an application can
// replace the default manager with its own policy.
type Builder interface {
	Build(ctx context.Context, in Input) (Result, error)
}

// Inspector is implemented by context builders that expose budget
// diagnostics without changing the request.
type Inspector interface {
	Status(in Input) Status
}

// UsageObserver is implemented by context builders that calibrate their
// estimate from the prompt tokens a provider reports for the request
// they built. The agent calls it after a successful model turn.
type UsageObserver interface {
	ObserveUsage(promptTokens int)
}

// Manager is the default context budget and compression pipeline.
type Manager struct {
	opts       Options
	estimator  Estimator
	summarizer Summarizer
	artifacts  ArtifactStore

	mu           sync.Mutex
	lastCompact  *CompactionStatus
	lastEstimate int
}

// NewManager creates a context manager. Nil components receive safe
// defaults: the heuristic estimator and no summarizer/artifact store.
//
// The estimator is wrapped in an AdaptiveEstimator, so provider-reported
// usage can correct it online; with no observations the factor is one
// and the wrapped estimator's numbers are unchanged.
func NewManager(opts Options, estimator Estimator, summarizer Summarizer, artifacts ArtifactStore) *Manager {
	if estimator == nil {
		estimator = HeuristicEstimator{}
	}
	return &Manager{
		opts:       opts.withDefaults(),
		estimator:  NewAdaptiveEstimator(estimator),
		summarizer: summarizer,
		artifacts:  artifacts,
	}
}

// Build sizes a request and applies compression when needed.
func (m *Manager) Build(ctx context.Context, in Input) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	_, _, budget := m.limits(in)
	overhead := m.estimator.EstimateText(in.SystemPrompt) + m.estimator.EstimateTools(in.Tools)
	raw := cloneMessages(in.Messages)
	before := overhead + m.estimator.EstimateMessages(raw)
	limit := int(float64(budget) * m.opts.CompactAt)

	// Identical tool results are sent as a reference to the first copy.
	// The replacement exists only in the outgoing request: the
	// transcript and the persisted history keep the full text, so a
	// later compaction can never leave a reference pointing at a message
	// that is no longer there.
	outgoing, deduped := dedupeToolResults(raw)
	outgoingTokens := overhead + m.estimator.EstimateMessages(outgoing)

	res := Result{
		Messages:     outgoing,
		TokensBefore: before,
		TokensAfter:  outgoingTokens,
		PromptBudget: budget,
		Deduped:      deduped,
	}
	// Deduplication happens before the threshold check: a request that
	// only looked too large because it repeated itself does not need a
	// summary.
	if outgoingTokens <= limit {
		m.observe(res)
		return res, nil
	}

	working := raw
	units := groupUnits(working)
	keepStart := keepStartForBudget(units, m.estimator, budget-overhead,
		m.recentTokens(budget-overhead), m.opts.KeepRecentMessages)

	if keepStart > 0 && m.summarizer != nil {
		summary, err := m.summarizeUnits(ctx, units[:keepStart], budget, in.State, &res)
		if err != nil {
			res.Warnings = append(res.Warnings, "context summary failed: "+err.Error())
		} else if strings.TrimSpace(summary) != "" {
			newHistory := append([]llm.Message{summaryMessage(summary)},
				flattenUnits(units[keepStart:])...)
			newHistory = m.fitHistory(ctx, newHistory, budget-overhead, &res)
			res.NewHistory = newHistory
			res.Summary = summary
			res.Compacted = true
			working = newHistory
		}
	} else if keepStart > 0 && m.summarizer == nil {
		res.Warnings = append(res.Warnings,
			"no summarizer configured; old context may be dropped if the request exceeds its budget")
	}

	if overhead+m.estimator.EstimateMessages(working) > budget {
		working = m.fitHistory(ctx, working, budget-overhead, &res)
	}

	outgoing, deduped = dedupeToolResults(working)
	res.Messages = outgoing
	res.Deduped = deduped
	res.TokensAfter = overhead + m.estimator.EstimateMessages(outgoing)
	if res.TokensAfter > budget {
		res.Warnings = append(res.Warnings,
			fmt.Sprintf("context still exceeds budget: %d > %d tokens", res.TokensAfter, budget))
	}
	m.observe(res)
	return res, nil
}

// Estimate returns the prompt budget and the current request estimate
// without modifying anything. Duplicate tool results are counted as they
// would be sent.
func (m *Manager) Estimate(in Input) (budget, total int) {
	_, _, budget = m.limits(in)
	messages, _ := dedupeToolResults(in.Messages)
	total = m.estimator.EstimateText(in.SystemPrompt) +
		m.estimator.EstimateTools(in.Tools) +
		m.estimator.EstimateMessages(messages)
	return budget, total
}

// Status returns the current budget estimate and the last successful
// compaction. It is safe to call while a run is in progress.
func (m *Manager) Status(in Input) Status {
	window, maxOut, budget := m.limits(in)
	messages, _ := dedupeToolResults(in.Messages)
	total := m.estimator.EstimateText(in.SystemPrompt) +
		m.estimator.EstimateTools(in.Tools) +
		m.estimator.EstimateMessages(messages)

	out := Status{
		Model:                  in.Model,
		ContextWindow:          window,
		MaxOutputTokens:        maxOut,
		ReserveTokens:          m.opts.ReserveTokens,
		PromptBudget:           budget,
		EstimatedTokens:        total,
		CompactAt:              m.opts.CompactAt,
		CompactThresholdTokens: int(float64(budget) * m.opts.CompactAt),
		KeepRecentTokens:       m.recentTokens(budget),
		KeepRecentMessages:     m.opts.KeepRecentMessages,
		SummaryMaxTokens:       m.opts.SummaryMaxTokens,
		ArtifactDir:            artifactDirectory(m.artifacts),
	}
	if adaptive, ok := m.estimator.(*AdaptiveEstimator); ok {
		out.EstimateScale = adaptive.Factor()
		out.EstimateSamples = adaptive.Samples()
	}

	m.mu.Lock()
	if m.lastCompact != nil {
		copy := *m.lastCompact
		out.LastCompaction = &copy
	}
	m.mu.Unlock()
	return out
}

// ObserveUsage feeds the prompt tokens a provider reported for the most
// recent Build back into the estimator. It is a no-op when calibration is
// disabled or no request has been built.
func (m *Manager) ObserveUsage(promptTokens int) {
	if m.opts.CalibrateEstimator != nil && !*m.opts.CalibrateEstimator {
		return
	}
	m.mu.Lock()
	estimated := m.lastEstimate
	m.lastEstimate = 0
	m.mu.Unlock()
	if adaptive, ok := m.estimator.(*AdaptiveEstimator); ok {
		adaptive.Observe(promptTokens, estimated)
	}
}

func (m *Manager) observe(res Result) {
	m.mu.Lock()
	m.lastEstimate = res.TokensAfter
	if res.Compacted {
		m.lastCompact = &CompactionStatus{
			Automatic:    true,
			TokensBefore: res.TokensBefore,
			TokensAfter:  res.TokensAfter,
			SummaryBytes: len(res.Summary),
			Artifacts:    len(res.Artifacts),
			At:           time.Now().UTC(),
		}
	}
	m.mu.Unlock()
}

func (m *Manager) limits(in Input) (window, maxOut, budget int) {
	window = in.ContextWindow
	if window <= 0 {
		window = m.opts.ContextWindow
	}
	if window <= 0 {
		window = DefaultContextWindow
	}
	maxOut = in.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = m.opts.MaxOutputTokens
	}
	if maxOut <= 0 {
		maxOut = DefaultMaxOutputTokens
	}
	if maxOut >= window/2 {
		maxOut = window / 4
	}
	if maxOut < 1 {
		maxOut = 1
	}
	budget = window - maxOut - m.opts.ReserveTokens
	if budget < 1 {
		budget = 1
	}
	return window, maxOut, budget
}

func (m *Manager) summarizeUnits(ctx context.Context, units []unit, budget int, state string, res *Result) (string, error) {
	if len(units) == 0 {
		return "", nil
	}

	// A capsule from an earlier compaction is carried forward, not
	// summarized again. Only the messages dropped since then go through
	// the summarizer; the old capsule is merged with the result. This is
	// what keeps the cost of a later compaction proportional to what is
	// new, not to the whole session.
	previous := ""
	if len(units[0].msgs) == 1 && isSummaryMessage(units[0].msgs[0]) {
		previous = stripCapsuleState(strings.TrimSpace(StripSummaryPrefix(units[0].msgs[0].Content)))
		units = units[1:]
	}
	if len(units) == 0 {
		return previous, nil
	}

	messages := flattenUnits(units)
	chunkTokens := m.opts.SummaryChunkTokens
	if budget > 0 {
		limit := budget * 3 / 4
		if limit < 64 {
			limit = 64
		}
		if chunkTokens <= 0 || chunkTokens > limit {
			chunkTokens = limit
		}
	}
	if chunkTokens < 1 {
		chunkTokens = 1
	}
	summaryMax := m.summaryMaxTokens(budget)

	messages = m.prepareForSummary(ctx, messages, chunkTokens, res)
	chunks := chunkUnits(groupUnits(messages), m.estimator, chunkTokens)

	// The common incremental case: one new chunk plus the previous
	// capsule is a single summarizer call that sees the raw new
	// messages, so no detail is lost to an intermediate summary.
	if previous != "" && len(chunks) == 1 {
		capsule, err := m.mergeCapsule(ctx, previous, chunks[0], state, summaryMax)
		if err != nil {
			return "", err
		}
		return capsuleWithState(capsule, state), nil
	}

	var parts []string
	for _, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part, err := m.summarizer.Summarize(ctx, withSummaryState(chunk, state), summaryMax)
		if err != nil {
			return "", err
		}
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("contextmgr: summarizer returned no content")
	}

	var summary string
	var err error
	if previous == "" {
		if len(parts) == 1 {
			summary = parts[0]
		} else {
			summary, err = m.mergeSummaries(ctx, parts, state, summaryMax)
		}
	} else {
		summary, err = m.mergeSummaries(ctx, append([]string{previous}, parts...), state, summaryMax)
	}
	if err != nil {
		return "", err
	}
	return capsuleWithState(summary, state), nil
}

// capsuleStateHeading separates a summary from its plan snapshot. A
// snapshot from an earlier compaction is dropped before the capsule is
// merged again, so a long session carries one current state, not a pile
// of historical ones.
const capsuleStateHeading = "\n\n[Plan state at compaction]\n"

func capsuleWithState(capsule, state string) string {
	capsule = strings.TrimSpace(capsule)
	state = strings.TrimSpace(state)
	if state == "" {
		return capsule
	}
	return capsule + capsuleStateHeading + state
}

func stripCapsuleState(capsule string) string {
	if i := strings.Index(capsule, capsuleStateHeading); i >= 0 {
		return strings.TrimSpace(capsule[:i])
	}
	return capsule
}

// withSummaryState appends the transient plan state to a chunk so the
// summarizer can keep it in the capsule.
func withSummaryState(messages []llm.Message, state string) []llm.Message {
	state = strings.TrimSpace(state)
	if state == "" {
		return messages
	}
	out := make([]llm.Message, 0, len(messages)+1)
	out = append(out, messages...)
	out = append(out, llm.Message{
		Role:    llm.RoleUser,
		Content: "Current plan state (the capsule must keep it):\n" + state,
	})
	return out
}

// mergeCapsule updates an existing capsule with one new transcript
// chunk in a single summarizer call.
func (m *Manager) mergeCapsule(ctx context.Context, previous string, chunk []llm.Message, state string, maxTokens int) (string, error) {
	input := make([]llm.Message, 0, len(chunk)+3)
	input = append(input, llm.Message{
		Role:    llm.RoleUser,
		Content: "Previous context summary (older; keep its decisions and state unless the new transcript supersedes them):\n" + previous,
	})
	input = append(input, chunk...)
	if state = strings.TrimSpace(state); state != "" {
		input = append(input, llm.Message{
			Role:    llm.RoleUser,
			Content: "Current plan state (the capsule must keep it):\n" + state,
		})
	}
	input = append(input, llm.Message{
		Role: llm.RoleUser,
		Content: "Merge the previous summary and the new transcript into one updated context capsule. " +
			"Keep the user's goals, every decision and its reason, file paths, commands and errors, and the current plan state. " +
			"The new transcript wins where they disagree. Output only the capsule.",
	})
	capsule, err := m.summarizer.Summarize(ctx, input, maxTokens)
	if err != nil {
		return "", err
	}
	capsule = strings.TrimSpace(capsule)
	if capsule == "" {
		return "", fmt.Errorf("contextmgr: summarizer returned no content")
	}
	return capsule, nil
}

func (m *Manager) prepareForSummary(ctx context.Context, messages []llm.Message, chunkTokens int, res *Result) []llm.Message {
	out := cloneMessages(messages)
	for i := range out {
		if len(out[i].Images) > 0 {
			out[i] = degradeMessageImages(out[i])
		}
		if m.estimator.EstimateMessage(out[i]) <= chunkTokens {
			continue
		}
		if m.artifacts != nil {
			path, err := m.artifacts.Put(ctx, fmt.Sprintf("summary-%d", i), out[i].Content)
			if err == nil {
				preview := truncateUTF8(out[i].Content, m.opts.ArtifactPreview)
				out[i].Content = fmt.Sprintf(
					"[large message stored as artifact: %s; %d bytes]\nPreview:\n%s",
					path, len(out[i].Content), preview)
				appendArtifact(res, path)
				continue
			}
			res.Warnings = append(res.Warnings, "artifact write failed: "+err.Error())
		}
		out[i].Content = truncateUTF8(out[i].Content, chunkTokens*4) +
			"\n[clipped before summarization]"
	}
	return out
}

func (m *Manager) mergeSummaries(ctx context.Context, parts []string, state string, maxTokens int) (string, error) {
	for len(parts) > 1 {
		var next []string
		for i := 0; i < len(parts); i += 2 {
			var msgs []llm.Message
			msgs = append(msgs, llm.Message{
				Role:    llm.RoleUser,
				Content: "Partial context summary 1 (older):\n" + parts[i],
			})
			if i+1 < len(parts) {
				msgs = append(msgs, llm.Message{
					Role:    llm.RoleUser,
					Content: "Partial context summary 2 (newer):\n" + parts[i+1],
				})
			}
			msgs = append(msgs, llm.Message{
				Role: llm.RoleUser,
				Content: "Merge these partial summaries into one context capsule. " +
					"Keep every decision and its reason, file path, command, error and the plan state; " +
					"the newer summary wins where they disagree. Output only the capsule.",
			})
			if state = strings.TrimSpace(state); state != "" {
				msgs = append(msgs, llm.Message{
					Role:    llm.RoleUser,
					Content: "Current plan state (the capsule must keep it):\n" + state,
				})
			}
			merged, err := m.summarizer.Summarize(ctx, msgs, maxTokens)
			if err != nil {
				return "", err
			}
			merged = strings.TrimSpace(merged)
			if merged != "" {
				next = append(next, merged)
			}
		}
		if len(next) == 0 {
			return "", fmt.Errorf("contextmgr: merge summaries returned no content")
		}
		parts = next
	}
	return parts[0], nil
}

func (m *Manager) summaryMaxTokens(budget int) int {
	maxTokens := m.opts.SummaryMaxTokens
	if budget <= 0 {
		return maxTokens
	}
	limit := budget / 4
	if limit < 128 {
		limit = 128
	}
	if maxTokens > limit {
		maxTokens = limit
	}
	if maxTokens < 64 {
		maxTokens = 64
	}
	return maxTokens
}

func (m *Manager) fitHistory(ctx context.Context, messages []llm.Message, budget int, res *Result) []llm.Message {
	messages = cloneMessages(messages)
	if budget < 1 {
		budget = 1
	}
	if m.estimator.EstimateMessages(messages) <= budget {
		return messages
	}
	// From here on the outgoing messages can differ from the stored
	// transcript (artifacts, dropped units, truncation), so a tool
	// result the model saw earlier may be gone.
	res.Trimmed = true
	if m.artifacts != nil {
		messages = m.artifactizeToolResults(ctx, messages, res)
		if m.estimator.EstimateMessages(messages) <= budget {
			return messages
		}
	}

	var summary []llm.Message
	if len(messages) > 0 && isSummaryMessage(messages[0]) {
		summary = []llm.Message{messages[0]}
		messages = messages[1:]
	}
	units := groupUnits(messages)
	keepStart := keepStartForBudget(units, m.estimator, budget-summaryTokens(summary, m.estimator),
		m.recentTokens(budget), m.opts.KeepRecentMessages)
	kept := append(cloneMessages(summary), flattenUnits(units[keepStart:])...)

	lastUser := lastUserUnit(units)
	for m.estimator.EstimateMessages(kept) > budget && len(units)-keepStart > 1 {
		if lastUser >= 0 && keepStart >= lastUser {
			break
		}
		keepStart++
		kept = append(cloneMessages(summary), flattenUnits(units[keepStart:])...)
	}
	if m.estimator.EstimateMessages(kept) > budget {
		kept = m.truncateToFit(kept, budget)
	}
	return kept
}

func (m *Manager) artifactizeToolResults(ctx context.Context, messages []llm.Message, res *Result) []llm.Message {
	for i := range messages {
		if messages[i].Role != llm.RoleTool {
			continue
		}
		if len(messages[i].Content) < m.opts.ArtifactThreshold {
			continue
		}
		name := fmt.Sprintf("tool-%s-%d", messages[i].ToolCallID, i)
		path, err := m.artifacts.Put(ctx, name, messages[i].Content)
		if err != nil {
			res.Warnings = append(res.Warnings, "artifact write failed: "+err.Error())
			continue
		}
		preview := truncateUTF8(messages[i].Content, m.opts.ArtifactPreview)
		messages[i].Content = fmt.Sprintf(
			"[tool output stored as artifact: %s; %d bytes]\nPreview:\n%s",
			path, len(messages[i].Content), preview)
		appendArtifact(res, path)
	}
	return messages
}

func appendArtifact(res *Result, path string) {
	if path == "" {
		return
	}
	for _, existing := range res.Artifacts {
		if existing == path {
			return
		}
	}
	res.Artifacts = append(res.Artifacts, path)
}

func (m *Manager) truncateToFit(messages []llm.Message, budget int) []llm.Message {
	for m.estimator.EstimateMessages(messages) > budget {
		idx := -1
		for i := 1; i < len(messages)-1; i++ {
			if len(messages[i].Content) > 128 {
				idx = i
				break
			}
		}
		if idx < 0 {
			for i := len(messages) - 1; i >= 0; i-- {
				if isSummaryMessage(messages[i]) {
					continue
				}
				if len(messages[i].Content) > 0 {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			// If text is already small but images remain, degrade oldest
			// non-summary images into compact text placeholders.
			degraded := false
			for i := 0; i < len(messages); i++ {
				if !isSummaryMessage(messages[i]) && len(messages[i].Images) > 0 {
					messages[i] = degradeMessageImages(messages[i])
					degraded = true
					break
				}
			}
			if degraded {
				continue
			}
			break
		}
		oldLen := len(messages[idx].Content)
		newLen := oldLen / 2
		if newLen < 64 {
			newLen = 64
		}
		messages[idx].Content = truncateUTF8(messages[idx].Content, newLen) +
			fmt.Sprintf("\n[truncated to fit context; %d bytes omitted]", oldLen-newLen)
		if len(messages[idx].Content) >= oldLen {
			break
		}
	}
	// A single summary can be the only message left. Preserve its
	// leading structure by truncating it only after everything else
	// has failed.
	for m.estimator.EstimateMessages(messages) > budget && len(messages) == 1 {
		oldLen := len(messages[0].Content)
		if oldLen <= 64 {
			break
		}
		newLen := oldLen / 2
		if newLen < 64 {
			newLen = 64
		}
		messages[0].Content = truncateUTF8(messages[0].Content, newLen) +
			fmt.Sprintf("\n[truncated to fit context; %d bytes omitted]", oldLen-newLen)
	}
	return messages
}

func keepStartForBudget(units []unit, estimator Estimator, budget, recentTokens, recentMessages int) int {
	if len(units) == 0 {
		return 0
	}
	if recentMessages <= 0 {
		recentMessages = DefaultRecentMessages
	}
	start := len(units)
	used := 0
	count := 0
	for i := len(units) - 1; i >= 0; i-- {
		if start < len(units) && (count >= recentMessages || (recentTokens > 0 && used >= recentTokens)) {
			break
		}
		tokens := estimator.EstimateMessages(units[i].msgs)
		if start < len(units) && budget > 0 && used+tokens > budget {
			break
		}
		start = i
		used += tokens
		count++
	}
	if start == len(units) {
		start = len(units) - 1
	}
	if lastUser := lastUserUnit(units); lastUser >= 0 && lastUser < start {
		start = lastUser
	}
	return start
}

func (m *Manager) recentTokens(budget int) int {
	if m.opts.KeepRecentTokens > 0 {
		return m.opts.KeepRecentTokens
	}
	if budget <= 0 {
		return 0
	}
	recent := budget / 3
	if recent < 1024 {
		recent = 1024
	}
	if recent > 32000 {
		recent = 32000
	}
	if recent > budget {
		recent = budget
	}
	return recent
}

func chunkUnits(units []unit, estimator Estimator, maxTokens int) [][]llm.Message {
	var chunks [][]llm.Message
	var current []llm.Message
	used := 0
	for _, u := range units {
		tokens := estimator.EstimateMessages(u.msgs)
		if len(current) > 0 && used+tokens > maxTokens {
			chunks = append(chunks, current)
			current = nil
			used = 0
		}
		current = append(current, u.msgs...)
		used += tokens
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}

func artifactDirectory(store ArtifactStore) string {
	if locator, ok := store.(interface{ Directory() string }); ok {
		return locator.Directory()
	}
	return ""
}

func summaryTokens(messages []llm.Message, estimator Estimator) int {
	return estimator.EstimateMessages(messages)
}

func cloneMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	for i, m := range messages {
		out[i] = m
		if m.Images != nil {
			out[i].Images = append([]llm.Image(nil), m.Images...)
		}
		if m.ToolCalls != nil {
			out[i].ToolCalls = append([]llm.ToolCall(nil), m.ToolCalls...)
		}
	}
	return out
}

func degradeMessageImages(m llm.Message) llm.Message {
	if len(m.Images) == 0 {
		return m
	}
	var lines []string
	if m.Content != "" {
		lines = append(lines, m.Content)
	}
	for _, img := range m.Images {
		lines = append(lines, img.Placeholder())
	}
	m.Content = strings.Join(lines, "\n")
	m.Images = nil
	return m
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && maxBytes < len(s) && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}
