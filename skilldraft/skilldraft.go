// Package skilldraft turns a finished run into a draft SKILL.md.
//
// The harness already reads skills; writing one is the part that needs taste.
// A run that worked is evidence of a procedure — the tools it reached for, the
// order, the command that finally went green — and turning that evidence into a
// draft a person edits is cheaper than writing from a blank page.
//
// The draft is deliberately conservative: it repeats what the trace contains
// (tool names, the first line of commands that succeeded, the user's opening
// request) and never invents a rationale. Nothing is installed: a skill is
// instructions for a model, and a generated instruction file that lands in the
// skill directory without review is a way to teach the model something nobody
// read.
//
// FromTrace drafts one finished run. FromReport is the batch entry point: it
// reads an eval report, finds the trace of every failed task, and writes one
// draft per failure with the provenance a later regression comparison needs.
// Both write files only under a drafts directory; neither installs anything.
package skilldraft

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Options configures one draft.
type Options struct {
	// Name overrides the slug derived from the title.
	Name string
	// Description overrides the derived one.
	Description string
	// Title overrides the heading.
	Title string
	// MaxSteps caps the step list (default 12).
	MaxSteps int
	// Now is injectable for tests.
	Now func() time.Time
}

// Draft is a generated SKILL.md.
type Draft struct {
	Name        string
	Description string
	Title       string
	// Prompt is the user's opening request, trimmed.
	Prompt string
	// Steps are the tool calls in order, deduplicated.
	Steps []string
	// Checks are commands that exited zero in the run.
	Checks []string
	// Notes explain what the draft could not derive.
	Notes []string
	// Records is how many trace records were read.
	Records int
	// DraftedAt is the generation timestamp.
	DraftedAt time.Time
	// GeneratedFrom is the batch provenance: the report, the pack, the task
	// and the run this draft came from. It is nil for a single-trace draft,
	// which writes the old frontmatter unchanged.
	GeneratedFrom *GeneratedFrom
	// TargetTasks is the task set this draft is meant to improve. It is
	// inferred from the report and meant to be edited by hand.
	TargetTasks []string
}

// GeneratedFrom is where a batch draft came from.
//
// The tuple is the evidence trail: anyone holding the draft can open the
// report, find the run and read the trace the draft was written from.
type GeneratedFrom struct {
	// Pack is the suite (pack) the task belongs to.
	Pack string
	// Task is the task id inside that pack.
	Task string
	// RunID names the failed repetition.
	RunID string
	// Report is the report path as the caller spelled it.
	Report string
	// GeneratedAt is the generation timestamp.
	GeneratedAt time.Time
}

// record is the subset of a trace record this package reads.
type record struct {
	Type    string `json:"type"`
	Tool    string `json:"tool"`
	Message *struct {
		Role string `json:"role"`
		Text string `json:"text"`
	} `json:"message"`
	Arguments json.RawMessage `json:"arguments"`
	Result    *struct {
		IsError  bool   `json:"is_error"`
		ExitCode int    `json:"exit_code"`
		Content  string `json:"content"`
	} `json:"result"`
}

// FromTrace builds a draft from a JSONL event stream.
//
// The stream is the harness's own (`--mode json`, a serve dump, or a session
// event log). A line that is not JSON is skipped: a trace with one broken line
// still has a usable procedure in it.
func FromTrace(reader io.Reader, opts Options) (Draft, error) {
	if opts.MaxSteps <= 0 {
		opts.MaxSteps = 12
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	draft := Draft{DraftedAt: opts.Now().UTC()}
	var prompt string
	var assistantText string
	seenSteps := map[string]bool{}
	// A command is recorded as pending until its execution ends; only the
	// ones that ended without an error become verification candidates.
	pendingCommand := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item record
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		draft.Records++
		switch item.Type {
		case "message_end":
			if item.Message == nil {
				continue
			}
			switch item.Message.Role {
			case "user":
				if strings.TrimSpace(prompt) == "" {
					prompt = strings.TrimSpace(item.Message.Text)
				}
			case "assistant":
				assistantText = strings.TrimSpace(item.Message.Text)
			}
		case "tool_execution_start", "tool_call":
			if item.Tool == "" {
				continue
			}
			step := describeTool(item.Tool, item.Arguments)
			if step == "" || seenSteps[step] {
				continue
			}
			seenSteps[step] = true
			if len(draft.Steps) < opts.MaxSteps {
				draft.Steps = append(draft.Steps, step)
			}
			if command := commandOf(item.Arguments); command != "" {
				pendingCommand = command
			}
		case "tool_execution_end":
			command := pendingCommand
			if command == "" {
				command = commandOf(item.Arguments)
			}
			failed := false
			if item.Result != nil {
				failed = item.Result.IsError || item.Result.ExitCode != 0
			}
			if command != "" && !failed && !containsString(draft.Checks, command) {
				draft.Checks = append(draft.Checks, command)
			}
			pendingCommand = ""
		}
	}
	if err := scanner.Err(); err != nil {
		return Draft{}, fmt.Errorf("skilldraft: %w", err)
	}
	if draft.Records == 0 {
		return Draft{}, fmt.Errorf("skilldraft: the trace has no records")
	}
	if len(draft.Steps) == 0 {
		return Draft{}, fmt.Errorf("skilldraft: the trace has no tool calls to describe")
	}

	draft.Prompt = clip(prompt, 400)
	if draft.Prompt == "" {
		draft.Notes = append(draft.Notes, "the trace has no user message: write the \"When to use\" section yourself")
	}
	draft.Title = strings.TrimSpace(opts.Title)
	if draft.Title == "" {
		draft.Title = titleFromPrompt(draft.Prompt)
	}
	if draft.Title == "" {
		draft.Title = "Drafted procedure"
	}
	draft.Name = strings.TrimSpace(opts.Name)
	if draft.Name == "" {
		draft.Name = Slug(draft.Title)
	}
	draft.Description = strings.TrimSpace(opts.Description)
	if draft.Description == "" {
		draft.Description = describeFromPrompt(draft.Prompt)
	}
	if draft.Description == "" {
		draft.Description = "Procedure drafted from a successful run; edit this description before installing."
		draft.Notes = append(draft.Notes, "the description is a placeholder: it is the model's only routing signal, so make it specific")
	}
	if len(draft.Checks) == 0 {
		draft.Notes = append(draft.Notes, "no command finished successfully in the trace, so this draft has no verification step")
	}
	if assistantText != "" {
		draft.Notes = append(draft.Notes, "the run ended with: "+clip(assistantText, 200))
	}
	return draft, nil
}

// Markdown renders the draft as a SKILL.md body.
func (d Draft) Markdown() string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", d.Name)
	fmt.Fprintf(&b, "description: %s\n", strings.TrimSpace(d.Description))
	if g := d.GeneratedFrom; g != nil {
		// The provenance block is the design document's contract (§4.1).
		// The harness's frontmatter parser reads flat fields only, so these
		// nested fields make the file unloadable as a skill until a human
		// flattens or drops them; the draft notes say so.
		b.WriteString("generated_from:\n")
		fmt.Fprintf(&b, "  pack: %s\n", yamlScalar(g.Pack))
		fmt.Fprintf(&b, "  task: %s\n", yamlScalar(g.Task))
		fmt.Fprintf(&b, "  run_id: %s\n", yamlScalar(g.RunID))
		fmt.Fprintf(&b, "  report: %s\n", yamlScalar(g.Report))
		fmt.Fprintf(&b, "  generated_at: %q\n", g.GeneratedAt.UTC().Format(time.RFC3339))
		if len(d.TargetTasks) == 0 {
			b.WriteString("target_tasks: []\n")
		} else {
			b.WriteString("target_tasks:\n")
			for _, task := range d.TargetTasks {
				fmt.Fprintf(&b, "  - %s\n", yamlScalar(task))
			}
		}
	}
	b.WriteString("---\n")
	fmt.Fprintf(&b, "# %s\n\n", d.Title)
	fmt.Fprintf(&b, "> Drafted from a run trace (%d records) on %s. Review it before installing:\n"+
		"> this file repeats what the run did, not what it should do.\n\n",
		d.Records, d.DraftedAt.Format("2006-01-02"))

	b.WriteString("## When to use\n\n")
	if d.Prompt != "" {
		fmt.Fprintf(&b, "%s\n\n", d.Prompt)
	} else {
		b.WriteString("TODO: describe the situation this procedure applies to.\n\n")
	}

	b.WriteString("## Steps\n\n")
	for index, step := range d.Steps {
		fmt.Fprintf(&b, "%d. %s\n", index+1, step)
	}
	b.WriteString("\n")

	if len(d.Checks) > 0 {
		b.WriteString("## Verification\n\n")
		b.WriteString("These commands finished successfully in the source run:\n\n")
		for _, check := range d.Checks {
			fmt.Fprintf(&b, "- `%s`\n", check)
		}
		b.WriteString("\n")
	}

	if len(d.Notes) > 0 {
		b.WriteString("## Draft notes\n\n")
		for _, note := range d.Notes {
			fmt.Fprintf(&b, "- %s\n", note)
		}
	}
	return b.String()
}

// describeTool turns one tool call into a step line.
func describeTool(tool string, arguments json.RawMessage) string {
	if command := commandOf(arguments); command != "" {
		return fmt.Sprintf("`%s`: `%s`", tool, clip(command, 120))
	}
	if path := stringArgument(arguments, "path"); path != "" {
		return fmt.Sprintf("`%s` `%s`", tool, clip(path, 120))
	}
	if query := firstStringArgument(arguments, "pattern", "query", "url", "name"); query != "" {
		return fmt.Sprintf("`%s` %q", tool, clip(query, 120))
	}
	return fmt.Sprintf("`%s`", tool)
}

// commandOf reads a command or argv from the arguments.
func commandOf(arguments json.RawMessage) string {
	if len(arguments) == 0 {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return ""
	}
	if command, ok := fields["command"].(string); ok {
		return strings.TrimSpace(command)
	}
	if argv, ok := fields["argv"].([]any); ok {
		parts := make([]string, 0, len(argv))
		for _, item := range argv {
			if text, ok := item.(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// stringArgument reads one string field.
func stringArgument(arguments json.RawMessage, name string) string {
	if len(arguments) == 0 {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return ""
	}
	value, _ := fields[name].(string)
	return strings.TrimSpace(value)
}

// firstStringArgument returns the first non-empty string field.
func firstStringArgument(arguments json.RawMessage, names ...string) string {
	for _, name := range names {
		if value := stringArgument(arguments, name); value != "" {
			return value
		}
	}
	return ""
}

// titleFromPrompt builds a heading from the request.
func titleFromPrompt(prompt string) string {
	line := prompt
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	line = strings.TrimSpace(line)
	line = strings.TrimSuffix(line, ".")
	if len(line) > 60 {
		line = strings.TrimSpace(line[:60])
	}
	if line == "" {
		return ""
	}
	return strings.ToUpper(line[:1]) + line[1:]
}

// describeFromPrompt builds a routing description from the request.
func describeFromPrompt(prompt string) string {
	line := strings.TrimSpace(prompt)
	if line == "" {
		return ""
	}
	line = strings.Join(strings.Fields(line), " ")
	return "Use when: " + clip(line, 160)
}

// Slug turns a title into a skill name.
var slugDrop = regexp.MustCompile(`[^a-z0-9]+`)

func Slug(title string) string {
	lower := strings.ToLower(strings.TrimSpace(title))
	lower = slugDrop.ReplaceAllString(lower, "-")
	lower = strings.Trim(lower, "-")
	if lower == "" {
		return "drafted-skill"
	}
	if len(lower) > 48 {
		lower = strings.Trim(lower[:48], "-")
	}
	if lower == "" {
		return "drafted-skill"
	}
	if lower[0] < 'a' || lower[0] > 'z' {
		lower = "skill-" + lower
	}
	return lower
}

// clip shortens text and marks the cut.
func clip(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// yamlSafe is the shape of a scalar that needs no quoting: a plain value in
// the frontmatter would otherwise be read as a mapping or a sequence.
var yamlSafe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// yamlScalar quotes a value only when a plain scalar would be ambiguous.
//
// The harness's frontmatter reader cuts a line at its first colon, so a
// quoted value is the safe form for anything with punctuation, a leading
// dash or a leading quote.
func yamlScalar(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return `""`
	}
	if yamlSafe.MatchString(value) {
		return value
	}
	return fmt.Sprintf("%q", value)
}

// containsString reports membership.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
