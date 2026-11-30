package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/pack"
	"github.com/NanQiaoMi/auto-harness/sandbox"
)

// doctorCheck is one environment check.
type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
}

// doctorReport is the machine-readable form of `harness -doctor`.
type doctorReport struct {
	OK          bool          `json:"ok"`
	GeneratedAt string        `json:"generated_at"`
	Checks      []doctorCheck `json:"checks"`
}

// runDoctor checks the environment and configuration and returns an
// exit code: 1 when a check failed.
//
// It is deliberately read-only: it never starts a model request, loads
// a plugin or connects an MCP server. A doctor that changes state is a
// setup wizard, not a diagnostic.
func runDoctor(cfg *config.Config, workdir string, asJSON bool) int {
	checks := []doctorCheck{
		checkGoRuntime(),
		checkConfigFile(),
		checkProvider(cfg),
		checkSessionDir(cfg),
		checkSandbox(),
		checkMCP(workdir),
		checkPlugins(),
		checkPacks(),
		checkWorkspace(workdir),
	}
	ok := true
	for _, check := range checks {
		if check.Status == "fail" {
			ok = false
		}
	}
	report := doctorReport{
		OK:          ok,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Checks:      checks,
	}
	if asJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(report)
	} else {
		marks := map[string]string{"ok": "[ok]  ", "warn": "[warn]", "fail": "[fail]"}
		for _, check := range checks {
			fmt.Printf("%s %-14s %s\n", marks[check.Status], check.Name, check.Detail)
		}
		if !ok {
			fmt.Println("\nsome checks failed; fix the [fail] items before running tasks")
		}
	}
	if !ok {
		return 1
	}
	return 0
}

func checkGoRuntime() doctorCheck {
	return doctorCheck{
		Name:   "go",
		Status: "ok",
		Detail: fmt.Sprintf("%s on %s/%s", runtime.Version(), runtime.GOOS, runtime.GOARCH),
	}
}

func checkConfigFile() doctorCheck {
	path := os.Getenv("HARNESS_CONFIG")
	if path == "" {
		path = filepath.Join(config.Dir(), "config.json")
	}
	info, err := os.Stat(path)
	if err == nil {
		return doctorCheck{Name: "config", Status: "ok", Detail: fmt.Sprintf("%s (%d bytes)", path, info.Size())}
	}
	if os.IsNotExist(err) {
		return doctorCheck{Name: "config", Status: "ok", Detail: "no config file; built-in defaults are in effect"}
	}
	return doctorCheck{Name: "config", Status: "fail", Detail: fmt.Sprintf("%s: %v", path, err)}
}

func checkProvider(cfg *config.Config) doctorCheck {
	if cfg == nil {
		return doctorCheck{Name: "provider", Status: "fail", Detail: "no configuration loaded"}
	}
	model := cfg.Model
	if model == "" {
		model = "claude-sonnet-5-5"
	}
	protocol := cfg.Provider
	if protocol == "" {
		protocol = llm.GuessProvider(model)
	}
	keyName := "OPENAI_API_KEY"
	switch protocol {
	case "anthropic":
		keyName = "ANTHROPIC_API_KEY"
	case "gemini":
		keyName = "GEMINI_API_KEY"
	}
	// Never print the key: the fact that it is present is the check.
	present := cfg.APIKey != "" || llm.EnvKeyFor(protocol) != ""
	if present {
		return doctorCheck{Name: "provider", Status: "ok", Detail: fmt.Sprintf("model %s via %s; credential set", model, protocol)}
	}
	return doctorCheck{
		Name:   "provider",
		Status: "warn",
		Detail: fmt.Sprintf("model %s via %s; %s is not set (local gateways may not need one)", model, protocol, keyName),
	}
}

func checkSessionDir(cfg *config.Config) doctorCheck {
	dir := ""
	if cfg != nil {
		dir = cfg.SessionDir
	}
	if dir == "" {
		dir = filepath.Join(config.Dir(), "sessions")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return doctorCheck{Name: "sessions", Status: "fail", Detail: fmt.Sprintf("%s: %v", dir, err)}
	}
	file, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return doctorCheck{Name: "sessions", Status: "fail", Detail: fmt.Sprintf("%s is not writable: %v", dir, err)}
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return doctorCheck{Name: "sessions", Status: "ok", Detail: dir + " is writable"}
}

func checkSandbox() doctorCheck {
	if sandbox.Available() {
		return doctorCheck{Name: "sandbox", Status: "ok", Detail: sandbox.BackendName() + " is available"}
	}
	return doctorCheck{
		Name:   "sandbox",
		Status: "warn",
		Detail: fmt.Sprintf("no sandbox backend on %s; commands run unrestricted unless a container backend is added", runtime.GOOS),
	}
}

func checkMCP(workdir string) doctorCheck {
	paths := []string{mcp.DefaultUserPath(), mcp.DefaultProjectPath(workdir)}
	total := 0
	found := 0
	for _, path := range paths {
		file, err := mcp.LoadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return doctorCheck{Name: "mcp", Status: "fail", Detail: fmt.Sprintf("%s: %v", path, err)}
		}
		found++
		total += len(file.Servers())
	}
	if found == 0 {
		return doctorCheck{Name: "mcp", Status: "ok", Detail: "no MCP configuration files"}
	}
	return doctorCheck{Name: "mcp", Status: "ok", Detail: fmt.Sprintf("%d server(s) across %d file(s)", total, found)}
}

func checkPlugins() doctorCheck {
	dir := filepath.Join(config.Dir(), "plugins")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return doctorCheck{Name: "plugins", Status: "ok", Detail: "no managed plugins"}
		}
		return doctorCheck{Name: "plugins", Status: "fail", Detail: fmt.Sprintf("%s: %v", dir, err)}
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	lock := filepath.Join(config.Dir(), "plugins.lock.json")
	if _, err := os.Stat(lock); err != nil && !os.IsNotExist(err) {
		return doctorCheck{Name: "plugins", Status: "fail", Detail: fmt.Sprintf("%s: %v", lock, err)}
	}
	detail := fmt.Sprintf("%d managed plugin(s)", len(names))
	if _, err := os.Stat(lock); os.IsNotExist(err) && len(names) > 0 {
		detail += "; no lockfile (unmanaged or legacy install)"
	}
	return doctorCheck{Name: "plugins", Status: "ok", Detail: detail}
}

// checkPacks verifies the installed packs against their lockfile. A
// missing required binary is a failure because the pack's tasks cannot
// run; a missing environment variable is a warning because it may only
// gate one optional tool.
func checkPacks() doctorCheck {
	root := pack.DefaultDir()
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return doctorCheck{Name: "packs", Status: "ok", Detail: "no installed packs"}
		}
		return doctorCheck{Name: "packs", Status: "fail", Detail: fmt.Sprintf("%s: %v", root, err)}
	}
	installed, issues, err := pack.Inspect(root)
	if err != nil {
		return doctorCheck{Name: "packs", Status: "fail", Detail: fmt.Sprintf("%s: %v", root, err)}
	}
	var failures, warnings []string
	for _, item := range installed {
		if !item.Healthy {
			failures = append(failures, fmt.Sprintf("%s: %s", item.Name, item.Problem))
			continue
		}
		p, err := pack.Load(filepath.Join(root, item.Name))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", item.Name, err))
			continue
		}
		missing := p.CheckRequires()
		if len(missing.MissingBinaries) > 0 {
			failures = append(failures,
				fmt.Sprintf("%s: missing binaries %s", item.Name, strings.Join(missing.MissingBinaries, ", ")))
		}
		if len(missing.MissingEnv) > 0 {
			warnings = append(warnings,
				fmt.Sprintf("%s: missing environment %s", item.Name, strings.Join(missing.MissingEnv, ", ")))
		}
	}
	for _, issue := range issues {
		warnings = append(warnings, issue.String())
	}
	detail := fmt.Sprintf("%d installed pack(s)", len(installed))
	if len(failures) > 0 {
		detail += "; " + strings.Join(failures, "; ")
		if len(warnings) > 0 {
			detail += "; " + strings.Join(warnings, "; ")
		}
		return doctorCheck{Name: "packs", Status: "fail", Detail: detail}
	}
	if len(warnings) > 0 {
		return doctorCheck{Name: "packs", Status: "warn", Detail: detail + "; " + strings.Join(warnings, "; ")}
	}
	return doctorCheck{Name: "packs", Status: "ok", Detail: detail}
}

func checkWorkspace(workdir string) doctorCheck {
	info, err := os.Stat(workdir)
	if err != nil || !info.IsDir() {
		return doctorCheck{Name: "workspace", Status: "fail", Detail: fmt.Sprintf("%s is not a directory", workdir)}
	}
	git := false
	for path := workdir; ; {
		if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
			git = true
			break
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	detail := workdir
	if git {
		detail += " (git repository; checkpoints available)"
	} else {
		detail += " (not a git repository; checkpoints are disabled)"
	}
	return doctorCheck{Name: "workspace", Status: "ok", Detail: detail}
}
