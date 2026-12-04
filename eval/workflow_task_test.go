package eval

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestWorkflowTaskRunsOffline runs a workflow task end to end: the harness
// binary is built, the runner spawns `harness workflow run`, and the checks
// inspect the workspace the workflow wrote.
//
// It is the proof that "a workflow as an eval task" is not a flag with no
// wiring: no model is involved, so a failure here is a failure of the harness.
func TestWorkflowTaskRunsOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the harness binary; skipped in -short")
	}
	// The fixture workflow runs `printf … > artifact.txt` and `grep -q`,
	// and checks of type "command" run through the harness's platform
	// shell. Windows has cmd.exe, where neither command exists, so the
	// run would fail on the fixture rather than on the wiring this test
	// is about.
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell: the workflow fixture runs printf and grep through the harness shell")
	}
	moduleRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "harness")
	build := exec.Command("go", "build", "-o", binary, "./cmd/harness")
	build.Dir = moduleRoot
	build.Env = os.Environ()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var progress bytes.Buffer
	report, err := RunSuite(ctx, Options{
		Dir:           filepath.Join(moduleRoot, "evals", "workflow-core"),
		HarnessPath:   binary,
		Out:           &progress,
		Parallel:      1,
		KeepWorkspace: false,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, progress.String())
	}
	if report.Summary.Tasks != 1 || report.Summary.Passed != 1 {
		t.Fatalf("summary = %+v\n%s", report.Summary, progress.String())
	}
	for _, result := range report.Runs {
		if !result.Success {
			t.Fatalf("run = %+v checks = %+v\n%s", result, result.Checks, progress.String())
		}
	}
}
