package envprobe

import (
	"context"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// toolSpec describes how to recognise one external binary and how to read
// its version out of the output.
type toolSpec struct {
	name    string
	args    []string
	pattern *regexp.Regexp
	// note explains what the tool unlocks, so a missing one can be
	// reported as a capability loss rather than a bare name.
	note string
}

// toolSpecs is the inventory the harness knows how to use. The list is
// deliberately data: adding a backend to an existing tool needs no code
// change here.
var toolSpecs = []toolSpec{
	{name: "git", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "git tool, checkpoints, worktrees"},
	{name: "rg", args: []string{"--version"}, pattern: regexp.MustCompile(`ripgrep\s+(\d+\.\d+\.\d+)`), note: "fast grep and repo map"},
	{name: "go", args: []string{"version"}, pattern: regexp.MustCompile(`go(\d+\.\d+(?:\.\d+)?)`), note: "Go verification and builds"},
	{name: "node", args: []string{"--version"}, pattern: regexp.MustCompile(`v?(\d+\.\d+\.\d+)`), note: "Node projects"},
	{name: "npm", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "Node package management"},
	{name: "pnpm", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "pnpm projects"},
	{name: "yarn", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "yarn projects"},
	{name: "bun", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "bun projects"},
	{name: "deno", args: []string{"--version"}, pattern: regexp.MustCompile(`deno\s+(\d+\.\d+\.\d+)`), note: "deno projects"},
	{name: "python3", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "Python projects"},
	{name: "pip3", args: []string{"--version"}, pattern: regexp.MustCompile(`pip\s+(\d+\.\d+(?:\.\d+)?)`), note: "Python packages"},
	{name: "uv", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "fast Python environments"},
	{name: "cargo", args: []string{"--version"}, pattern: regexp.MustCompile(`cargo\s+(\S+)`), note: "Rust projects"},
	{name: "rustc", args: []string{"--version"}, pattern: regexp.MustCompile(`rustc\s+(\S+)`), note: "Rust builds"},
	{name: "java", args: []string{"-version"}, pattern: regexp.MustCompile(`version "([^"]+)"`), note: "JVM projects"},
	{name: "mvn", args: []string{"-v"}, pattern: regexp.MustCompile(`Apache Maven\s+(\S+)`), note: "Maven projects"},
	{name: "gradle", args: []string{"--version"}, pattern: regexp.MustCompile(`Gradle\s+(\S+)`), note: "Gradle projects"},
	{name: "dotnet", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: ".NET projects"},
	{name: "swift", args: []string{"--version"}, pattern: regexp.MustCompile(`Swift version\s+(\S+)`), note: "Swift packages"},
	{name: "docker", args: []string{"--version"}, pattern: regexp.MustCompile(`Docker version\s+(\S+?),`), note: "docker executor"},
	{name: "podman", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "podman containers"},
	{name: "kubectl", args: []string{"version", "--client"}, pattern: regexp.MustCompile(`GitVersion:"v?([^"]+)"`), note: "cluster work"},
	{name: "ssh", args: []string{"-V"}, pattern: regexp.MustCompile(`OpenSSH_(\S+?)[,\s]`), note: "ssh executor"},
	{name: "rsync", args: []string{"--version"}, pattern: regexp.MustCompile(`version\s+(\S+)`), note: "remote file sync"},
	{name: "jq", args: []string{"--version"}, pattern: regexp.MustCompile(`jq-(\S+)`), note: "JSON processing"},
	{name: "curl", args: []string{"--version"}, pattern: regexp.MustCompile(`curl\s+(\S+)`), note: "network checks"},
	{name: "ctags", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+(?:\.\d+)?)`), note: "symbols in the repo map"},
	{name: "pdftotext", args: []string{"-v"}, pattern: regexp.MustCompile(`version\s+(\S+)`), note: "PDF text extraction"},
	{name: "pdftoppm", args: []string{"-v"}, pattern: regexp.MustCompile(`version\s+(\S+)`), note: "PDF page rendering"},
	{name: "mutool", args: []string{"-v"}, pattern: regexp.MustCompile(`mutool\s+(\S+)`), note: "PDF fallback"},
	{name: "sqlite3", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "local databases"},
	{name: "make", args: []string{"--version"}, pattern: regexp.MustCompile(`GNU Make\s+(\S+)`), note: "make projects"},
	{name: "gcc", args: []string{"--version"}, pattern: regexp.MustCompile(`(\d+\.\d+\.\d+)`), note: "C toolchain"},
	{name: "clang", args: []string{"--version"}, pattern: regexp.MustCompile(`clang version\s+(\S+)`), note: "C toolchain"},
	{name: "tmux", args: []string{"-V"}, pattern: regexp.MustCompile(`tmux\s+(\S+)`), note: "persistent shells"},
	{name: "gh", args: []string{"--version"}, pattern: regexp.MustCompile(`gh version\s+(\S+)`), note: "GitHub operations"},
}

// probeTools resolves and versions every known tool concurrently. The
// result keeps the spec order so two runs on the same machine produce the
// same report.
func probeTools(ctx context.Context, opts Options) []Tool {
	tools := make([]Tool, len(toolSpecs))
	limit := runtime.NumCPU()
	if limit < 4 {
		limit = 4
	}
	if limit > 8 {
		limit = 8
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for index, spec := range toolSpecs {
		wg.Add(1)
		go func(index int, spec toolSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tools[index] = probeTool(ctx, opts, spec)
		}(index, spec)
	}
	wg.Wait()
	return tools
}

// probeTool resolves one tool and, unless this is a fast probe, reads its
// version.
func probeTool(ctx context.Context, opts Options, spec toolSpec) Tool {
	tool := Tool{Name: spec.name}
	path, err := opts.LookPath(spec.name)
	if err != nil {
		// A declared absolute path that is executable but not on PATH
		// is still usable; LookPath rejects it, so check the file.
		if info, statErr := opts.Stat(spec.name); statErr == nil && !info.IsDir() {
			path = spec.name
		} else {
			tool.Error = strings.TrimSpace(err.Error())
			return tool
		}
	}
	tool.Found = true
	tool.Path = path
	if opts.Fast {
		return tool
	}
	out, runErr := opts.Run(ctx, path, spec.args...)
	if spec.pattern != nil {
		if match := spec.pattern.FindStringSubmatch(out); len(match) > 1 {
			tool.Version = strings.TrimSpace(match[1])
		}
	}
	if tool.Version == "" && runErr != nil {
		tool.Error = strings.TrimSpace(firstLine(runErr.Error()))
	}
	return tool
}

// ToolNames returns the names of the tools found, in spec order.
func (r Report) ToolNames() []string {
	names := make([]string, 0, len(r.Tools))
	for _, tool := range r.Tools {
		if tool.Found {
			names = append(names, tool.Name)
		}
	}
	return names
}

// MissingTools returns the names of the tools that are not installed,
// sorted, so a caller can turn them into installation hints.
func (r Report) MissingTools() []string {
	var missing []string
	for _, tool := range r.Tools {
		if !tool.Found {
			missing = append(missing, tool.Name)
		}
	}
	sort.Strings(missing)
	return missing
}

// Has reports whether one tool was found.
func (r Report) Has(name string) bool {
	for _, tool := range r.Tools {
		if tool.Name == name {
			return tool.Found
		}
	}
	return false
}

// Version returns one tool's version, or empty when unknown.
func (r Report) Version(name string) string {
	for _, tool := range r.Tools {
		if tool.Name == name {
			return tool.Version
		}
	}
	return ""
}

// ToolNote returns the capability note for one tool name.
func ToolNote(name string) string {
	for _, spec := range toolSpecs {
		if spec.name == name {
			return spec.note
		}
	}
	return ""
}

// InstallHint returns a copy-pasteable installation command for one tool
// on this OS, or empty when there is nothing better than a package name.
func InstallHint(goos, name string) string {
	packages := map[string]string{
		"rg": "ripgrep", "ctags": "universal-ctags", "pdftotext": "poppler",
		"pdftoppm": "poppler", "mutool": "mupdf-tools", "jq": "jq",
		"gh": "gh", "sqlite3": "sqlite3", "tmux": "tmux", "curl": "curl",
	}
	pkg := packages[name]
	if pkg == "" {
		pkg = name
	}
	switch goos {
	case "darwin":
		return "brew install " + pkg
	case "linux":
		if pkg == "ripgrep" || pkg == "universal-ctags" {
			return "apt-get install " + pkg
		}
		return "apt-get install " + pkg
	case "windows":
		return "winget install " + pkg
	}
	return ""
}
