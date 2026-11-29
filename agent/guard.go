package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// Guard defaults. They are conservative: a legitimate run can repeat a
// read a couple of times, and a hard task can go a few turns without a
// workspace change, before the extra turns stop buying information.
const (
	DefaultGuardRepeatWindow    = 8
	DefaultGuardRepeatThreshold = 3
	DefaultGuardStallTurns      = 4
)

// GuardOptions configures one agent's duplicate-call and no-progress
// detection. The zero value is normalized to the defaults; a nil
// pointer in Config disables the guard (the runtime decides the
// production default).
type GuardOptions struct {
	// RepeatWindow is how many recent tool calls are searched for a
	// duplicate.
	RepeatWindow int
	// RepeatThreshold is how often the same call and result may appear
	// in the window before the guard intervenes.
	RepeatThreshold int
	// StallTurns is how many consecutive unproductive turns are allowed
	// before the guard intervenes.
	StallTurns int
}

func (o GuardOptions) normalized() GuardOptions {
	if o.RepeatWindow <= 0 {
		o.RepeatWindow = DefaultGuardRepeatWindow
	}
	if o.RepeatThreshold <= 0 {
		o.RepeatThreshold = DefaultGuardRepeatThreshold
	} else if o.RepeatThreshold < 2 {
		o.RepeatThreshold = 2
	}
	if o.RepeatWindow < o.RepeatThreshold {
		o.RepeatWindow = o.RepeatThreshold
	}
	if o.StallTurns <= 0 {
		o.StallTurns = DefaultGuardStallTurns
	} else if o.StallTurns < 2 {
		o.StallTurns = 2
	}
	return o
}

// StopReason says why one Run ended. Every Run sets it, so a caller no
// longer has to infer "hit the turn cap" from a turn count or "stalled"
// from a missing answer.
type StopReason string

const (
	// StopCompleted is a run that ended on its own, with no queued work
	// and no settle continuation.
	StopCompleted StopReason = "completed"
	// StopMaxTurns is a run that exhausted MaxTurns.
	StopMaxTurns StopReason = "max_turns"
	// StopBudget is a run that exhausted MaxRunTokens.
	StopBudget StopReason = "budget"
	// StopLoop is a run stopped after repeating the same tool call and
	// result.
	StopLoop StopReason = "loop"
	// StopStalled is a run stopped after several turns made no
	// workspace change and produced no new tool output.
	StopStalled StopReason = "stalled"
	// StopAborted is a run cancelled by its context or an input hook.
	StopAborted StopReason = "aborted"
	// StopError is a run that ended because a request or tool failed.
	StopError StopReason = "error"
)

// guardOutcome is one turn's verdict.
type guardOutcome struct {
	// Reminder is a user message to append after the tool results.
	Reminder string
	// Stop ends the run after this turn.
	Stop StopReason
	// Report is the guard_triggered event payload.
	Report *ext.GuardReport
}

// guard tracks recent tool calls and per-turn progress. It is used from
// one run at a time; the agent loop serializes turn processing.
type guard struct {
	opts GuardOptions

	window []string
	seen   map[string]struct{}

	turnTools   int
	turnMutated bool
	turnNovel   bool

	repeatHit    bool
	repeatTool   string
	repeatCount  int
	unproductive int

	repeatReminded bool
	stallReminded  bool
}

func newGuard(opts GuardOptions) *guard {
	g := &guard{opts: opts.normalized()}
	g.reset()
	return g
}

// reset clears the per-run state. It is called at the start of every
// Run, so a previous conversation does not make the next one look
// stuck.
func (g *guard) reset() {
	if g == nil {
		return
	}
	g.window = nil
	g.seen = map[string]struct{}{}
	g.turnTools = 0
	g.turnMutated = false
	g.turnNovel = false
	g.repeatHit = false
	g.repeatTool = ""
	g.repeatCount = 0
	g.unproductive = 0
	g.repeatReminded = false
	g.stallReminded = false
}

// noteExternalInput resets the stall counter: a new user message (or a
// verification failure handed back to the model) is new information and
// deserves a fresh chance to change course.
func (g *guard) noteExternalInput() {
	if g == nil {
		return
	}
	g.unproductive = 0
	g.stallReminded = false
}

// observeTurn inspects one assistant turn's tool calls and results.
// calls and results are in the same order; a missing result is ignored.
func (g *guard) observeTurn(calls []llm.ToolCall, results []llm.Message, registry *tools.Registry) guardOutcome {
	if g == nil || len(calls) == 0 {
		return guardOutcome{}
	}
	g.turnTools = 0
	g.turnMutated = false
	g.turnNovel = false
	g.repeatHit = false
	g.repeatTool = ""
	g.repeatCount = 0

	for i := range calls {
		if i >= len(results) {
			break
		}
		call := calls[i]
		result := results[i]
		g.turnTools++
		if !result.IsError {
			if tool, ok := registry.Get(call.Name); !ok || !tool.ReadOnly {
				// A failed mutating call might still have written part of
				// a file, so only a successful one counts as progress.
				g.turnMutated = true
			}
		}
		if g.markNovel(result.Content, result.IsError) {
			g.turnNovel = true
		}
		g.recordSignature(call, result)
	}
	if g.turnTools == 0 {
		return guardOutcome{}
	}

	outcome := guardOutcome{}
	productive := g.turnMutated || g.turnNovel

	if g.repeatHit {
		if g.repeatReminded {
			outcome.Stop = StopLoop
			outcome.Report = &ext.GuardReport{
				Reason:     "repeat",
				Action:     "stop",
				Tool:       g.repeatTool,
				Count:      g.repeatCount,
				StopReason: string(StopLoop),
				Message: fmt.Sprintf("repeated the %s call and result %d times in the last %d tool calls",
					g.repeatTool, g.repeatCount, len(g.window)),
			}
		} else {
			g.repeatReminded = true
			outcome.Reminder = repeatReminder(g.repeatTool, g.repeatCount, len(g.window))
			outcome.Report = &ext.GuardReport{
				Reason: "repeat",
				Action: "remind",
				Tool:   g.repeatTool,
				Count:  g.repeatCount,
				Message: fmt.Sprintf("repeated the %s call and result %d times in the last %d tool calls",
					g.repeatTool, g.repeatCount, len(g.window)),
			}
		}
	} else {
		// A turn without a repetition breaks the streak: a later relapse
		// earns a fresh reminder before it can stop the run.
		g.repeatReminded = false
	}

	if productive {
		g.unproductive = 0
		g.stallReminded = false
	} else if outcome.Stop == "" {
		g.unproductive++
		if g.unproductive >= g.opts.StallTurns {
			if !g.stallReminded {
				g.stallReminded = true
				if outcome.Reminder == "" {
					outcome.Reminder = stallReminder(g.unproductive)
				}
				if outcome.Report == nil {
					outcome.Report = &ext.GuardReport{
						Reason:  "stall",
						Action:  "remind",
						Turns:   g.unproductive,
						Message: fmt.Sprintf("no workspace change or new tool output for %d turns", g.unproductive),
					}
				}
			} else {
				outcome.Stop = StopStalled
				outcome.Report = &ext.GuardReport{
					Reason:     "stall",
					Action:     "stop",
					Turns:      g.unproductive,
					StopReason: string(StopStalled),
					Message:    fmt.Sprintf("still no workspace change or new tool output after %d turns", g.unproductive),
				}
			}
		}
	}

	// A stop is final: a reminder appended in the same turn would never
	// be acted on.
	if outcome.Stop != "" {
		outcome.Reminder = ""
	}
	return outcome
}

// markNovel records a result content hash and reports whether this run
// has not seen that content before.
func (g *guard) markNovel(content string, isError bool) bool {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%t\x00%s", isError, content)))
	key := hex.EncodeToString(sum[:])
	if _, ok := g.seen[key]; ok {
		return false
	}
	g.seen[key] = struct{}{}
	return true
}

// recordSignature adds one tool call and its result to the sliding
// window and records whether the window now holds a repetition.
func (g *guard) recordSignature(call llm.ToolCall, result llm.Message) {
	signature := toolSignature(call, result.Content, result.IsError)
	if len(g.window) >= g.opts.RepeatWindow {
		g.window = g.window[len(g.window)-g.opts.RepeatWindow+1:]
	}
	g.window = append(g.window, signature)
	count := 0
	for _, item := range g.window {
		if item == signature {
			count++
		}
	}
	if count >= g.opts.RepeatThreshold && count > g.repeatCount {
		g.repeatHit = true
		g.repeatTool = call.Name
		g.repeatCount = count
	}
}

// toolSignature hashes the tool name, canonical arguments and the
// result content. Argument order and whitespace do not create a
// different signature: a model that reorders JSON keys is still
// repeating itself.
func toolSignature(call llm.ToolCall, content string, isError bool) string {
	sum := sha256.Sum256([]byte(call.Name + "\x00" + canonicalArgs(call.Arguments) + "\x00" +
		fmt.Sprintf("%t\x00", isError) + content))
	return hex.EncodeToString(sum[:])
}

// canonicalArgs turns JSON into a stable representation with sorted
// keys. Invalid JSON falls back to the trimmed raw bytes, which is the
// best a guard can do for a tool that never parsed them either.
func canonicalArgs(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return strings.TrimSpace(string(raw))
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return strings.TrimSpace(string(raw))
	}
	return string(normalized)
}

func repeatReminder(tool string, count, window int) string {
	return fmt.Sprintf(`<guard_reminder>
The same %s call, with the same arguments and the same result, appeared %d times in the last %d tool calls. Repeating it will not change the outcome.
Change approach: inspect the actual failure, edit the relevant file, or explain what blocks you and what you need. If it repeats again, the harness will stop this run.
</guard_reminder>`, tool, count, window)
}

func stallReminder(turns int) string {
	return fmt.Sprintf(`<guard_reminder>
The last %d turns made no workspace change and produced no new tool output. Repeating the same checks will not move the task forward.
Take a different action, or report what blocks you and what you need. If the next turn still makes no progress, the harness will stop this run.
</guard_reminder>`, turns)
}
