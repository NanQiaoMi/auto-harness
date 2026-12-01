package runtime

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/envprobe"
	"github.com/NanQiaoMi/auto-harness/executor"
)

// fakeProbe builds a probe constructor for a fixed machine description, so
// the test does not inherit the machine it runs on.
func fakeProbe(t *testing.T, workdir string) func(string) envprobe.Options {
	t.Helper()
	return func(dir string) envprobe.Options {
		return envprobe.Options{
			Workdir:  workdir,
			Fast:     true,
			GOOS:     "linux",
			GOARCH:   "amd64",
			CPUs:     4,
			Getenv:   func(string) string { return "" },
			Environ:  func() []string { return nil },
			LookPath: func(name string) (string, error) { return "/bin/" + name, nil },
			ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
			Stat:     func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			Run: func(context.Context, string, ...string) (string, error) {
				t.Fatalf("the prompt probe must not run commands")
				return "", nil
			},
		}
	}
}

func TestEnvironmentPromptBlockIsInjected(t *testing.T) {
	cfg := &config.Config{}
	setup := loadEnvironmentWith(context.Background(), cfg, "/work", fakeProbe(t, "/work"))
	block := setup.promptBlock()
	if !strings.HasPrefix(block, "\n\n<environment>") {
		t.Fatalf("block = %q", block)
	}
	if !strings.Contains(block, "os: linux/amd64") {
		t.Fatalf("block lacks the platform: %q", block)
	}
	if !strings.HasSuffix(block, "</environment>") {
		t.Fatalf("block = %q", block)
	}
}

func TestEnvironmentPromptIsStable(t *testing.T) {
	cfg := &config.Config{}
	constructor := fakeProbe(t, "/work")
	first := loadEnvironmentWith(context.Background(), cfg, "/work", constructor).promptBlock()
	second := loadEnvironmentWith(context.Background(), cfg, "/work", constructor).promptBlock()
	if first == "" || first != second {
		t.Fatalf("blocks differ:\n%s\n---\n%s", first, second)
	}
}

func TestEnvironmentPromptCanBeDisabled(t *testing.T) {
	off := false
	cfg := &config.Config{Environment: &config.EnvironmentConfig{Prompt: &off}}
	setup := loadEnvironmentWith(context.Background(), cfg, "/work", fakeProbe(t, "/work"))
	if block := setup.promptBlock(); block != "" {
		t.Fatalf("disabled block = %q", block)
	}
}

func TestEnvironmentRejectsBadBudget(t *testing.T) {
	cfg := &config.Config{Environment: &config.EnvironmentConfig{ProbeSeconds: 999}}
	setup := loadEnvironmentWith(context.Background(), cfg, "/work", fakeProbe(t, "/work"))
	if block := setup.promptBlock(); block != "" {
		t.Fatalf("an invalid budget must not produce a block: %q", block)
	}
}

func TestEnvironmentReportExposed(t *testing.T) {
	cfg := &config.Config{}
	setup := loadEnvironmentWith(context.Background(), cfg, "/work", fakeProbe(t, "/work"))
	report := setup.Report()
	if report.OS != "linux" || report.Resources.CPUs != 4 {
		t.Fatalf("report = %+v", report)
	}
	if report.SchemaVersion != envprobe.SchemaVersion {
		t.Fatalf("schema = %d", report.SchemaVersion)
	}
}

func TestNilEnvironmentSetupIsHarmless(t *testing.T) {
	var setup *environmentSetup
	if block := setup.promptBlock(); block != "" {
		t.Fatalf("block = %q", block)
	}
	if report := setup.Report(); report.OS != "" {
		t.Fatalf("report = %+v", report)
	}
}

func TestEnvironmentIncludesTheExecutor(t *testing.T) {
	cfg := &config.Config{}
	exec := executor.NewLocal("/work")
	defer exec.Close()
	setup := loadEnvironment(context.Background(), cfg, "/work", exec)
	block := setup.promptBlock()
	if !strings.Contains(block, "executor: local") {
		t.Fatalf("block = %q", block)
	}
	if !strings.Contains(block, "processes") {
		t.Fatalf("the local backend should advertise processes: %q", block)
	}
}

func TestRemoteEnvironmentPromptNamesTheBackend(t *testing.T) {
	local := executor.NewLocal("/work")
	defer local.Close()
	if got := remoteEnvironmentPrompt(local, &config.Config{}); got != "" {
		t.Fatalf("a local run needs no remote paragraph: %q", got)
	}
	// An ssh executor is recognised by its name; the prompt must say so
	// without pretending the workspace is a host path.
	ssh := &fakeRemoteExecutor{name: "ssh", host: "tester@example.test", workspace: "/tmp/auto-harness-x"}
	prompt := remoteEnvironmentPrompt(ssh, &config.Config{})
	for _, want := range []string{"remote host tester@example.test", "/tmp/auto-harness-x", "copied back"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q: %s", want, prompt)
		}
	}
}

// fakeRemoteExecutor implements just enough of executor.Executor for the
// prompt helper.
type fakeRemoteExecutor struct {
	name      string
	host      string
	workspace string
}

func (f *fakeRemoteExecutor) Name() string      { return f.name }
func (f *fakeRemoteExecutor) Workspace() string { return f.workspace }
func (f *fakeRemoteExecutor) RemoteHost() string {
	return f.host
}
func (f *fakeRemoteExecutor) Run(context.Context, executor.Command) (executor.Result, error) {
	return executor.Result{}, nil
}
func (f *fakeRemoteExecutor) ReadFile(context.Context, string) ([]byte, error) { return nil, nil }
func (f *fakeRemoteExecutor) WriteFile(context.Context, string, []byte, os.FileMode) error {
	return nil
}
func (f *fakeRemoteExecutor) Stat(context.Context, string) (executor.FileInfo, error) {
	return executor.FileInfo{}, nil
}
func (f *fakeRemoteExecutor) Close() error { return nil }
