package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/textutil"
)

const (
	defaultRepoMapTokens  = 4000
	minRepoMapTokens      = 500
	maxRepoMapTokens      = 20000
	maxRepoMapFiles       = 2000
	maxRepoMapScanFiles   = 400
	maxRepoSymbolsPerFile = 20
	repoMapCtagsBatch     = 40
	repoMapFileBytes      = 1 << 20
)

// repoMapExtensions keeps the map to files a reader can navigate.
// Names without an extension (Makefile, Dockerfile) are added by
// repoMapBaseNames.
var repoMapExtensions = map[string]bool{
	".go": true, ".py": true, ".pyi": true, ".js": true, ".jsx": true,
	".ts": true, ".tsx": true, ".mjs": true, ".cjs": true, ".vue": true,
	".svelte": true, ".rs": true, ".java": true, ".kt": true, ".kts": true,
	".swift": true, ".c": true, ".h": true, ".cc": true, ".cpp": true,
	".cxx": true, ".hpp": true, ".cs": true, ".rb": true, ".php": true,
	".sh": true, ".bash": true, ".zsh": true, ".lua": true, ".sql": true,
	".md": true, ".markdown": true, ".txt": true, ".json": true,
	".yaml": true, ".yml": true, ".toml": true, ".ini": true, ".cfg": true,
	".gradle": true, ".mk": true, ".proto": true, ".html": true,
	".css": true, ".scss": true, ".xml": true,
}

var repoMapBaseNames = map[string]bool{
	"makefile": true, "dockerfile": true, "readme": true, "license": true,
	"changelog": true, "justfile": true, "go.mod": true, "go.sum": true,
}

// repoMapLang is one language's top-level declaration patterns. The
// first capture group is the symbol name.
type repoMapLang struct {
	name     string
	exts     []string
	globs    []string
	patterns []*regexp.Regexp
}

func repoMapPatterns(exprs ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(exprs))
	for _, expr := range exprs {
		out = append(out, regexp.MustCompile(expr))
	}
	return out
}

var repoMapLangs = []repoMapLang{
	{
		name: "go", exts: []string{".go"}, globs: []string{"*.go"},
		patterns: repoMapPatterns(
			`^func\s+([A-Za-z_]\w*)\s*[\[(]`,
			`^func\s+\([^)]*\)\s*([A-Za-z_]\w*)`,
			`^type\s+([A-Za-z_]\w*)`,
			`^(?:var|const)\s+([A-Za-z_]\w*)`,
		),
	},
	{
		name: "python", exts: []string{".py", ".pyi"}, globs: []string{"*.py", "*.pyi"},
		patterns: repoMapPatterns(
			`^(?:async\s+)?def\s+(\w+)`,
			`^class\s+(\w+)`,
		),
	},
	{
		name: "js", exts: []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".vue", ".svelte"},
		globs: []string{"*.js", "*.jsx", "*.ts", "*.tsx", "*.mjs", "*.cjs", "*.vue", "*.svelte"},
		patterns: repoMapPatterns(
			`^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)`,
			`^(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`,
			`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)`,
			`^(?:export\s+)?(?:interface|type|enum)\s+([A-Za-z_$][\w$]*)`,
		),
	},
	{
		name: "rust", exts: []string{".rs"}, globs: []string{"*.rs"},
		patterns: repoMapPatterns(
			`^(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?fn\s+(\w+)`,
			`^(?:pub(?:\([^)]*\))?\s+)?(?:struct|enum|trait|type|mod)\s+(\w+)`,
		),
	},
	{
		name: "jvm", exts: []string{".java", ".kt", ".kts"}, globs: []string{"*.java", "*.kt", "*.kts"},
		patterns: repoMapPatterns(
			`^\s*(?:public|protected|private|internal)?\s*(?:static\s+)?(?:final\s+)?(?:abstract\s+)?(?:open\s+|sealed\s+|data\s+)?(?:class|interface|enum|record|object)\s+(\w+)`,
			`^\s*(?:public|protected|private|internal)?\s*(?:suspend\s+)?fun\s+(\w+)`,
		),
	},
	{
		name: "swift", exts: []string{".swift"}, globs: []string{"*.swift"},
		patterns: repoMapPatterns(
			`^\s*(?:public\s+|private\s+|internal\s+|open\s+|fileprivate\s+)?(?:final\s+)?(?:class|struct|enum|protocol|extension)\s+(\w+)`,
			`^\s*(?:public\s+|private\s+|internal\s+|open\s+)?func\s+(\w+)`,
		),
	},
	{
		name: "c", exts: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp"},
		globs: []string{"*.c", "*.h", "*.cc", "*.cpp", "*.cxx", "*.hpp"},
		patterns: repoMapPatterns(
			`^[ \t]*(?:typedef\s+)?(?:class|struct|enum(?:\s+class)?|union|namespace)\s+(\w+)`,
		),
	},
	{
		name: "csharp", exts: []string{".cs"}, globs: []string{"*.cs"},
		patterns: repoMapPatterns(
			`^\s*(?:public|internal|private|protected)?\s*(?:static\s+|abstract\s+|sealed\s+|partial\s+)*(?:class|interface|struct|enum|record)\s+(\w+)`,
		),
	},
	{
		name: "ruby", exts: []string{".rb"}, globs: []string{"*.rb"},
		patterns: repoMapPatterns(
			`^\s*(?:class|module)\s+([A-Z]\w*)`,
			`^\s*def\s+(?:self\.)?(\w+[?!]?)`,
		),
	},
	{
		name: "php", exts: []string{".php"}, globs: []string{"*.php"},
		patterns: repoMapPatterns(
			`^\s*(?:abstract\s+|final\s+)?(?:class|interface|trait|enum)\s+(\w+)`,
			`^\s*(?:public|protected|private|static|\s)*function\s+(\w+)`,
		),
	},
	{
		name: "shell", exts: []string{".sh", ".bash", ".zsh"}, globs: []string{"*.sh", "*.bash", "*.zsh"},
		patterns: repoMapPatterns(
			`^\s*function\s+([A-Za-z_]\w*)`,
			`^\s*([A-Za-z_]\w*)\s*\(\s*\)\s*\{?`,
		),
	},
}

// repoMapLangFor returns the language for a path. The extension wins;
// the file name handles scripts such as "configure" that have none.
func repoMapLangFor(path string) *repoMapLang {
	ext := strings.ToLower(filepath.Ext(path))
	for i := range repoMapLangs {
		for _, candidate := range repoMapLangs[i].exts {
			if ext == candidate {
				return &repoMapLangs[i]
			}
		}
	}
	return nil
}

// NewRepoMapTool returns a compact, ranked overview of the repository.
func NewRepoMapTool(ex executor.Executor, root string) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	r := &repoMapRunner{
		ex:    ex,
		root:  root,
		cache: map[string][]string{},
	}
	tool := r.build()
	tool.ResetRetained = r.reset
	return tool
}

type repoMapRunner struct {
	ex   executor.Executor
	root string

	mu    sync.Mutex
	cache map[string][]string

	probeOnce   sync.Once
	haveCtags   bool
	haveRipgrep bool
}

func (r *repoMapRunner) reset() {
	r.mu.Lock()
	clear(r.cache)
	r.mu.Unlock()
}

func (r *repoMapRunner) build() *Tool {
	return &Tool{
		Name:          "repo_map",
		Label:         "Repository Map",
		Description:   "Show a ranked map of the repository: file paths with their top-level symbols (functions, types, classes). Prioritizes entry points and shallow paths and respects a token budget.",
		PromptSnippet: "repo_map: ranked file and symbol overview of the repository",
		PromptGuidelines: []string{
			"Call repo_map first in an unfamiliar repository instead of listing directories one by one.",
			"Use it to find the right files to read; follow up with grep for a specific name.",
			"Use path to focus on one directory, or raise max_tokens when the map is cut short.",
		},
		ReadOnly: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Directory (or file) to map (default: the whole workspace)",
				},
				"max_tokens": map[string]any{
					"type":        "integer",
					"description": "Approximate output budget in tokens (default 4000, max 20000)",
				},
			},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Path      string `json:"path"`
				MaxTokens int    `json:"max_tokens"`
			}
			if len(args) > 0 {
				if err := decodeArgs(args, &params); err != nil {
					return Result{Content: err.Error(), IsError: true}, nil
				}
			}
			budget := params.MaxTokens
			if budget <= 0 {
				budget = defaultRepoMapTokens
			}
			if budget < minRepoMapTokens {
				budget = minRepoMapTokens
			}
			if budget > maxRepoMapTokens {
				budget = maxRepoMapTokens
			}
			target := r.workspace()
			if strings.TrimSpace(params.Path) != "" {
				resolved, err := resolveToolPath(r.root, params.Path, r.ex)
				if err != nil {
					return Result{Content: err.Error(), IsError: true}, nil
				}
				target = resolved
			}
			files, err := r.listFiles(ctx, target)
			if err != nil {
				return Result{Content: "repo_map: " + err.Error(), IsError: true}, nil
			}
			if len(files) == 0 {
				return Result{Content: "repo_map: no source files found under " + params.Path, IsError: true}, nil
			}
			symbols := r.collectSymbols(ctx, files, target)
			return Result{Content: renderRepoMap(files, symbols, budget)}, nil
		},
	}
}

func (r *repoMapRunner) workspace() string {
	if ws := r.ex.Workspace(); ws != "" {
		return ws
	}
	if r.root != "" {
		return r.root
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// listFiles enumerates candidate files under target. Paths are
// workspace-relative and slash-separated. git is preferred because it
// already excludes ignored and generated files; find and a host walk
// cover repositories without git.
func (r *repoMapRunner) listFiles(ctx context.Context, target string) ([]string, error) {
	ws := r.workspace()
	info, err := r.ex.Stat(ctx, target)
	if err != nil {
		return nil, err
	}

	relTarget := ""
	if rel, relErr := filepath.Rel(ws, target); relErr == nil && rel != "." {
		relTarget = filepath.ToSlash(rel)
	}

	var raw []string
	if info.IsDir {
		runner, ok := r.ex.(executor.ArgvRunner)
		listed := false
		if ok {
			if res, runErr := runner.RunArgv(ctx, []string{"git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"}, ws); runErr == nil && res.ExitCode == 0 {
				listed = true
				for _, item := range strings.Split(res.Output, "\x00") {
					if item != "" {
						raw = append(raw, item)
					}
				}
			}
		}
		if !listed {
			if !executor.IsDocker(r.ex) {
				local, walkErr := walkRepoFiles(target)
				if walkErr != nil {
					return nil, walkErr
				}
				for _, item := range local {
					raw = append(raw, path.Join(relTarget, item))
				}
			} else if ok {
				res, runErr := runner.RunArgv(ctx, []string{"find", ".", "-type", "f", "-not", "-path", "./.git/*"}, ws)
				if runErr != nil {
					return nil, runErr
				}
				if res.ExitCode != 0 {
					return nil, fmt.Errorf("find: %s", strings.TrimSpace(res.Output))
				}
				for _, line := range strings.Split(res.Output, "\n") {
					line = strings.TrimSpace(strings.TrimPrefix(line, "./"))
					if line != "" && !strings.HasPrefix(line, "../") {
						raw = append(raw, line)
					}
				}
			} else {
				return nil, fmt.Errorf("no file listing is available in this executor")
			}
		}
	} else {
		raw = []string{relTarget}
	}

	seen := map[string]bool{}
	var files []string
	for _, item := range raw {
		item = filepath.ToSlash(filepath.Clean(item))
		item = strings.TrimPrefix(item, "./")
		if item == "" || strings.HasPrefix(item, "../") || strings.HasPrefix(item, "/") {
			continue
		}
		if relTarget != "" && item != relTarget && !strings.HasPrefix(item, relTarget+"/") {
			continue
		}
		if !includeRepoMapFile(item) || seen[item] {
			continue
		}
		seen[item] = true
		files = append(files, item)
		if len(files) >= maxRepoMapFiles {
			break
		}
	}
	sort.Slice(files, func(i, j int) bool {
		pi, di := repoMapRank(files[i])
		pj, dj := repoMapRank(files[j])
		if pi != pj {
			return pi < pj
		}
		if di != dj {
			return di < dj
		}
		return files[i] < files[j]
	})
	return files, nil
}

func includeRepoMapFile(path string) bool {
	for _, part := range strings.Split(path, "/") {
		if grepIgnoreDirs[part] {
			return false
		}
	}
	base := strings.ToLower(filepath.Base(path))
	if repoMapBaseNames[base] {
		return true
	}
	return repoMapExtensions[strings.ToLower(filepath.Ext(path))]
}

// walkRepoFiles lists a host directory. It runs only when git is not
// available, so a plain source tree still gets a map.
func walkRepoFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && grepIgnoreDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= maxRepoMapFiles {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// repoMapRank orders files so the most useful ones survive the budget:
// manifests and entry points first, then shallow paths, then the rest.
func repoMapRank(path string) (priority, depth int) {
	base := strings.ToLower(filepath.Base(path))
	priority = 2
	switch {
	case base == "readme.md" || base == "readme" || base == "go.mod" ||
		base == "package.json" || base == "pyproject.toml" || base == "cargo.toml" ||
		base == "makefile" || base == "dockerfile" || base == "justfile":
		priority = 0
	case strings.HasPrefix(path, "cmd/") || strings.HasPrefix(path, "src/main/") ||
		base == "main.go" || base == "main.rs" || base == "main.py" ||
		base == "index.ts" || base == "index.js" || base == "app.go" ||
		base == "app.py" || base == "server.go" || base == "server.py":
		priority = 0
	case !strings.Contains(path, "/"):
		priority = 1
	}
	return priority, strings.Count(path, "/")
}

// collectSymbols tries ctags first, then ripgrep, then reading files.
// Every strategy merges into the same per-file symbol lists.
func (r *repoMapRunner) collectSymbols(ctx context.Context, files []string, target string) map[string][]string {
	if symbols, ok := r.fromCtags(ctx, files); ok {
		return capSymbols(symbols)
	}
	if symbols, ok := r.fromRipgrep(ctx, files, target); ok {
		return capSymbols(symbols)
	}
	return capSymbols(r.fromFiles(ctx, files))
}

// ctagsTag is the subset of universal ctags JSON used here.
type ctagsTag struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Line int    `json:"line"`
}

// fromCtags asks universal ctags for declarations. It returns ok=false
// when ctags is missing or a batch fails, which lets the caller try the
// next strategy without stitching together half a map.
func (r *repoMapRunner) fromCtags(ctx context.Context, files []string) (map[string][]string, bool) {
	runner, ok := r.ex.(executor.ArgvRunner)
	if !ok {
		return nil, false
	}
	r.probeOnce.Do(func() {
		if res, err := runner.RunArgv(ctx, []string{"ctags", "--version"}, r.workspace()); err == nil && res.ExitCode == 0 {
			r.haveCtags = true
		}
		if res, err := runner.RunArgv(ctx, []string{"rg", "--version"}, r.workspace()); err == nil && res.ExitCode == 0 {
			r.haveRipgrep = true
		}
	})
	if !r.haveCtags {
		return nil, false
	}
	ws := r.workspace()
	allowed := make(map[string]bool, len(files))
	for _, file := range files {
		allowed[file] = true
	}
	symbols := map[string][]string{}
	for start := 0; start < len(files); start += repoMapCtagsBatch {
		end := start + repoMapCtagsBatch
		if end > len(files) {
			end = len(files)
		}
		argv := []string{"ctags", "-f", "-", "--output-format=json", "--fields=+n"}
		argv = append(argv, files[start:end]...)
		res, err := runner.RunArgv(ctx, argv, ws)
		if err != nil || res.ExitCode != 0 {
			return nil, false
		}
		for _, line := range strings.Split(res.Output, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var tag ctagsTag
			if err := json.Unmarshal([]byte(line), &tag); err != nil {
				continue
			}
			path := normalizeRepoPath(tag.Path)
			if tag.Name == "" || tag.Line <= 0 || !allowed[path] || skipCtagsKind(tag.Kind) {
				continue
			}
			symbols[path] = append(symbols[path], tag.Name)
		}
	}
	return symbols, true
}

func skipCtagsKind(kind string) bool {
	switch strings.ToLower(kind) {
	case "file", "package", "anchor":
		return true
	}
	return false
}

// fromRipgrep extracts declaration lines with one rg call per
// language. It is the efficient fallback inside a container, where
// reading every file would cost one process each.
func (r *repoMapRunner) fromRipgrep(ctx context.Context, files []string, target string) (map[string][]string, bool) {
	runner, ok := r.ex.(executor.ArgvRunner)
	if !ok || !r.haveRipgrep {
		return nil, false
	}
	ws := r.workspace()
	allowed := make(map[string]bool, len(files))
	for _, file := range files {
		allowed[file] = true
	}
	arg := target
	if rel, err := filepath.Rel(ws, target); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		arg = rel
	}
	symbols := map[string][]string{}
	ran := false
	for _, lang := range repoMapLangs {
		argv := []string{"rg", "--no-heading", "--line-number", "--with-filename", "--color", "never", "--max-count", "200"}
		for _, pattern := range lang.patterns {
			argv = append(argv, "-e", pattern.String())
		}
		for _, glob := range lang.globs {
			argv = append(argv, "--glob", glob)
		}
		argv = append(argv, "--", arg)
		res, err := runner.RunArgv(ctx, argv, ws)
		if err != nil || (res.ExitCode != 0 && res.ExitCode != 1) {
			continue
		}
		if res.ExitCode == 1 {
			continue
		}
		ran = true
		for _, raw := range strings.Split(res.Output, "\n") {
			path, _, text, isMatch, parsed := parseGrepLine(raw)
			if !parsed || !isMatch {
				continue
			}
			path = normalizeRepoPath(path)
			if !allowed[path] {
				continue
			}
			if name := repoMapSymbolInLine(lang, text); name != "" {
				symbols[path] = append(symbols[path], name)
			}
		}
	}
	return symbols, ran
}

// fromFiles reads files on the executor side. It is the last resort and
// caps how many files are scanned.
func (r *repoMapRunner) fromFiles(ctx context.Context, files []string) map[string][]string {
	ws := r.workspace()
	allowed := make(map[string]bool, len(files))
	for _, file := range files {
		allowed[file] = true
	}
	symbols := map[string][]string{}
	scanned := 0
	for _, file := range files {
		if scanned >= maxRepoMapScanFiles {
			break
		}
		if err := ctx.Err(); err != nil {
			break
		}
		lang := repoMapLangFor(file)
		if lang == nil {
			continue
		}
		scanned++
		if cached, ok := r.cached(file); ok {
			symbols[file] = cached
			continue
		}
		data, err := r.ex.ReadFile(ctx, filepath.Join(ws, filepath.FromSlash(file)))
		if err != nil || len(data) > repoMapFileBytes || isBinaryData(data) {
			continue
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		var found []string
		for _, line := range strings.Split(text, "\n") {
			if name := repoMapSymbolInLine(*lang, line); name != "" {
				found = append(found, name)
				if len(found) >= maxRepoSymbolsPerFile {
					break
				}
			}
		}
		found = dedupeStrings(found)
		r.storeCached(file, found)
		symbols[file] = found
	}
	return symbols
}

func (r *repoMapRunner) cached(path string) ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	symbols, ok := r.cache[path]
	return symbols, ok
}

func (r *repoMapRunner) storeCached(path string, symbols []string) {
	r.mu.Lock()
	r.cache[path] = symbols
	r.mu.Unlock()
}

// repoMapSymbolInLine returns the first captured declaration name.
func repoMapSymbolInLine(lang repoMapLang, line string) string {
	for _, pattern := range lang.patterns {
		if match := pattern.FindStringSubmatch(line); match != nil && len(match) > 1 && match[1] != "" {
			return match[1]
		}
	}
	return ""
}

func normalizeRepoPath(path string) string {
	path = filepath.ToSlash(strings.TrimSpace(path))
	path = strings.TrimPrefix(path, "./")
	return path
}

func capSymbols(symbols map[string][]string) map[string][]string {
	for path, names := range symbols {
		names = dedupeStrings(names)
		if len(names) > maxRepoSymbolsPerFile {
			names = names[:maxRepoSymbolsPerFile]
		}
		if len(names) == 0 {
			delete(symbols, path)
			continue
		}
		symbols[path] = names
	}
	return symbols
}

func dedupeStrings(items []string) []string {
	if len(items) < 2 {
		return items
	}
	seen := make(map[string]bool, len(items))
	out := items[:0]
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// renderRepoMap prints one line per file, stopped by the token budget.
func renderRepoMap(files []string, symbols map[string][]string, budget int) string {
	total := 0
	for _, names := range symbols {
		total += len(names)
	}
	header := fmt.Sprintf("Repository map: %d files, %d symbols\n", len(files), total)
	var b strings.Builder
	b.WriteString(header)
	used := textutil.EstimateTokens(header)
	shown := 0
	for _, file := range files {
		line := file
		if names := symbols[file]; len(names) > 0 {
			line += ": " + strings.Join(names, ", ")
		}
		cost := textutil.EstimateTokens(line)
		if shown > 0 && used+cost > budget {
			fmt.Fprintf(&b, "... (%d more files omitted by the token budget; narrow with path or raise max_tokens)\n", len(files)-shown)
			break
		}
		b.WriteString(line)
		b.WriteString("\n")
		used += cost
		shown++
	}
	return b.String()
}
