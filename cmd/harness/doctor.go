package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/envprobe"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/pack"
	"github.com/NanQiaoMi/auto-harness/plugins"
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
		checkPluginEgress(cfg),
		checkPacks(),
		checkDocuments(),
		checkEnvironment(cfg, workdir),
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
		printDoctorChecks(os.Stdout, checks, ok)
	}
	if !ok {
		return 1
	}
	return 0
}

// printDoctorChecks renders the human-readable report.
func printDoctorChecks(out io.Writer, checks []doctorCheck, ok bool) {
	marks := map[string]string{"ok": "[ok]  ", "warn": "[warn]", "fail": "[fail]"}
	for _, check := range checks {
		fmt.Fprintf(out, "%s %-14s %s\n", marks[check.Status], check.Name, check.Detail)
	}
	if !ok {
		fmt.Fprintln(out, "\nsome checks failed; fix the [fail] items before running tasks")
	}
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
	// Revocations are checked against what is installed: a plugin that was
	// revoked after installation is still on disk and still loads.
	revocations, revErr := plugins.LoadRevocations(plugins.RevocationPath(plugins.InstallDir()))
	if revErr != nil {
		return doctorCheck{Name: "plugins", Status: "fail", Detail: fmt.Sprintf("%v", revErr)}
	}
	installed, listErr := plugins.ListInstalled(plugins.InstallDir())
	if listErr != nil {
		return doctorCheck{Name: "plugins", Status: "fail", Detail: fmt.Sprintf("%v", listErr)}
	}
	var revoked []string
	for _, item := range installed {
		if !item.Healthy {
			continue
		}
		if err := revocations.Check(item.Name, item.Version, item.SignerKeyID); err != nil {
			revoked = append(revoked, item.Name+" "+item.Version)
		}
	}
	if len(revoked) > 0 {
		return doctorCheck{Name: "plugins", Status: "fail",
			Detail: detail + "; revoked: " + strings.Join(revoked, ", ")}
	}
	return doctorCheck{Name: "plugins", Status: "ok", Detail: detail}
}

// checkPluginEgress states how far a plugin child process's network
// traffic is constrained on this platform.
//
// The claim has to be exact: the proxy environment variables are a
// request to the child, and only an operating-system sandbox can refuse a
// socket the child opens itself. macOS (Seatbelt) and Linux (Landlock plus
// seccomp) have such a mechanism; Windows has none, and the line says so
// rather than implying a coverage that does not exist.
func checkPluginEgress(cfg *config.Config) doctorCheck {
	confinement := egress.CurrentConfinement()
	policy := "no egress rules: plugin traffic is unchanged"
	if cfg != nil && cfg.Egress.IsEnabled() {
		policy = "egress rules in effect: HTTP_PROXY/HTTPS_PROXY/ALL_PROXY point at a loopback policy proxy"
	}
	sandbox := "plugin sandbox off, so the child chooses whether to use the proxy"
	switch {
	case cfg != nil && cfg.SandboxPlugins && !cfg.SandboxPluginsNetwork && confinement.Enforced():
		sandbox = "plugin sandbox on with network denied: every socket the child opens is refused"
	case cfg != nil && cfg.SandboxPlugins && !cfg.SandboxPluginsNetwork:
		sandbox = "plugin sandbox requested but this platform has none: the child runs unconfined"
	case cfg != nil && cfg.SandboxPlugins:
		sandbox = "plugin sandbox on, network allowed: only the proxy environment constrains the child"
	}
	status := "ok"
	if !confinement.Enforced() {
		status = "warn"
	}
	return doctorCheck{
		Name:   "plugin-egress",
		Status: status,
		Detail: fmt.Sprintf("插件出网约束: %s; %s; %s", confinement.Describe(), policy, sandbox),
	}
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

// checkDocuments reports whether the optional PDF backends are
// installed. Office extraction is built in, so a missing PDF tool is a
// warning, not a failure: the harness still runs, and the document tool
// returns the same install hint when the model asks for a PDF.
func checkDocuments() doctorCheck {
	textTool := firstAvailableBinary("pdftotext", "mutool")
	renderTool := firstAvailableBinary("pdftoppm", "mutool")
	switch {
	case textTool != "" && renderTool != "":
		return doctorCheck{Name: "documents", Status: "ok",
			Detail: fmt.Sprintf("PDF text: %s; PDF pages: %s; Office extraction built in", textTool, renderTool)}
	case textTool == "" && renderTool == "":
		return doctorCheck{Name: "documents", Status: "warn",
			Detail: "no PDF tools found; install poppler or mupdf-tools (see docs/documents.md); Office extraction still works"}
	default:
		missing := "rendering"
		if textTool == "" {
			missing = "text extraction"
		}
		return doctorCheck{Name: "documents", Status: "warn",
			Detail: fmt.Sprintf("%s is unavailable; install poppler or mupdf-tools (see docs/documents.md)", missing)}
	}
}

func firstAvailableBinary(names ...string) string {
	for _, name := range names {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	return ""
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

// checkEnvironment probes the machine and reports the parts that change
// what the harness can do: a missing shell, a missing ecosystem toolchain,
// a repository that cannot be checkpointed, or a container without an OS
// sandbox. Missing optional tools are not a failure — they are a statement
// about which capabilities are unavailable.
func checkEnvironment(cfg *config.Config, workdir string) doctorCheck {
	opts := envprobe.DefaultOptions(workdir)
	opts.Timeout = 5 * time.Second
	opts.Sandbox = sandbox.BackendName
	backend := "local"
	workspace := ""
	if cfg != nil && cfg.Executor != nil {
		if name := strings.TrimSpace(cfg.Executor.Backend); name != "" {
			backend = name
		}
		if backend == "docker" {
			workspace = cfg.Executor.Workspace
		}
		if backend == "ssh" {
			workspace = cfg.Executor.SSHHost + ":" + cfg.Executor.RemoteRoot
		}
	}
	opts.Executor = func() (envprobe.ExecutorInfo, bool) {
		info := envprobe.ExecutorInfo{Backend: backend, Workspace: workspace, Shell: true, Files: true}
		switch backend {
		case "local":
			info.Argv, info.Processes, info.Network = true, true, "host"
		case "docker":
			info.Argv, info.Processes, info.Network = true, true, "none"
		case "ssh":
			// The real matrix comes from the live executor; doctor only
			// knows the configuration, so it stays conservative.
			info.Network = "remote"
		}
		return info, true
	}
	report := envprobe.Probe(context.Background(), opts)

	detail := fmt.Sprintf("%s/%s; shell %s; container %s; ci %s; sandbox %s",
		report.OS, report.Arch,
		valueOrNone(report.Shell.Name),
		containerLabel(report),
		valueOrNone(report.CI),
		report.Sandbox)
	if len(report.Ecosystems) > 0 {
		names := make([]string, 0, len(report.Ecosystems))
		for _, ecosystem := range report.Ecosystems {
			names = append(names, ecosystem.Name)
		}
		detail += "; ecosystems " + strings.Join(names, "+")
	}
	if command := envprobe.PrimaryTestCommand(report.Ecosystems); command != "" {
		detail += "; test: " + command
	}
	if report.Executor != nil {
		detail += "; executor " + report.Executor.Backend
		if missing := capabilitiesMissing(*report.Executor); len(missing) > 0 {
			detail += " (no " + strings.Join(missing, "/") + ")"
		}
	}

	if report.Shell.Path == "" {
		return doctorCheck{Name: "environment", Status: "fail", Detail: detail + "; no usable shell"}
	}

	var problems []string
	if report.Git == nil {
		problems = append(problems, "not a git repository: checkpoints and worktrees are unavailable")
	}
	// A detected ecosystem whose toolchain is missing makes verification
	// fail for a reason the model cannot fix by editing code.
	required := map[string][]string{
		envprobe.EcosystemGo:     {"go"},
		envprobe.EcosystemNode:   {"node"},
		envprobe.EcosystemPython: {"python3"},
		envprobe.EcosystemRust:   {"cargo"},
		envprobe.EcosystemJava:   {"java"},
		envprobe.EcosystemMake:   {"make"},
		envprobe.EcosystemDotNet: {"dotnet"},
		envprobe.EcosystemSwift:  {"swift"},
		envprobe.EcosystemElixir: {"elixir"},
		envprobe.EcosystemRuby:   {"ruby"},
	}
	for _, ecosystem := range report.Ecosystems {
		tools := required[ecosystem.Name]
		if len(tools) == 0 {
			continue
		}
		missing := true
		for _, tool := range tools {
			if report.Has(tool) {
				missing = false
				break
			}
		}
		if missing {
			hint := envprobe.InstallHint(report.OS, tools[0])
			problems = append(problems, fmt.Sprintf("%s project but %s is not installed (%s)",
				ecosystem.Name, strings.Join(tools, " or "), hint))
		}
	}
	if report.Container.Detected && report.Sandbox == "none" {
		problems = append(problems, "inside "+report.Container.Runtime+" without an OS sandbox backend")
	}
	if len(problems) > 0 {
		return doctorCheck{Name: "environment", Status: "warn", Detail: detail + "; " + strings.Join(problems, "; ")}
	}
	return doctorCheck{Name: "environment", Status: "ok", Detail: detail}
}

// valueOrNone renders an empty probe field.
func valueOrNone(value string) string {
	if value == "" {
		return "none"
	}
	return value
}

// containerLabel renders the container probe.
func containerLabel(report envprobe.Report) string {
	if !report.Container.Detected {
		return "none"
	}
	if report.Container.Runtime == "" {
		return "yes"
	}
	return report.Container.Runtime
}

// capabilitiesMissing lists what the configured backend cannot do, so the
// doctor line says which capabilities a run will not have.
func capabilitiesMissing(info envprobe.ExecutorInfo) []string {
	var missing []string
	if !info.Shell {
		missing = append(missing, "shell")
	}
	if !info.Argv {
		missing = append(missing, "argv")
	}
	if !info.Files {
		missing = append(missing, "files")
	}
	if !info.Processes {
		missing = append(missing, "processes")
	}
	return missing
}
