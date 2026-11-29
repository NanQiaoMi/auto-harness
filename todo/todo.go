// Package todo defines the agent's task plan.
//
// A plan is an ordered list of items. The package owns the item shape,
// the invariants every plan keeps, and the compact block the agent
// injects at the tail of a request. It deliberately depends on nothing
// else in the harness, so the session and tool packages can both use it
// without an import cycle.
package todo

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxItems bounds one plan. A plan longer than this is not a plan;
	// it is a backlog, and a model that needs one should use a file.
	MaxItems = 50
	// MaxContentRunes bounds one item's description.
	MaxContentRunes = 500
	// MaxEvidenceRunes bounds the verification or blockage note.
	MaxEvidenceRunes = 1000
	// MaxContextBytes bounds the tail block. At roughly four bytes per
	// token it stays under 200 tokens even when every line is full.
	MaxContextBytes = 720
	// maxContextItems bounds how many active items the tail block shows.
	maxContextItems = 10
	// maxContentRunes caps one item in the tail block.
	maxContentRunes = 60
	// maxEvidenceRunes caps one evidence note in the tail block.
	maxEvidenceRunes = 70
)

// Status is an item's state.
type Status string

const (
	// Pending is work that has not started.
	Pending Status = "pending"
	// InProgress is the one item the agent is working on now.
	InProgress Status = "in_progress"
	// Completed is work that is done.
	Completed Status = "completed"
	// Blocked is work that cannot continue without something else.
	Blocked Status = "blocked"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case Pending, InProgress, Completed, Blocked:
		return true
	}
	return false
}

// Priority is an item's relative importance.
type Priority string

const (
	High   Priority = "high"
	Medium Priority = "medium"
	Low    Priority = "low"
)

// Valid reports whether p is a known priority.
func (p Priority) Valid() bool {
	switch p {
	case High, Medium, Low:
		return true
	}
	return false
}

// Item is one step of a plan.
type Item struct {
	// ID is stable for the life of the item. The tool assigns t1, t2, ...
	ID string `json:"id"`
	// Content is what the step is.
	Content string `json:"content"`
	// Status is pending, in_progress, completed or blocked.
	Status Status `json:"status"`
	// Priority is high, medium or low.
	Priority Priority `json:"priority,omitempty"`
	// Evidence is why an item is blocked, or how a completed item was
	// verified. P1-2 will require it for completion.
	Evidence string `json:"evidence,omitempty"`
}

// Counts summarizes a plan by status.
type Counts struct {
	Total      int `json:"total"`
	Pending    int `json:"pending"`
	InProgress int `json:"inProgress"`
	Completed  int `json:"completed"`
	Blocked    int `json:"blocked"`
}

// State is the payload the todo_update event carries and the JSON
// output mode writes. It is a full snapshot, not a delta.
type State struct {
	Items  []Item `json:"items"`
	Counts Counts `json:"counts"`
}

// StateOf builds a State from a list.
func StateOf(items []Item) State {
	out := State{Items: append([]Item(nil), items...)}
	out.Counts = Count(items)
	return out
}

// Count summarizes a list.
func Count(items []Item) Counts {
	c := Counts{Total: len(items)}
	for _, it := range items {
		switch it.Status {
		case Pending:
			c.Pending++
		case InProgress:
			c.InProgress++
		case Completed:
			c.Completed++
		case Blocked:
			c.Blocked++
		}
	}
	return c
}

// Normalize returns a copy with whitespace trimmed and the default
// status and priority filled in. It does not repair invalid values;
// Validate reports those.
func Normalize(items []Item) []Item {
	out := make([]Item, len(items))
	for i, it := range items {
		it.ID = strings.TrimSpace(it.ID)
		it.Content = strings.TrimSpace(it.Content)
		it.Evidence = strings.TrimSpace(it.Evidence)
		if it.Status == "" {
			it.Status = Pending
		}
		if it.Priority == "" {
			it.Priority = Medium
		}
		out[i] = it
	}
	return out
}

// Validate checks every invariant a plan must keep.
func Validate(items []Item) error {
	if len(items) > MaxItems {
		return fmt.Errorf("a plan may hold at most %d items (got %d)", MaxItems, len(items))
	}
	ids := make(map[string]bool, len(items))
	inProgress := 0
	for i, it := range items {
		n := i + 1
		if it.ID == "" {
			return fmt.Errorf("item %d: id is required", n)
		}
		if len(it.ID) > 32 {
			return fmt.Errorf("item %d: id %q is longer than 32 bytes", n, it.ID)
		}
		if ids[it.ID] {
			return fmt.Errorf("item %d: duplicate id %q", n, it.ID)
		}
		ids[it.ID] = true
		if it.Content == "" {
			return fmt.Errorf("item %s: content is required", it.ID)
		}
		if utf8.RuneCountInString(it.Content) > MaxContentRunes {
			return fmt.Errorf("item %s: content is longer than %d characters", it.ID, MaxContentRunes)
		}
		if !it.Status.Valid() {
			return fmt.Errorf("item %s: status %q is not one of pending, in_progress, completed, blocked", it.ID, it.Status)
		}
		if !it.Priority.Valid() {
			return fmt.Errorf("item %s: priority %q is not one of high, medium, low", it.ID, it.Priority)
		}
		if utf8.RuneCountInString(it.Evidence) > MaxEvidenceRunes {
			return fmt.Errorf("item %s: evidence is longer than %d characters", it.ID, MaxEvidenceRunes)
		}
		if it.Status == InProgress {
			inProgress++
		}
		if it.Status == Blocked && it.Evidence == "" {
			return fmt.Errorf("item %s: a blocked item must explain the blocker in evidence", it.ID)
		}
	}
	if inProgress > 1 {
		return fmt.Errorf("at most one item may be in progress (found %d)", inProgress)
	}
	return nil
}

// NextID returns the next unused tN identifier.
func NextID(items []Item) string {
	max := 0
	for _, it := range items {
		if !strings.HasPrefix(it.ID, "t") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(it.ID, "t"))
		if err == nil && n > max {
			max = n
		}
	}
	return fmt.Sprintf("t%d", max+1)
}

// Find returns the index of the item with id.
func Find(items []Item, id string) (int, bool) {
	for i, it := range items {
		if it.ID == id {
			return i, true
		}
	}
	return 0, false
}

// Summary describes a plan in one line.
func Summary(items []Item) string {
	if len(items) == 0 {
		return "empty plan"
	}
	c := Count(items)
	parts := []string{fmt.Sprintf("%d/%d done", c.Completed, c.Total)}
	if c.InProgress > 0 {
		parts = append(parts, fmt.Sprintf("%d in progress", c.InProgress))
	}
	if c.Blocked > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", c.Blocked))
	}
	if c.Pending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending", c.Pending))
	}
	return strings.Join(parts, ", ")
}

// Marker is the one-character status marker used in rendered lists.
func Marker(s Status) string {
	switch s {
	case InProgress:
		return "[>]"
	case Completed:
		return "[x]"
	case Blocked:
		return "[!]"
	default:
		return "[ ]"
	}
}

// FormatList renders the whole plan. It is what the list action
// returns and what an expanded TUI view shows.
func FormatList(items []Item) string {
	if len(items) == 0 {
		return "No plan items."
	}
	var b strings.Builder
	b.WriteString("Plan: ")
	b.WriteString(Summary(items))
	b.WriteString("\n")
	for _, it := range items {
		b.WriteString(formatLine(it, MaxContentRunes, MaxEvidenceRunes))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ContextBlock renders the compact tail block the agent injects. It
// returns an empty string for an empty plan. The block never exceeds
// MaxContextBytes.
//
// The block shows the item in progress, then blocked items, then
// pending items. Completed items are reduced to the count in the
// header: they matter for progress, not for deciding what to do next.
func ContextBlock(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	ordered := make([]Item, 0, len(items))
	for _, it := range items {
		if it.Status == InProgress {
			ordered = append(ordered, it)
		}
	}
	for _, it := range items {
		if it.Status == Blocked {
			ordered = append(ordered, it)
		}
	}
	for _, it := range items {
		if it.Status == Pending {
			ordered = append(ordered, it)
		}
	}

	var b strings.Builder
	b.WriteString("<todo_state>\nPlan: ")
	b.WriteString(Summary(items))
	b.WriteString("\n")
	if len(ordered) == 0 {
		b.WriteString("All items are completed.\n")
	}
	shown := 0
	for _, it := range ordered {
		if shown >= maxContextItems {
			break
		}
		line := formatLine(it, maxContentRunes, maxEvidenceRunes)
		// Keep room for the closing tag and a possible ellipsis line.
		if b.Len()+len(line)+len("\n</todo_state>")+80 > MaxContextBytes {
			break
		}
		b.WriteString(line)
		b.WriteString("\n")
		shown++
	}
	if remaining := len(ordered) - shown; remaining > 0 {
		fmt.Fprintf(&b, "... and %d more (use todo list for the full plan)\n", remaining)
	}
	b.WriteString("</todo_state>")
	if b.Len() > MaxContextBytes {
		// Defensive: the header itself can be long only if the counts
		// are huge, which MaxItems already rules out.
		return truncateBytes(b.String(), MaxContextBytes)
	}
	return b.String()
}

// formatLine renders one item. Content and evidence are trimmed to the
// given limits so one long item cannot crowd out the rest.
func formatLine(it Item, contentLimit, evidenceLimit int) string {
	var b strings.Builder
	b.WriteString(Marker(it.Status))
	b.WriteString(" ")
	b.WriteString(it.ID)
	b.WriteString(" ")
	b.WriteString(truncateRunes(it.Content, contentLimit))
	if it.Priority != "" && it.Priority != Medium {
		fmt.Fprintf(&b, " (%s)", it.Priority)
	}
	if it.Evidence != "" {
		b.WriteString(" — ")
		if it.Status == Blocked {
			b.WriteString("blocked: ")
			// Drop the "blocked: " prefix from the evidence if the
			// model already wrote it, so the line stays readable.
			evidence := strings.TrimSpace(strings.TrimPrefix(it.Evidence, "blocked:"))
			b.WriteString(truncateRunes(evidence, evidenceLimit))
		} else {
			b.WriteString("evidence: ")
			b.WriteString(truncateRunes(it.Evidence, evidenceLimit))
		}
	}
	return b.String()
}

// truncateRunes shortens s to n runes, appending an ellipsis when it
// cut something.
func truncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	if n == 1 {
		return "…"
	}
	return string(runes[:n-1]) + "…"
}

// truncateBytes shortens s to at most n bytes without splitting a
// multi-byte character.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
