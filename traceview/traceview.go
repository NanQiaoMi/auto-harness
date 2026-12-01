// Package traceview renders a JSONL event stream as one self-contained HTML
// page.
//
// The `--mode json` stream and the serve event stream are the record of what a
// run did: request, tool call, compaction, settle. Reading them as raw JSONL
// works until something goes wrong and the question is "what happened between
// these two lines". This renderer answers that with a timeline, a type filter
// and the raw record one click away, in a file that opens without a server,
// without a build step and without network access.
package traceview

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"sort"
	"strings"
)

// Record is one parsed event.
type Record struct {
	// Index is the position in the stream, from zero.
	Index int `json:"index"`
	// Type is the record's type field (the harness's event name).
	Type string `json:"type"`
	// At is the timestamp when the record carries one.
	At string `json:"at,omitempty"`
	// Summary is a one-line description built from the record's own fields.
	Summary string `json:"summary,omitempty"`
	// Raw is the original JSON.
	Raw json.RawMessage `json:"raw"`
}

// Options configures the page.
type Options struct {
	// Title is shown in the header and the document title.
	Title string
	// Source names the file the records came from.
	Source string
}

// Parse reads a JSONL stream into records.
//
// A line that is not valid JSON is kept as a record of type "unparsed": a
// trace viewer that silently drops the one broken line is useless exactly when
// it is needed.
func Parse(reader io.Reader) ([]Record, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var records []Record
	index := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		record := Record{Index: index, Raw: json.RawMessage(line)}
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			record.Type = "unparsed"
			record.Summary = truncate(line, 200)
		} else {
			record.Type = stringField(fields, "type")
			if record.Type == "" {
				record.Type = "unknown"
			}
			record.At = firstString(fields, "timestamp", "at", "time")
			record.Summary = summarise(record.Type, fields)
		}
		records = append(records, record)
		index++
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("traceview: %w", err)
	}
	return records, nil
}

// Render builds the page.
func Render(w io.Writer, records []Record, opts Options) error {
	title := opts.Title
	if strings.TrimSpace(title) == "" {
		title = "harness trace"
	}
	payload, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("traceview: %w", err)
	}
	counts := map[string]int{}
	for _, record := range records {
		counts[record.Type]++
	}
	types := make([]string, 0, len(counts))
	for name := range counts {
		types = append(types, name)
	}
	sort.Slice(types, func(i, j int) bool {
		if counts[types[i]] != counts[types[j]] {
			return counts[types[i]] > counts[types[j]]
		}
		return types[i] < types[j]
	})

	var chips strings.Builder
	fmt.Fprintf(&chips, `<button class="chip active" data-type="">all <span>%d</span></button>`, len(records))
	for _, name := range types {
		fmt.Fprintf(&chips, `<button class="chip" data-type="%s">%s <span>%d</span></button>`,
			html.EscapeString(name), html.EscapeString(name), counts[name])
	}

	page := `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + html.EscapeString(title) + `</title>
<style>
  :root { color-scheme: light dark; --line: #8884; --accent: #2b6cb0; }
  body { font: 13px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; margin: 0; padding: 16px 20px; }
  h1 { font: 600 16px/1.3 ui-sans-serif, system-ui, sans-serif; margin: 0 0 2px; }
  .meta { opacity: .65; margin-bottom: 12px; }
  .chips { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 10px; }
  .chip { font: inherit; padding: 3px 9px; border: 1px solid var(--line); border-radius: 999px; background: transparent; color: inherit; cursor: pointer; }
  .chip.active { border-color: var(--accent); color: var(--accent); }
  .chip span { opacity: .55; }
  input[type=search] { font: inherit; padding: 5px 8px; border: 1px solid var(--line); border-radius: 6px; width: 320px; max-width: 100%; background: canvas; color: inherit; margin-bottom: 10px; }
  .row { display: grid; grid-template-columns: 64px 88px 1fr; gap: 10px; padding: 3px 0; border-bottom: 1px solid var(--line); align-items: baseline; }
  .row:hover { background: #8881; }
  .idx { opacity: .45; }
  .type { color: var(--accent); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .summary { white-space: pre-wrap; word-break: break-word; }
  .detail { grid-column: 1 / -1; margin: 6px 0 10px; padding: 8px 10px; border: 1px solid var(--line); border-radius: 6px; overflow: auto; max-height: 420px; }
  .detail pre { margin: 0; white-space: pre-wrap; word-break: break-word; }
  .count { opacity: .6; margin-left: 8px; }
  .empty { opacity: .6; padding: 20px 0; }
</style>
</head>
<body>
<h1>` + html.EscapeString(title) + `</h1>
<div class="meta">` + html.EscapeString(opts.Source) + ` · <span id="shown">0</span> of ` + fmt.Sprint(len(records)) + ` records</div>
<div class="chips">` + chips.String() + `</div>
<input type="search" id="filter" placeholder="filter by text…">
<div id="rows"></div>
<script type="application/json" id="records">` + string(payload) + `</script>
<script>
'use strict';
const records = JSON.parse(document.getElementById('records').textContent);
const rows = document.getElementById('rows');
const shown = document.getElementById('shown');
const filter = document.getElementById('filter');
let typeFilter = '';
let text = '';

function render() {
  rows.textContent = '';
  let count = 0;
  for (const record of records) {
    if (typeFilter && record.type !== typeFilter) continue;
    const haystack = (record.summary || '') + ' ' + (record.type || '') + ' ' + (record.raw || '');
    if (text && haystack.toLowerCase().indexOf(text) < 0) continue;
    count++;
    const row = document.createElement('div');
    row.className = 'row';
    const idx = document.createElement('div'); idx.className = 'idx'; idx.textContent = record.index;
    const type = document.createElement('div'); type.className = 'type'; type.textContent = record.type; type.title = record.type;
    const summary = document.createElement('div'); summary.className = 'summary';
    summary.textContent = (record.at ? record.at + '  ' : '') + (record.summary || '');
    row.append(idx, type, summary);
    const detail = document.createElement('div');
    detail.className = 'detail';
    detail.style.display = 'none';
    const pre = document.createElement('pre');
    try { pre.textContent = JSON.stringify(JSON.parse(record.raw), null, 2); } catch (err) { pre.textContent = record.raw; }
    detail.append(pre);
    row.onclick = () => { detail.style.display = detail.style.display === 'none' ? 'block' : 'none'; };
    rows.append(row, detail);
  }
  shown.textContent = count;
  if (count === 0) {
    const empty = document.createElement('div');
    empty.className = 'empty';
    empty.textContent = records.length === 0 ? 'this trace has no records' : 'nothing matches the filter';
    rows.append(empty);
  }
}

document.querySelectorAll('.chip').forEach((chip) => {
  chip.onclick = () => {
    document.querySelectorAll('.chip').forEach((other) => other.classList.remove('active'));
    chip.classList.add('active');
    typeFilter = chip.dataset.type || '';
    render();
  };
});
filter.oninput = () => { text = filter.value.trim().toLowerCase(); render(); };
render();
</script>
</body>
</html>
`
	_, err = io.WriteString(w, page)
	return err
}

// RenderBytes is Render into a byte slice.
func RenderBytes(records []Record, opts Options) ([]byte, error) {
	var builder strings.Builder
	if err := Render(&builder, records, opts); err != nil {
		return nil, err
	}
	return []byte(builder.String()), nil
}

// summarise builds a one-line description from the record's own fields.
func summarise(recordType string, fields map[string]any) string {
	switch recordType {
	case "session":
		return "session " + stringField(fields, "id") + " cwd=" + stringField(fields, "cwd")
	case "agent_start":
		return "run started"
	case "agent_end", "agent_settled":
		if aborted, ok := fields["aborted"].(bool); ok && aborted {
			return "run settled (aborted)"
		}
		return "run settled"
	case "tool_execution_start", "tool_execution_end", "tool_call", "tool_result":
		name := firstString(fields, "tool", "name")
		if result, ok := fields["result"].(map[string]any); ok {
			if isError, _ := result["is_error"].(bool); isError {
				name += " (error)"
			}
		}
		return strings.TrimSpace(name)
	case "message_update":
		if delta, ok := fields["delta"].(string); ok {
			return truncate(delta, 160)
		}
		return "message update"
	case "message_end":
		if message, ok := fields["message"].(map[string]any); ok {
			if text, ok := message["text"].(string); ok {
				return truncate(text, 160)
			}
		}
		return "message end"
	case "compaction":
		return "context compacted"
	case "verification":
		return firstString(fields, "status", "name")
	case "todo_update":
		return "plan updated"
	}
	if reason := stringField(fields, "reason"); reason != "" {
		return reason
	}
	return ""
}

// stringField reads a string field.
func stringField(fields map[string]any, name string) string {
	value, _ := fields[name].(string)
	return value
}

// firstString returns the first non-empty string field.
func firstString(fields map[string]any, names ...string) string {
	for _, name := range names {
		if value := stringField(fields, name); value != "" {
			return value
		}
	}
	return ""
}

// truncate shortens a string for one line.
func truncate(text string, limit int) string {
	text = strings.ReplaceAll(text, "\n", " ⏎ ")
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
