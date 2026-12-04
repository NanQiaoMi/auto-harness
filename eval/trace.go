package eval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NanQiaoMi/auto-harness/skilldraft"
)

// TraceMode says which runs keep their event stream on disk.
type TraceMode string

const (
	// TraceFailed keeps the streams of failed runs: the ones a skill draft
	// is written from. It is the default.
	TraceFailed TraceMode = "failed"
	// TraceAll keeps every run's stream.
	TraceAll TraceMode = "all"
	// TraceNone keeps none.
	TraceNone TraceMode = "none"
)

// ParseTraceMode reads a -traces value. Empty means TraceFailed.
func ParseTraceMode(value string) (TraceMode, error) {
	switch mode := TraceMode(strings.ToLower(strings.TrimSpace(value))); mode {
	case "":
		return TraceFailed, nil
	case TraceFailed, TraceAll, TraceNone:
		return mode, nil
	default:
		return "", fmt.Errorf("eval: -traces must be failed, all or none, not %q", value)
	}
}

// traceWriter keeps run event streams beside a report.
//
// The stream is the child's `--mode json` stdout, which the runner already
// holds in memory to compute the run's statistics. Keeping it costs one file
// per kept run; without it a failed run leaves nothing a person, or
// `harness skill draft --from-report`, can read afterwards.
type traceWriter struct {
	mode TraceMode
	dir  string
	base string
	// redactor scrubs credentials before a stream reaches the disk: a
	// stream records prompts, model output and tool output, any of which
	// can carry a key.
	redactor *skilldraft.Redactor
}

// newTraceWriter returns nil when no stream is kept.
func newTraceWriter(opts Options) (*traceWriter, error) {
	mode, err := ParseTraceMode(string(opts.TraceMode))
	if err != nil {
		return nil, err
	}
	if mode == TraceNone {
		return nil, nil
	}
	dir, base := opts.TraceDir, opts.TraceBase
	if report := strings.TrimSpace(opts.ReportPath); report != "" {
		reportDir := filepath.Dir(report)
		if base == "" {
			base = reportDir
		}
		if dir == "" {
			dir = filepath.Join(reportDir, "traces")
		}
	}
	if dir == "" {
		return nil, nil
	}
	return &traceWriter{
		mode:     mode,
		dir:      dir,
		base:     base,
		redactor: skilldraft.NewRedactorFromEnv(mergeEnv(os.Environ(), opts.Env)),
	}, nil
}

// keepTrace writes the run's stream when the mode asks for it and records
// where. A write failure is reported on the run but does not change its
// outcome: the run passed or failed on its own merits.
func (r *runner) keepTrace(result *RunResult, stream []byte) {
	writer := r.traces
	if writer == nil || result.RunID == "" || len(bytes.TrimSpace(stream)) == 0 {
		return
	}
	if writer.mode == TraceFailed && result.Success {
		return
	}
	path, err := writer.write(result.RunID, stream)
	if err != nil {
		result.Error = joinError(result.Error, "keep trace: "+err.Error())
		return
	}
	result.TracePath = path
}

// write stores one redacted stream and returns the path to record.
func (w *traceWriter) write(runID string, stream []byte) (string, error) {
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(w.dir, runID+".jsonl")
	if err := os.WriteFile(path, redactStream(stream, w.redactor), 0o600); err != nil {
		return "", err
	}
	if w.base != "" {
		if rel, err := filepath.Rel(w.base, path); err == nil {
			return filepath.ToSlash(rel), nil
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs, nil
	}
	return path, nil
}

// redactStream scrubs credentials line by line without breaking the JSON.
//
// The redactor works on text, and one of its rules ("password=..." keeps the
// name and replaces up to the next blank) would swallow the closing quote and
// whatever follows it on a JSON line. So a line that needs scrubbing is decoded
// and only its string values are scrubbed; a line that is not JSON is scrubbed
// as text. Lines with nothing to scrub are kept byte for byte.
func redactStream(stream []byte, redactor *skilldraft.Redactor) []byte {
	lines := bytes.SplitAfter(stream, []byte("\n"))
	var out bytes.Buffer
	out.Grow(len(stream))
	for _, raw := range lines {
		if len(raw) == 0 {
			continue
		}
		body := bytes.TrimRight(raw, "\r\n")
		ending := raw[len(body):]
		text := string(body)
		if _, count := redactor.Scrub(text); count == 0 {
			out.Write(raw)
			continue
		}
		out.WriteString(redactJSONLine(text, redactor))
		out.Write(ending)
	}
	return out.Bytes()
}

// redactJSONLine scrubs the string values of one JSON line, or the line as
// text when it does not decode.
func redactJSONLine(line string, redactor *skilldraft.Redactor) string {
	decoder := json.NewDecoder(strings.NewReader(line))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.More() {
		scrubbed, _ := redactor.Scrub(line)
		return scrubbed
	}
	encoded, err := json.Marshal(scrubValue(value, redactor))
	if err != nil {
		scrubbed, _ := redactor.Scrub(line)
		return scrubbed
	}
	return string(encoded)
}

// scrubValue walks a decoded JSON value and scrubs every string in it,
// object keys included.
func scrubValue(value any, redactor *skilldraft.Redactor) any {
	switch typed := value.(type) {
	case string:
		scrubbed, _ := redactor.Scrub(typed)
		return scrubbed
	case []any:
		for index, item := range typed {
			typed[index] = scrubValue(item, redactor)
		}
		return typed
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			scrubbedKey, _ := redactor.Scrub(key)
			out[scrubbedKey] = scrubValue(item, redactor)
		}
		return out
	default:
		return value
	}
}
