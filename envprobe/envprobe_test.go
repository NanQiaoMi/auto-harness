package envprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeInfo implements os.FileInfo for the injected filesystem.
type fakeInfo struct {
	name string
	dir  bool
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any           { return nil }
func (i fakeInfo) Mode() os.FileMode {
	if i.dir {
		return os.ModeDir | 0o755
	}
	return 0o644
}

// fakeEnv describes a machine: its PATH, its files, its variables and the
// output of the commands it can run.
type fakeEnv struct {
	paths map[string]string
	files map[string]string
	dirs  map[string]bool
	envs  map[string]string
	runs  map[string]string

	// calls is appended from several probe goroutines at once, so the
	// fixture needs the same discipline the real executor has.
	mu    sync.Mutex
	calls []string
}

// fakeKey maps a path the probe built to the fixture's POSIX key. The
// fixture describes a Linux machine, but the probe joins and absolutizes
// with the host's filepath, which on Windows adds a drive and backslashes.
func fakeKey(path string) string {
	return filepath.ToSlash(strings.TrimPrefix(path, filepath.VolumeName(path)))
}

func newFakeEnv() *fakeEnv {
	return &fakeEnv{
		paths: map[string]string{},
		files: map[string]string{},
		dirs:  map[string]bool{},
		envs:  map[string]string{},
		runs:  map[string]string{},
	}
}

func (f *fakeEnv) options(workdir string) Options {
	return Options{
		Workdir: workdir,
		Timeout: 5 * time.Second,
		Now:     func() time.Time { return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC) },
		GOOS:    "linux",
		GOARCH:  "arm64",
		CPUs:    8,
		Getenv:  func(name string) string { return f.envs[name] },
		Environ: func() []string { return nil },
		LookPath: func(name string) (string, error) {
			if path, ok := f.paths[name]; ok {
				return path, nil
			}
			return "", fmt.Errorf("%s: executable file not found in $PATH", name)
		},
		ReadFile: func(path string) ([]byte, error) {
			if data, ok := f.files[fakeKey(path)]; ok {
				return []byte(data), nil
			}
			return nil, os.ErrNotExist
		},
		Stat: func(path string) (os.FileInfo, error) {
			if f.dirs[fakeKey(path)] {
				return fakeInfo{name: path, dir: true}, nil
			}
			if _, ok := f.files[fakeKey(path)]; ok {
				return fakeInfo{name: path}, nil
			}
			return nil, os.ErrNotExist
		},
		Run: func(ctx context.Context, name string, args ...string) (string, error) {
			// The probe runs a tool by its resolved path; the fixture keys
			// commands by name so a test reads like a shell session.
			key := strings.TrimSpace(filepath.Base(name) + " " + strings.Join(args, " "))
			f.mu.Lock()
			f.calls = append(f.calls, key)
			f.mu.Unlock()
			if out, ok := f.runs[key]; ok {
				return strings.TrimSpace(out), nil
			}
			return "", errors.New("exec: " + name + ": executable file not found in $PATH")
		},
	}
}

// linuxContainerMachine is a CI container with a Go project.
func linuxContainerMachine(t *testing.T) (*fakeEnv, string) {
	t.Helper()
	env := newFakeEnv()
	workdir := "/build/project"
	env.dirs[workdir+"/.git"] = true
	env.dirs[workdir] = true
	env.files["/.dockerenv"] = ""
	env.files["/proc/1/cgroup"] = "0::/docker/abc123\n"
	env.files["/proc/meminfo"] = "MemTotal:       16384000 kB\nMemFree: 1 kB\n"
	env.files[workdir+"/.git/HEAD"] = "ref: refs/heads/feature/env\n"
	env.files[workdir+"/.git/config"] = "[remote \"origin\"]\n\turl = https://token:{{PASSWORD_x9k2m4}}@github.com/org/project.git\n"
	env.files[workdir+"/go.mod"] = "module example.com/project\n"
	env.paths["git"] = "/usr/bin/git"
	env.paths["go"] = "/usr/local/go/bin/go"
	env.paths["bash"] = "/bin/bash"
	env.paths["rg"] = "/usr/local/bin/rg"
	env.runs["git --version"] = "git version 2.43.0"
	env.runs["go version"] = "go version go1.26.7 linux/arm64"
	env.runs["rg --version"] = "ripgrep 14.1.0 (rev 03f32f2d12)\n-SIMD -AVX"
	env.runs["uname -sr"] = "Linux 6.8.0-31-generic"
	env.runs["df -Pk "+workdir] = "Filesystem 1024-blocks Used Available Capacity Mounted on\noverlay 1000000 500000 500000 50% /\n"
	env.envs["SHELL"] = "/bin/zsh"
	env.envs["GITHUB_ACTIONS"] = "true"
	env.envs["LANG"] = "en_US.UTF-8"
	env.envs["HTTPS_PROXY"] = "http://proxy.internal:3128"
	env.envs["NO_PROXY"] = ".internal"
	return env, workdir
}

func TestProbeLinuxContainerCI(t *testing.T) {
	env, workdir := linuxContainerMachine(t)
	report := Probe(context.Background(), env.options(workdir))

	if report.SchemaVersion != SchemaVersion {
		t.Fatalf("schema = %d", report.SchemaVersion)
	}
	if report.OS != "linux" || report.Arch != "arm64" {
		t.Fatalf("platform = %s/%s", report.OS, report.Arch)
	}
	if report.Kernel != "Linux 6.8.0-31-generic" {
		t.Fatalf("kernel = %q", report.Kernel)
	}
	// $SHELL points at zsh, which is not installed: the probe must report
	// the shell that actually exists and say where it came from.
	if report.Shell.Name != "bash" || report.Shell.Path != "/bin/bash" {
		t.Fatalf("shell = %+v", report.Shell)
	}
	if !strings.Contains(report.Shell.Source, "zsh") {
		t.Fatalf("shell source should explain the fallback: %q", report.Shell.Source)
	}
	if report.CI != "github-actions" {
		t.Fatalf("ci = %q", report.CI)
	}
	if !report.Container.Detected || report.Container.Runtime != "docker" {
		t.Fatalf("container = %+v", report.Container)
	}
	if report.Git == nil {
		t.Fatal("git was not detected")
	}
	if report.Git.Root != hostAbs(t, workdir) || report.Git.Branch != "feature/env" {
		t.Fatalf("git = %+v", report.Git)
	}
	// The remote carries a token; only the host may survive.
	if report.Git.RemoteHost != "github.com" {
		t.Fatalf("remote host = %q", report.Git.RemoteHost)
	}
	if strings.Contains(report.Summary(), "token") || strings.Contains(report.PromptBlock(), "token") {
		t.Fatal("credentials leaked into the report text")
	}
	if len(report.Ecosystems) != 1 || report.Ecosystems[0].Name != EcosystemGo {
		t.Fatalf("ecosystems = %+v", report.Ecosystems)
	}
	if got := PrimaryTestCommand(report.Ecosystems); got != "go test ./..." {
		t.Fatalf("test command = %q", got)
	}
	if !report.Has("git") || !report.Has("go") || !report.Has("rg") {
		t.Fatalf("tools = %+v", report.Tools)
	}
	if report.Has("docker") {
		t.Fatal("docker is not on PATH in this fixture")
	}
	if report.Version("go") != "1.26.7" || report.Version("rg") != "14.1.0" {
		t.Fatalf("versions = %q %q", report.Version("go"), report.Version("rg"))
	}
	if report.Resources.MemoryBytes != 16384000*1024 {
		t.Fatalf("memory = %d", report.Resources.MemoryBytes)
	}
	if report.Resources.DiskFreeBytes != 500000*1024 {
		t.Fatalf("disk = %d", report.Resources.DiskFreeBytes)
	}
	if !report.Proxy.HTTPS || report.Proxy.HTTP {
		t.Fatalf("proxy = %+v", report.Proxy)
	}
	if report.Offline {
		t.Fatal("offline must be off")
	}
	// The proxy host must not appear in the report at all.
	encoded, err := report.JSON()
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	if strings.Contains(string(encoded), "proxy.internal") {
		t.Fatal("proxy URL leaked into the JSON report")
	}
	if report.Locale != "en_US.UTF-8" {
		t.Fatalf("locale = %q", report.Locale)
	}
}

func TestProbeFastSkipsExec(t *testing.T) {
	env, workdir := linuxContainerMachine(t)
	opts := env.options(workdir)
	opts.Fast = true
	opts.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		t.Fatalf("fast probe must not run %s %v", name, args)
		return "", nil
	}
	report := Probe(context.Background(), opts)
	if !report.Fast {
		t.Fatal("report should record the fast mode")
	}
	if report.Kernel != "" || report.Resources.DiskFreeBytes != 0 || report.Resources.MemoryBytes != 0 {
		t.Fatalf("fast probe kept capacity data: %+v", report.Resources)
	}
	if report.Version("go") != "" {
		t.Fatalf("fast probe must not version tools: %q", report.Version("go"))
	}
	if !report.Has("go") || !report.Has("git") {
		t.Fatalf("fast probe must still resolve paths: %+v", report.Tools)
	}
	if report.Resources.CPUs != 8 {
		t.Fatalf("cpus = %d", report.Resources.CPUs)
	}
}

func TestProbeWithoutGitWarns(t *testing.T) {
	env := newFakeEnv()
	workdir := t.TempDir()
	env.paths["bash"] = "/bin/bash"
	env.envs["SHELL"] = "/bin/bash"
	report := Probe(context.Background(), env.options(workdir))
	if report.Git != nil {
		t.Fatalf("git should be nil: %+v", report.Git)
	}
	found := false
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "not inside a git repository") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", report.Warnings)
	}
}

func TestProbeOffline(t *testing.T) {
	env := newFakeEnv()
	env.envs["HARNESS_OFFLINE"] = "1"
	env.paths["bash"] = "/bin/bash"
	env.envs["SHELL"] = "/bin/bash"
	report := Probe(context.Background(), env.options(t.TempDir()))
	if !report.Offline {
		t.Fatal("offline flag was not picked up")
	}
	if !strings.Contains(report.PromptBlock(), "network: offline") {
		t.Fatalf("prompt block = %q", report.PromptBlock())
	}
}

func TestProbeGitWorktreeFile(t *testing.T) {
	env := newFakeEnv()
	workdir := "/repo"
	env.dirs[workdir] = true
	// git writes an absolute gitdir; on Windows that path has a drive.
	env.files[workdir+"/.git"] = "gitdir: " + hostAbs(t, "/main/.git/worktrees/repo") + "\n"
	env.files["/main/.git/worktrees/repo/HEAD"] = "41d3f0aabbccddeeff00112233445566778899aa\n"
	env.paths["bash"] = "/bin/bash"
	env.envs["SHELL"] = "/bin/bash"
	report := Probe(context.Background(), env.options(workdir))
	if report.Git == nil {
		t.Fatal("worktree was not detected")
	}
	if !report.Git.Detached || report.Git.Commit != "41d3f0aabbcc" {
		t.Fatalf("git = %+v", report.Git)
	}
	if report.Git.Root != hostAbs(t, workdir) {
		t.Fatalf("root = %q", report.Git.Root)
	}
}

func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://github.com/org/repo.git":                   "github.com",
		"https://user:{{PASSWORD_aa11bb22}}@github.com/x/y": "github.com",
		"git@github.com:org/repo.git":                       "github.com",
		"ssh://git@gitlab.example.com:2222/o/r.git":         "gitlab.example.com",
		"/local/path/repo":                                  "",
		"":                                                  "",
	}
	for input, want := range cases {
		if got := hostOf(input); got != want {
			t.Fatalf("hostOf(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPromptBlockIsBounded(t *testing.T) {
	env := newFakeEnv()
	workdir := "/w"
	env.dirs[workdir] = true
	// Every tool present, with a version.
	for _, spec := range toolSpecs {
		env.paths[spec.name] = "/bin/" + spec.name
		if len(spec.args) > 0 {
			env.runs[spec.name+" "+strings.Join(spec.args, " ")] = spec.name + " 1.2.3"
		}
	}
	env.files[workdir+"/go.mod"] = "module x\n"
	report := Probe(context.Background(), env.options(workdir))
	block := report.PromptBlock()
	if !strings.HasPrefix(block, "<environment>") || !strings.HasSuffix(block, "</environment>") {
		t.Fatalf("block = %q", block)
	}
	if strings.Count(block, "\n") > 8 {
		t.Fatalf("block grew to %d lines:\n%s", strings.Count(block, "\n"), block)
	}
	if len(block) > 1500 {
		t.Fatalf("block is %d bytes", len(block))
	}
	if !strings.Contains(block, "more") {
		t.Fatalf("long tool list should be elided:\n%s", block)
	}
	if strings.Contains(block, "missing:") {
		t.Fatalf("no tool is missing in this fixture:\n%s", block)
	}
}

func TestReportJSONRoundTrip(t *testing.T) {
	env, workdir := linuxContainerMachine(t)
	report := Probe(context.Background(), env.options(workdir))
	data, err := report.JSON()
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, key := range []string{"schema_version", "os", "arch", "shell", "container", "ecosystems", "tools", "proxy", "sandbox"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing key %q in %s", key, data)
		}
	}
}

func TestSummaryMentionsEverySection(t *testing.T) {
	env, workdir := linuxContainerMachine(t)
	summary := Probe(context.Background(), env.options(workdir)).Summary()
	for _, want := range []string{"environment:", "workdir:", "shell:", "isolation:", "resources:", "git:", "ecosystems:", "network:", "tools:", "2.43.0"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary lacks %q:\n%s", want, summary)
		}
	}
}

func TestInstallHintPerOS(t *testing.T) {
	if got := InstallHint("darwin", "rg"); got != "brew install ripgrep" {
		t.Fatalf("darwin rg hint = %q", got)
	}
	if got := InstallHint("linux", "pdftotext"); got != "apt-get install poppler" {
		t.Fatalf("linux pdftotext hint = %q", got)
	}
	if got := InstallHint("plan9", "rg"); got != "" {
		t.Fatalf("unknown os hint = %q", got)
	}
	if ToolNote("rg") == "" {
		t.Fatal("rg should explain what it unlocks")
	}
}

func TestProbeReportsExecutor(t *testing.T) {
	env, workdir := linuxContainerMachine(t)
	opts := env.options(workdir)
	opts.Executor = func() (ExecutorInfo, bool) {
		return ExecutorInfo{Backend: "ssh", Workspace: "/tmp/auto-harness-x", Shell: true, Argv: true, Files: true, Network: "remote"}, true
	}
	report := Probe(context.Background(), opts)
	if report.Executor == nil || report.Executor.Backend != "ssh" {
		t.Fatalf("executor = %+v", report.Executor)
	}
	if !strings.Contains(report.Summary(), "executor:  ssh") {
		t.Fatalf("summary = %q", report.Summary())
	}
	if !strings.Contains(report.PromptBlock(), "executor: ssh (shell, argv, files, network=remote)") {
		t.Fatalf("prompt = %q", report.PromptBlock())
	}
	// No executor reported means no section, not an empty one.
	opts.Executor = func() (ExecutorInfo, bool) { return ExecutorInfo{}, false }
	if Probe(context.Background(), opts).Executor != nil {
		t.Fatal("a declined executor must not produce a section")
	}
}

// TestProbeWindowsSkipsUnixOnlyChecks covers the portability path: no /proc, no
// container markers, and a cmd.exe shell instead of bash.
func TestProbeWindowsSkipsUnixOnlyChecks(t *testing.T) {
	env := newFakeEnv()
	env.paths["cmd.exe"] = `C:\Windows\System32\cmd.exe`
	env.envs["SHELL"] = `C:\Program Files\Git\bin\bash.exe`
	opts := env.options(`C:\work`)
	opts.GOOS = "windows"
	report := Probe(context.Background(), opts)
	if report.Shell.Name != "cmd.exe" {
		t.Fatalf("shell = %+v", report.Shell)
	}
	if report.Container.Detected {
		t.Fatalf("container detection must not read unix paths on windows: %+v", report.Container)
	}
	if report.Kernel != "" {
		t.Fatalf("kernel = %q", report.Kernel)
	}
	// The default sandbox on a platform without one is reported as none, and
	// the warning says so.
	if report.Sandbox != "none" {
		t.Fatalf("sandbox = %q", report.Sandbox)
	}
}

// hostAbs is path as the probe reports it: absolute by the host's rules.
func hostAbs(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
