// Package envprobe reports the environment the harness is running in.
//
// One report answers the questions every other subsystem would otherwise
// answer separately and inconsistently: which OS and shell is this, is it
// a container or CI, what is the repository, which ecosystems are here,
// which external binaries exist, is there a proxy, which OS sandbox can be
// used, and where does the harness stand relative to a network.
//
// The report has two speeds. A full probe runs `--version` for every known
// tool so the report can name versions; a fast probe only resolves paths
// and reads files, so it costs a few milliseconds and is safe to run while
// assembling an agent (the system prompt carries the fast form). The
// doctor command and `harness env` use the full form.
//
// Every outside effect goes through an injectable hook in Options, so the
// tests describe a machine (a Linux container in CI, an offline macOS
// laptop, a bare directory) instead of depending on the machine running
// them.
package envprobe

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// SchemaVersion is the report schema this package emits.
const SchemaVersion = 1

// Tool is one external binary the harness knows how to use.
type Tool struct {
	Name    string `json:"name"`
	Found   bool   `json:"found"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Ecosystem is one language or build system detected in the workspace.
type Ecosystem struct {
	// Name is the ecosystem identifier: go, node, python, rust, java,
	// ruby, php, dotnet, swift, elixir, make.
	Name string `json:"name"`
	// Marker is the file that proved the ecosystem is present.
	Marker string `json:"marker"`
	// TestCommand is the project's test command, or empty when the
	// marker exists but the project has no runnable test entry point
	// (a package.json without a test script, for example).
	TestCommand string `json:"test_command,omitempty"`
	// PackageManager is set for ecosystems that have more than one.
	PackageManager string `json:"package_manager,omitempty"`
}

// Shell describes the user's shell.
type Shell struct {
	Name   string `json:"name,omitempty"`
	Path   string `json:"path,omitempty"`
	Source string `json:"source,omitempty"`
}

// Container describes container isolation detected from the inside.
type Container struct {
	Detected bool   `json:"detected"`
	Runtime  string `json:"runtime,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// Git describes the repository the workspace belongs to. Remote is a host
// name only: a remote URL can carry credentials and there is no reason for
// them to reach a report, a prompt or a log.
type Git struct {
	Root       string `json:"root"`
	Branch     string `json:"branch,omitempty"`
	Detached   bool   `json:"detached,omitempty"`
	Commit     string `json:"commit,omitempty"`
	RemoteHost string `json:"remote_host,omitempty"`
}

// Resources are the machine's coarse capacity numbers. They are zero when
// the fast probe skipped them.
type Resources struct {
	CPUs          int    `json:"cpus,omitempty"`
	MemoryBytes   uint64 `json:"memory_bytes,omitempty"`
	DiskFreeBytes uint64 `json:"disk_free_bytes,omitempty"`
}

// Proxy records whether traffic is routed through a proxy, without
// echoing proxy URLs (they can carry credentials).
type Proxy struct {
	HTTP     bool `json:"http"`
	HTTPS    bool `json:"https"`
	NoProxy  bool `json:"no_proxy"`
	Insecure bool `json:"insecure,omitempty"`
}

// ExecutorInfo describes where the harness's commands actually run.
//
// It is optional: a caller that only wants the host environment can leave it
// out. Reporting it in the same document keeps one answer for "what can this
// run do", instead of the model inferring the backend from tool errors.
type ExecutorInfo struct {
	Backend   string `json:"backend"`
	Workspace string `json:"workspace,omitempty"`
	Shell     bool   `json:"shell"`
	Argv      bool   `json:"argv"`
	Files     bool   `json:"files"`
	Processes bool   `json:"processes"`
	Network   string `json:"network,omitempty"`
}

// Report is one environment probe.
type Report struct {
	SchemaVersion int           `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	Workdir       string        `json:"workdir"`
	OS            string        `json:"os"`
	Arch          string        `json:"arch"`
	Kernel        string        `json:"kernel,omitempty"`
	Shell         Shell         `json:"shell"`
	Terminal      string        `json:"terminal,omitempty"`
	CI            string        `json:"ci,omitempty"`
	Container     Container     `json:"container"`
	Resources     Resources     `json:"resources"`
	Git           *Git          `json:"git,omitempty"`
	Ecosystems    []Ecosystem   `json:"ecosystems"`
	Tools         []Tool        `json:"tools"`
	Proxy         Proxy         `json:"proxy"`
	Offline       bool          `json:"offline"`
	Sandbox       string        `json:"sandbox"`
	Executor      *ExecutorInfo `json:"executor,omitempty"`
	Locale        string        `json:"locale,omitempty"`
	Warnings      []string      `json:"warnings,omitempty"`
	// Fast says this report skipped version probing and capacity
	// numbers.
	Fast bool `json:"fast,omitempty"`
}

// Options injects the environment. The zero value is not useful.
type Options struct {
	// Workdir is the directory the harness works in.
	Workdir string
	// Fast skips every command execution: no versions, no kernel, no
	// capacity. Path resolution and file reads still happen.
	Fast bool
	// Timeout bounds the whole probe (default 10s).
	Timeout time.Duration
	// Now returns the report timestamp (default time.Now).
	Now func() time.Time
	// GOOS and GOARCH default to the compiled-in values.
	GOOS   string
	GOARCH string
	// CPUs defaults to runtime.NumCPU.
	CPUs int
	// Getenv, LookPath, ReadFile, Stat and Run default to the real OS.
	Getenv   func(string) string
	Environ  func() []string
	LookPath func(string) (string, error)
	ReadFile func(string) ([]byte, error)
	Stat     func(string) (os.FileInfo, error)
	// Run executes argv without a shell and returns combined output.
	Run func(ctx context.Context, name string, args ...string) (string, error)
	// Sandbox names the OS sandbox backend available here.
	Sandbox func() string
	// Executor reports where commands run. The second result says whether
	// the caller had an executor to describe.
	Executor func() (ExecutorInfo, bool)
}

// DefaultOptions returns the real environment for workdir.
func DefaultOptions(workdir string) Options {
	return Options{
		Workdir:  workdir,
		Timeout:  10 * time.Second,
		Now:      time.Now,
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		CPUs:     runtime.NumCPU(),
		Getenv:   os.Getenv,
		Environ:  os.Environ,
		LookPath: exec.LookPath,
		ReadFile: os.ReadFile,
		Stat:     os.Stat,
		Run:      runCommand,
	}
}

// FastOptions is DefaultOptions in fast mode: cheap enough to run while
// assembling an agent.
func FastOptions(workdir string) Options {
	opts := DefaultOptions(workdir)
	opts.Fast = true
	opts.Timeout = 2 * time.Second
	return opts
}

// Probe inspects the environment described by opts.
func Probe(ctx context.Context, opts Options) Report {
	opts = opts.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	report := Report{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   opts.Now().UTC().Format(time.RFC3339),
		Workdir:       opts.Workdir,
		OS:            opts.GOOS,
		Arch:          opts.GOARCH,
		Fast:          opts.Fast,
		Sandbox:       "none",
	}
	report.Shell = detectShell(opts)
	report.Terminal = firstNonEmpty(opts.Getenv("TERM_PROGRAM"), opts.Getenv("TERM"))
	report.Locale = firstNonEmpty(opts.Getenv("LC_ALL"), opts.Getenv("LANG"))
	report.CI = detectCI(opts)
	report.Container = detectContainer(opts)
	report.Git = detectGit(opts, opts.Workdir)
	report.Ecosystems = detectEcosystems(opts)
	report.Tools = probeTools(ctx, opts)
	report.Proxy = detectProxy(opts)
	report.Offline = isTrue(opts.Getenv("HARNESS_OFFLINE")) || isTrue(opts.Getenv("OFFLINE"))
	if opts.Sandbox != nil {
		if name := strings.TrimSpace(opts.Sandbox()); name != "" {
			report.Sandbox = name
		}
	}
	if opts.Executor != nil {
		if info, ok := opts.Executor(); ok {
			report.Executor = &info
		}
	}
	if !opts.Fast {
		if opts.GOOS != "windows" {
			if out, err := opts.Run(ctx, "uname", "-sr"); err == nil {
				report.Kernel = strings.TrimSpace(firstLine(out))
			}
		}
		report.Resources = detectResources(ctx, opts, report.Workdir)
	}
	report.Resources.CPUs = opts.CPUs
	report.Warnings = warningsFor(report)
	return report
}

// withDefaults fills the hooks a caller may leave nil, so a partially
// constructed Options is still usable.
func (o Options) withDefaults() Options {
	defaults := DefaultOptions(o.Workdir)
	if o.Workdir == "" {
		if wd, err := os.Getwd(); err == nil {
			o.Workdir = wd
		}
		defaults = DefaultOptions(o.Workdir)
	}
	if o.Timeout <= 0 {
		o.Timeout = defaults.Timeout
	}
	if o.Now == nil {
		o.Now = defaults.Now
	}
	if o.GOOS == "" {
		o.GOOS = defaults.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = defaults.GOARCH
	}
	if o.CPUs <= 0 {
		o.CPUs = defaults.CPUs
	}
	if o.Getenv == nil {
		o.Getenv = defaults.Getenv
	}
	if o.Environ == nil {
		o.Environ = defaults.Environ
	}
	if o.LookPath == nil {
		o.LookPath = defaults.LookPath
	}
	if o.ReadFile == nil {
		o.ReadFile = defaults.ReadFile
	}
	if o.Stat == nil {
		o.Stat = defaults.Stat
	}
	if o.Run == nil {
		o.Run = defaults.Run
	}
	return o
}

// runCommand is the real argv runner: no shell, combined output.
func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// detectShell prefers a shell that provably exists over $SHELL, because
// containers often inherit a $SHELL that is not installed.
func detectShell(opts Options) Shell {
	declared := opts.Getenv("SHELL")
	if declared != "" {
		if path, err := opts.LookPath(declared); err == nil {
			return Shell{Name: baseName(path), Path: path, Source: "SHELL"}
		}
		if info, err := opts.Stat(declared); err == nil && !info.IsDir() {
			return Shell{Name: baseName(declared), Path: declared, Source: "SHELL"}
		}
		// Declared but missing: keep looking, and say why below.
	}
	candidates := []string{"bash", "zsh", "sh", "fish", "pwsh", "powershell", "cmd.exe"}
	for _, name := range candidates {
		if path, err := opts.LookPath(name); err == nil {
			source := "PATH"
			if declared != "" {
				source = "PATH (SHELL=" + declared + " is not installed)"
			}
			return Shell{Name: baseName(path), Path: path, Source: source}
		}
	}
	return Shell{Source: "none"}
}

// detectCI names the CI system when the environment looks like one.
func detectCI(opts Options) string {
	checks := []struct{ name, env string }{
		{"github-actions", "GITHUB_ACTIONS"},
		{"gitlab-ci", "GITLAB_CI"},
		{"circleci", "CIRCLECI"},
		{"buildkite", "BUILDKITE"},
		{"jenkins", "JENKINS_URL"},
		{"travis", "TRAVIS"},
		{"azure-pipelines", "TF_BUILD"},
		{"teamcity", "TEAMCITY_VERSION"},
		{"appveyor", "APPVEYOR"},
		{"drone", "DRONE"},
	}
	for _, check := range checks {
		if value := opts.Getenv(check.env); value != "" && !strings.EqualFold(value, "false") {
			return check.name
		}
	}
	if isTrue(opts.Getenv("CI")) {
		return "generic"
	}
	return ""
}

// detectContainer looks at the markers a container leaves from inside.
func detectContainer(opts Options) Container {
	if opts.GOOS == "windows" {
		return Container{}
	}
	if _, err := opts.Stat("/.dockerenv"); err == nil {
		return Container{Detected: true, Runtime: "docker", Evidence: "/.dockerenv"}
	}
	if value := opts.Getenv("KUBERNETES_SERVICE_HOST"); value != "" {
		return Container{Detected: true, Runtime: "kubernetes", Evidence: "KUBERNETES_SERVICE_HOST"}
	}
	if value := opts.Getenv("container"); value != "" {
		return Container{Detected: true, Runtime: strings.ToLower(value), Evidence: "container env"}
	}
	if data, err := opts.ReadFile("/proc/1/cgroup"); err == nil {
		text := strings.ToLower(string(data))
		for _, runtime := range []string{"kubepods", "docker", "containerd", "lxc", "podman"} {
			if strings.Contains(text, runtime) {
				name := runtime
				if runtime == "kubepods" {
					name = "kubernetes"
				}
				return Container{Detected: true, Runtime: name, Evidence: "/proc/1/cgroup"}
			}
		}
	}
	// A container usually has a tiny PID 1 that is not an init system.
	if data, err := opts.ReadFile("/proc/1/comm"); err == nil {
		comm := strings.TrimSpace(string(data))
		switch comm {
		case "tini", "dumb-init", "docker-init", "catatonit", "s6-svscan":
			return Container{Detected: true, Runtime: "docker", Evidence: "/proc/1/comm=" + comm}
		}
	}
	return Container{}
}

// detectGit walks up from workdir to the repository root. It reads .git
// directly instead of running git, so the probe stays fast and works in a
// repository whose git binary is missing.
func detectGit(opts Options, workdir string) *Git {
	dir := workdir
	if dir == "" {
		return nil
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	for {
		candidate := filepath.Join(dir, ".git")
		if info, err := opts.Stat(candidate); err == nil {
			gitDir := candidate
			if !info.IsDir() {
				// A worktree or submodule: .git is a file pointing at
				// the real directory.
				data, err := opts.ReadFile(candidate)
				if err != nil {
					return &Git{Root: dir}
				}
				target := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
				if !filepath.IsAbs(target) {
					target = filepath.Join(dir, target)
				}
				gitDir = target
			}
			git := &Git{Root: dir}
			readGitHead(opts, gitDir, git)
			git.RemoteHost = readRemoteHost(opts, gitDir)
			return git
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// readGitHead fills the branch or the detached commit.
func readGitHead(opts Options, gitDir string, git *Git) {
	data, err := opts.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return
	}
	head := strings.TrimSpace(string(data))
	if strings.HasPrefix(head, "ref:") {
		ref := strings.TrimSpace(strings.TrimPrefix(head, "ref:"))
		git.Branch = strings.TrimPrefix(ref, "refs/heads/")
		return
	}
	git.Detached = true
	if len(head) > 12 {
		head = head[:12]
	}
	git.Commit = head
}

// readRemoteHost extracts the origin host without credentials.
func readRemoteHost(opts Options, gitDir string) string {
	data, err := opts.ReadFile(filepath.Join(gitDir, "config"))
	if err != nil {
		return ""
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	inOrigin := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			inOrigin = strings.Contains(line, `remote "origin"`)
			continue
		}
		if !inOrigin || !strings.HasPrefix(line, "url") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		return hostOf(strings.TrimSpace(parts[1]))
	}
	return ""
}

// hostOf reduces a git remote URL to its host.
func hostOf(remote string) string {
	if remote == "" {
		return ""
	}
	if idx := strings.Index(remote, "://"); idx >= 0 {
		rest := remote[idx+3:]
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			rest = rest[at+1:]
		}
		if slash := strings.IndexAny(rest, "/:"); slash >= 0 {
			rest = rest[:slash]
		}
		return rest
	}
	// scp-like: git@github.com:owner/repo.git
	if colon := strings.Index(remote, ":"); colon >= 0 {
		host := remote[:colon]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		return host
	}
	return ""
}

// detectProxy records proxy presence without echoing the URLs.
func detectProxy(opts Options) Proxy {
	httpProxy := firstNonEmpty(opts.Getenv("HTTP_PROXY"), opts.Getenv("http_proxy"))
	httpsProxy := firstNonEmpty(opts.Getenv("HTTPS_PROXY"), opts.Getenv("https_proxy"), httpProxy)
	return Proxy{
		HTTP:     httpProxy != "",
		HTTPS:    httpsProxy != "",
		NoProxy:  firstNonEmpty(opts.Getenv("NO_PROXY"), opts.Getenv("no_proxy")) != "",
		Insecure: isTrue(opts.Getenv("HARNESS_INSECURE_TLS")),
	}
}

// detectResources reads CPU-independent capacity numbers.
func detectResources(ctx context.Context, opts Options, workdir string) Resources {
	resources := Resources{}
	switch opts.GOOS {
	case "linux":
		if data, err := opts.ReadFile("/proc/meminfo"); err == nil {
			scanner := bufio.NewScanner(strings.NewReader(string(data)))
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) >= 2 && fields[0] == "MemTotal:" {
					var kib uint64
					if _, err := fmt.Sscanf(fields[1], "%d", &kib); err == nil {
						resources.MemoryBytes = kib * 1024
					}
					break
				}
			}
		}
	case "darwin":
		if out, err := opts.Run(ctx, "sysctl", "-n", "hw.memsize"); err == nil {
			var bytes uint64
			if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d", &bytes); err == nil {
				resources.MemoryBytes = bytes
			}
		}
	}
	if out, err := opts.Run(ctx, "df", "-Pk", workdir); err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[len(lines)-1])
			if len(fields) >= 4 {
				var kib uint64
				if _, err := fmt.Sscanf(fields[3], "%d", &kib); err == nil {
					resources.DiskFreeBytes = kib * 1024
				}
			}
		}
	}
	return resources
}

// warningsFor explains the conditions a caller may want to act on.
func warningsFor(report Report) []string {
	var warnings []string
	if report.Shell.Path == "" {
		warnings = append(warnings, "no usable shell found on PATH")
	}
	if report.Git == nil {
		warnings = append(warnings, "not inside a git repository: workspace checkpoints are unavailable")
	}
	if report.Container.Detected && report.Sandbox == "none" {
		warnings = append(warnings, "running inside "+report.Container.Runtime+" without an OS sandbox backend")
	}
	if report.Offline {
		warnings = append(warnings, "offline mode: network tools will fail")
	}
	if report.Fast {
		warnings = append(warnings, "fast probe: tool versions and capacity are not included")
	}
	sort.Strings(warnings)
	return warnings
}

// baseName returns the last element of a path on either separator.
//
// The probe reports paths it did not create, and a Windows path on a Unix
// build (a test fixture, a config written on another machine) must still
// produce a readable name.
func baseName(path string) string {
	trimmed := strings.TrimRight(path, `/\\`)
	if index := strings.LastIndexAny(trimmed, `/\\`); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

// firstLine returns text up to the first newline.
func firstLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		return text[:idx]
	}
	return text
}

// firstNonEmpty returns the first non-empty trimmed value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// isTrue reports whether an environment flag is set to a true-ish value.
func isTrue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
