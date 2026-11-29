package todo

import (
	"fmt"
	"strings"
	"testing"
)

func TestNormalizeFillsDefaultsAndTrims(t *testing.T) {
	got := Normalize([]Item{{ID: " t1 ", Content: "  do it  ", Evidence: "  because  "}})
	if len(got) != 1 {
		t.Fatalf("items = %v", got)
	}
	item := got[0]
	if item.ID != "t1" || item.Content != "do it" || item.Evidence != "because" {
		t.Fatalf("normalized item = %+v", item)
	}
	if item.Status != Pending || item.Priority != Medium {
		t.Fatalf("defaults = status %q priority %q", item.Status, item.Priority)
	}
}

func TestValidate(t *testing.T) {
	valid := []Item{
		{ID: "t1", Content: "read", Status: Completed, Priority: High, Evidence: "tests pass"},
		{ID: "t2", Content: "write", Status: InProgress, Priority: Medium},
		{ID: "t3", Content: "wait", Status: Blocked, Priority: Low, Evidence: "missing key"},
	}
	if err := Validate(valid); err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}

	tests := []struct {
		name  string
		items []Item
		want  string
	}{
		{
			name:  "empty content",
			items: []Item{{ID: "t1", Content: "", Status: Pending, Priority: Medium}},
			want:  "content is required",
		},
		{
			name: "duplicate id",
			items: []Item{
				{ID: "t1", Content: "a", Status: Pending, Priority: Medium},
				{ID: "t1", Content: "b", Status: Pending, Priority: Medium},
			},
			want: "duplicate id",
		},
		{
			name: "two in progress",
			items: []Item{
				{ID: "t1", Content: "a", Status: InProgress, Priority: Medium},
				{ID: "t2", Content: "b", Status: InProgress, Priority: Medium},
			},
			want: "at most one item",
		},
		{
			name:  "blocked without evidence",
			items: []Item{{ID: "t1", Content: "a", Status: Blocked, Priority: Medium}},
			want:  "must explain the blocker",
		},
		{
			name:  "bad status",
			items: []Item{{ID: "t1", Content: "a", Status: "done", Priority: Medium}},
			want:  "status",
		},
		{
			name:  "bad priority",
			items: []Item{{ID: "t1", Content: "a", Status: Pending, Priority: "urgent"}},
			want:  "priority",
		},
		{
			name:  "too many",
			items: make([]Item, MaxItems+1),
			want:  fmt.Sprintf("at most %d items", MaxItems),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.items)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestNextID(t *testing.T) {
	tests := []struct {
		items []Item
		want  string
	}{
		{nil, "t1"},
		{[]Item{{ID: "t1"}, {ID: "t2"}}, "t3"},
		{[]Item{{ID: "t10"}}, "t11"},
		{[]Item{{ID: "custom"}, {ID: "t4"}}, "t5"},
	}
	for _, tt := range tests {
		if got := NextID(tt.items); got != tt.want {
			t.Errorf("NextID(%v) = %q, want %q", tt.items, got, tt.want)
		}
	}
}

func TestContextBlockShowsActiveItems(t *testing.T) {
	items := []Item{
		{ID: "t1", Content: "read the code", Status: Completed, Priority: Medium},
		{ID: "t2", Content: "implement the cache", Status: InProgress, Priority: High},
		{ID: "t3", Content: "write tests", Status: Pending, Priority: Medium},
		{ID: "t4", Content: "wait for key", Status: Blocked, Priority: High, Evidence: "the API key is missing"},
	}
	block := ContextBlock(items)
	for _, want := range []string{
		"<todo_state>", "</todo_state>", "1/4 done",
		"[>] t2 implement the cache (high)",
		"[!] t4 wait for key (high) — blocked: the API key is missing",
		"[ ] t3 write tests",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block is missing %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "read the code") {
		t.Errorf("a completed item should be reduced to a count:\n%s", block)
	}
	if len(block) > MaxContextBytes {
		t.Errorf("block is %d bytes, want <= %d", len(block), MaxContextBytes)
	}
}

func TestContextBlockBoundsLongPlans(t *testing.T) {
	items := make([]Item, 0, MaxItems)
	for i := 0; i < MaxItems; i++ {
		items = append(items, Item{
			ID:       fmt.Sprintf("t%d", i+1),
			Content:  strings.Repeat("很长的步骤描述", 30),
			Status:   Pending,
			Priority: High,
		})
	}
	block := ContextBlock(items)
	if len(block) > MaxContextBytes {
		t.Fatalf("block is %d bytes, want <= %d", len(block), MaxContextBytes)
	}
	if !strings.HasSuffix(block, "</todo_state>") {
		t.Fatalf("block lost its closing tag:\n%s", block)
	}
	if len(items) > maxContextItems && !strings.Contains(block, "more") {
		t.Errorf("a truncated plan should say so:\n%s", block)
	}
}

func TestContextBlockEmptyAndComplete(t *testing.T) {
	if got := ContextBlock(nil); got != "" {
		t.Errorf("empty plan block = %q, want empty", got)
	}
	done := []Item{{ID: "t1", Content: "only step", Status: Completed, Priority: Medium}}
	block := ContextBlock(done)
	if !strings.Contains(block, "All items are completed") {
		t.Errorf("completed plan block = %q", block)
	}
}

func TestFormatListIncludesEveryItem(t *testing.T) {
	items := []Item{
		{ID: "t1", Content: "read", Status: Completed, Priority: Low, Evidence: "tests pass"},
		{ID: "t2", Content: "write", Status: Pending, Priority: Medium},
	}
	list := FormatList(items)
	for _, want := range []string{"[x] t1 read", "evidence: tests pass", "[ ] t2 write", "1/2 done"} {
		if !strings.Contains(list, want) {
			t.Errorf("list is missing %q:\n%s", want, list)
		}
	}
	if got := FormatList(nil); got != "No plan items." {
		t.Errorf("empty list = %q", got)
	}
}

func TestSummary(t *testing.T) {
	if got := Summary(nil); got != "empty plan" {
		t.Errorf("empty summary = %q", got)
	}
	got := Summary([]Item{
		{Status: Completed},
		{Status: InProgress},
		{Status: Blocked},
		{Status: Pending},
	})
	want := "1/4 done, 1 in progress, 1 blocked, 1 pending"
	if got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}
