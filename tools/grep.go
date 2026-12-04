package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/executor"
)

const (
	defaultGrepMatches = 100
	maxGrepMatches     = 500
	maxGrepContext     = 10
	grepMaxFileBytes   = 4 << 20
	grepLineColumns    = 400
)

// grepIgnoreDirs are directories a Go fallback never descends into.
var grepIgnoreDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true,
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	"bin": true, "obj": true, "target": true, "coverage": true,
	".venv": true, "venv": true, "__pycache__": true, ".tox": true,
	".mypy_cache": true, ".pytest_cache": true, ".next": true, ".nuxt": true,
	".harness": true,
}

// NewGrepTool returns the text-search tool.
func NewGrepTool(ex executor.Executor, root string) *Tool {
	return newGrepTool(ex, root, "")
}

// newGrepTool builds the tool. backend is empty for automatic
// selection; tests force "go", "rg" or "grep".
func newGrepTool(ex executor.Executor, root, backend string) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	g := &grepRunner{ex: ex, root: root, backend: backend}
	return &Tool{
		Name:          "grep",
		Label:         "Search",
		Description:   "Search file contents with a regular expression. Uses ripgrep when available, then grep, and a built-in walker otherwise. Returns path:line:text with optional context lines.",
		PromptSnippet: "grep: search file contents by pattern",
		PromptGuidelines: []string{
			"Use grep instead of bash grep: results are bounded and paths are safe.",
			"Narrow the search with path or glob when a repository is large.",
			"Use it to find a definition, a call site or every place a name appears.",
		},
		ReadOnly: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regular expression (Go/RE2 syntax)",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to search (default: the workspace)",
				},
				"glob": map[string]any{
					"type":        "string",
					"description": "Only search files matching this glob, such as *.go",
				},
				"context": map[string]any{
					"type":        "integer",
					"description": "Context lines before and after a match (default 0, max 10)",
				},
				"max_matches": map[string]any{
					"type":        "integer",
					"description": "Maximum matching lines (default 100, max 500)",
				},
				"ignore_case": map[string]any{
					"type":        "boolean",
					"description": "Match case-insensitively",
				},
			},
			"required": []string{"pattern"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Pattern    string `json:"pattern"`
				Path       string `json:"path"`
				Glob       string `json:"glob"`
				Context    int    `json:"context"`
				MaxMatches int    `json:"max_matches"`
				IgnoreCase bool   `json:"ignore_case"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			pattern := strings.TrimSpace(params.Pattern)
			if pattern == "" {
				return Result{Content: "grep: pattern is required", IsError: true}, nil
			}
			contextLines := params.Context
			if contextLines < 0 {
				contextLines = 0
			}
			if contextLines > maxGrepContext {
				contextLines = maxGrepContext
			}
			limit := params.MaxMatches
			if limit <= 0 {
				limit = defaultGrepMatches
			}
			if limit > maxGrepMatches {
				limit = maxGrepMatches
			}
			query := pattern
			if params.IgnoreCase {
				query = "(?i)" + query
			}
			if _, err := regexp.Compile(query); err != nil {
				return Result{Content: "grep: invalid pattern: " + err.Error(), IsError: true}, nil
			}

			target := g.workspace()
			if strings.TrimSpace(params.Path) != "" {
				resolved, err := resolveToolPath(root, params.Path, ex)
				if err != nil {
					return Result{Content: err.Error(), IsError: true}, nil
				}
				target = resolved
			}
			lines, truncated, err := g.search(ctx, query, target, strings.TrimSpace(params.Glob), contextLines, limit)
			if err != nil {
				return Result{Content: "grep: " + err.Error(), IsError: true}, nil
			}
			if len(lines) == 0 {
				return Result{Content: fmt.Sprintf("No matches for %q.", pattern)}, nil
			}
			content := formatGrepLines(lines)
			if truncated {
				content += fmt.Sprintf("\n(more than %d matches; narrow the search or raise max_matches)\n", limit)
			}
			return Result{Content: truncate(content)}, nil
		},
	}
}

type grepRunner struct {
	ex      executor.Executor
	root    string
	backend string

	once sync.Once
	kind string
}

func (g *grepRunner) workspace() string {
	if ws := g.ex.Workspace(); ws != "" {
		return ws
	}
	if g.root != "" {
		return g.root
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// detect picks the backend once. A forced backend skips probing.
func (g *grepRunner) detect(ctx context.Context) string {
	if g.backend != "" {
		return g.backend
	}
	g.once.Do(func() {
		runner, ok := g.ex.(executor.ArgvRunner)
		if !ok {
			if !executor.IsRemote(g.ex) {
				g.kind = "go"
			}
			return
		}
		if res, err := runner.RunArgv(ctx, []string{"rg", "--version"}, g.workspace()); err == nil && res.ExitCode == 0 {
			g.kind = "rg"
			return
		}
		if !executor.IsRemote(g.ex) {
			// The built-in walker understands globs and binary files
			// better than a fallback grep, and needs no second process.
			g.kind = "go"
			return
		}
		// Every practical image ships grep (busybox included), and a
		// version probe is unreliable across GNU/BSD/busybox. Let a
		// missing binary surface as a clear exec error instead.
		g.kind = "grep"
	})
	return g.kind
}

func (g *grepRunner) search(ctx context.Context, pattern, target, glob string, contextLines, limit int) ([]grepLine, bool, error) {
	runner, ok := g.ex.(executor.ArgvRunner)
	switch g.detect(ctx) {
	case "rg":
		if !ok {
			return nil, false, fmt.Errorf("ripgrep is not available")
		}
		return g.runRipgrep(ctx, runner, pattern, target, glob, contextLines, limit)
	case "grep":
		if !ok {
			return nil, false, fmt.Errorf("grep is not available")
		}
		return g.runGrep(ctx, runner, pattern, target, glob, contextLines, limit)
	case "go":
		return g.walk(ctx, pattern, target, glob, contextLines, limit)
	default:
		return nil, false, fmt.Errorf("neither ripgrep nor grep is available in the executor; install ripgrep for content search")
	}
}

// targetArg runs the program from the workspace when the target is
// inside it, so results carry short relative paths.
func (g *grepRunner) targetArg(target string) (workdir, arg string) {
	ws := g.workspace()
	if ws == "" {
		return "", target
	}
	if executor.IsRemote(g.ex) {
		// The program runs on a POSIX remote: a host-flavored relative
		// path would carry backslashes on Windows.
		root, clean := executor.CleanRemotePath(ws), executor.CleanRemotePath(target)
		if rel, ok := executor.RemoteRel(root, clean); ok {
			return root, rel
		}
		return root, clean
	}
	rel, err := filepath.Rel(ws, target)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ws, rel
	}
	return ws, target
}

type rgText struct {
	Text string `json:"text"`
}

type rgEvent struct {
	Type string `json:"type"`
	Data struct {
		Path       rgText `json:"path"`
		Lines      rgText `json:"lines"`
		LineNumber int    `json:"line_number"`
	} `json:"data"`
}

func (g *grepRunner) runRipgrep(ctx context.Context, runner executor.ArgvRunner, pattern, target, glob string, contextLines, limit int) ([]grepLine, bool, error) {
	workdir, arg := g.targetArg(target)
	argv := []string{"rg", "--json", "--no-config", "--max-filesize", "4M"}
	if contextLines > 0 {
		argv = append(argv, "-C", fmt.Sprint(contextLines))
	}
	if glob != "" {
		argv = append(argv, "--glob", glob)
	}
	argv = append(argv, "--", pattern, arg)
	res, err := runner.RunArgv(ctx, argv, workdir)
	if err != nil {
		return nil, false, err
	}
	switch res.ExitCode {
	case 0, 1:
	case 2:
		return nil, false, fmt.Errorf("ripgrep: %s", strings.TrimSpace(res.Output))
	default:
		return nil, false, fmt.Errorf("ripgrep exited with code %d: %s", res.ExitCode, strings.TrimSpace(res.Output))
	}
	if res.ExitCode == 1 {
		return nil, false, nil
	}
	var lines []grepLine
	matches := 0
	truncated := false
	for _, raw := range strings.Split(res.Output, "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var event rgEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			continue
		}
		if event.Type != "match" && event.Type != "context" {
			continue
		}
		isMatch := event.Type == "match"
		if isMatch {
			if matches >= limit {
				truncated = true
				break
			}
			matches++
		}
		lines = append(lines, grepLine{
			path:  event.Data.Path.Text,
			line:  event.Data.LineNumber,
			text:  strings.TrimRight(event.Data.Lines.Text, "\r\n"),
			match: isMatch,
		})
	}
	return lines, truncated, nil
}

// runGrep parses the text format of grep -r -n. It exists for a
// container without ripgrep; paths with a colon are rare and at worst
// split at the first plausible line number.
func (g *grepRunner) runGrep(ctx context.Context, runner executor.ArgvRunner, pattern, target, glob string, contextLines, limit int) ([]grepLine, bool, error) {
	workdir, arg := g.targetArg(target)
	argv := []string{"grep", "-r", "-n", "-E", "-C", fmt.Sprint(contextLines)}
	if glob != "" {
		argv = append(argv, "--include", glob)
	}
	argv = append(argv, "-e", pattern, "--", arg)
	res, err := runner.RunArgv(ctx, argv, workdir)
	if err != nil {
		return nil, false, err
	}
	switch res.ExitCode {
	case 0, 1:
	case 2:
		return nil, false, fmt.Errorf("grep: %s", strings.TrimSpace(res.Output))
	default:
		return nil, false, fmt.Errorf("grep exited with code %d: %s", res.ExitCode, strings.TrimSpace(res.Output))
	}
	if res.ExitCode == 1 {
		return nil, false, nil
	}
	var lines []grepLine
	matches := 0
	truncated := false
	for _, raw := range strings.Split(res.Output, "\n") {
		if raw == "" || raw == "--" {
			continue
		}
		path, line, text, isMatch, ok := parseGrepLine(raw)
		if !ok {
			continue
		}
		if isMatch {
			if matches >= limit {
				truncated = true
				break
			}
			matches++
		}
		lines = append(lines, grepLine{path: path, line: line, text: text, match: isMatch})
	}
	return lines, truncated, nil
}

// parseGrepLine splits "path:line:text" or "path-line-text". It scans
// for the first separator followed by digits and the same separator
// again, which a path with a colon rarely imitates.
func parseGrepLine(raw string) (path string, line int, text string, match, ok bool) {
	for i := 1; i < len(raw); i++ {
		ch := raw[i]
		if ch != ':' && ch != '-' {
			continue
		}
		j := i + 1
		for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
			j++
		}
		if j == i+1 || j >= len(raw) || raw[j] != ch {
			continue
		}
		n, err := strconv.Atoi(raw[i+1 : j])
		if err != nil {
			continue
		}
		return raw[:i], n, raw[j+1:], ch == ':', true
	}
	return "", 0, "", false, false
}

type grepLine struct {
	path  string
	line  int
	text  string
	match bool
}

// formatGrepLines renders results grouped by file, with -- between
// non-adjacent blocks. Match lines use "path:line:text", context lines
// "path-line-text", the same shape as grep and ripgrep.
func formatGrepLines(lines []grepLine) string {
	var b strings.Builder
	lastPath := ""
	lastLine := 0
	for _, l := range lines {
		if lastPath != "" {
			if l.path != lastPath {
				b.WriteString("--\n")
			} else if l.line > lastLine+1 {
				b.WriteString("--\n")
			}
		}
		sep := "-"
		if l.match {
			sep = ":"
		}
		fmt.Fprintf(&b, "%s%s%d%s%s\n", l.path, sep, l.line, sep, clipGrepLine(l.text))
		lastPath = l.path
		lastLine = l.line
	}
	return b.String()
}

func clipGrepLine(text string) string {
	runes := []rune(text)
	if len(runes) > grepLineColumns {
		return string(runes[:grepLineColumns]) + "…"
	}
	return text
}

// walk is the dependency-free fallback: it reads files under the target
// itself. The executor interface has no directory listing, so it is
// only used when the files live on this host.
func (g *grepRunner) walk(ctx context.Context, pattern, target, glob string, contextLines, limit int) ([]grepLine, bool, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, false, fmt.Errorf("invalid pattern: %w", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, false, err
	}
	var files []string
	if !info.IsDir() {
		files = []string{target}
	} else {
		err = filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != target && grepIgnoreDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.Size() > grepMaxFileBytes {
				return nil
			}
			if glob != "" && !matchGlob(glob, target, path) {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if err != nil {
			return nil, false, err
		}
	}

	ws := g.workspace()
	var out []grepLine
	matches := 0
	truncated := false
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		data, err := os.ReadFile(path)
		if err != nil || isBinaryData(data) {
			continue
		}
		display := displayPath(ws, path)
		fileLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		var hitBlob []grepLine
		fileMatches := 0
		for i, text := range fileLines {
			if !re.MatchString(text) {
				continue
			}
			if matches+fileMatches+1 > limit {
				truncated = true
				break
			}
			fileMatches++
			hitBlob = append(hitBlob, grepLine{path: display, line: i + 1, text: text, match: true})
		}
		if fileMatches > 0 && contextLines > 0 {
			hitBlob = withContext(display, fileLines, hitBlob, contextLines)
		}
		matches += fileMatches
		out = append(out, hitBlob...)
		if truncated {
			break
		}
	}
	return out, truncated, nil
}

// withContext expands each match to a window of context lines and
// merges windows that touch. Matches far apart keep a gap, which the
// formatter renders as "--" instead of dragging every line between them
// into the result.
func withContext(path string, fileLines []string, matched []grepLine, contextLines int) []grepLine {
	seen := map[int]bool{}
	for _, m := range matched {
		seen[m.line] = true
	}
	type span struct{ start, end int }
	var spans []span
	for _, m := range matched {
		start := m.line - contextLines
		if start < 1 {
			start = 1
		}
		end := m.line + contextLines
		if end > len(fileLines) {
			end = len(fileLines)
		}
		if n := len(spans); n > 0 && start <= spans[n-1].end+1 {
			if end > spans[n-1].end {
				spans[n-1].end = end
			}
			continue
		}
		spans = append(spans, span{start: start, end: end})
	}
	var out []grepLine
	for _, s := range spans {
		for line := s.start; line <= s.end; line++ {
			out = append(out, grepLine{
				path:  path,
				line:  line,
				text:  fileLines[line-1],
				match: seen[line],
			})
		}
	}
	return out
}

func displayPath(ws, path string) string {
	if ws == "" {
		return path
	}
	rel, err := filepath.Rel(ws, path)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	return path
}

func matchGlob(glob, root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	rel = filepath.ToSlash(rel)
	pattern := filepath.ToSlash(glob)
	if strings.Contains(pattern, "/") {
		ok, err := filepath.Match(pattern, rel)
		return err == nil && ok
	}
	ok, err := filepath.Match(pattern, filepath.Base(path))
	return err == nil && ok
}

func isBinaryData(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	return bytes.IndexByte(sample, 0) >= 0
}
