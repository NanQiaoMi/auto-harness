package executor

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// TestDockerStartProcessRoundTrip verifies a background docker exec
// reports output and exit code through the fake CLI.
func TestDockerStartProcessRoundTrip(t *testing.T) {
	ex, _ := newFakeDocker(t)
	defer ex.Close()

	var out bytes.Buffer
	p, err := ex.StartProcess(context.Background(),
		Command{Command: "echo hello; sleep 0.05; exit 5"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != 5 {
		t.Fatalf("exit code = %d, want 5", code)
	}
	if !strings.Contains(out.String(), "hello") {
		t.Fatalf("output = %q", out.String())
	}
	log := readHelperLog(t)
	if !strings.Contains(log, "AH_RUN_ID=ah-") {
		t.Fatalf("background run has no marker:\n%s", log)
	}
	if !strings.Contains(log, "exec\x1f-w") {
		t.Fatalf("docker exec not recorded:\n%s", log)
	}
}

// TestDockerStopReportsStoppedWhenContainerSideEndsFirst pins the order
// Stop relies on: the marker scan ends the container-side command, and
// the docker CLI then exits with 143 on its own before its process group
// is signalled. That is still a stopped process, so Wait reports -1, not
// the CLI's code.
func TestDockerStopReportsStoppedWhenContainerSideEndsFirst(t *testing.T) {
	// The fake container is the host, and the marker scan reads
	// /proc/<pid>/environ: without /proc nothing is killed container-side
	// and the case under test never happens.
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("the marker scan needs /proc")
	}
	ex, _ := newFakeDocker(t)
	defer ex.Close()
	t.Setenv("AH_DOCKER_HELPER_CONTAINER_EXIT", "1")

	p, err := ex.StartProcess(context.Background(), Command{Command: "sleep 30"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != -1 {
		t.Fatalf("exit code = %d, want -1 for a stopped process", code)
	}
}

// TestDockerStopProcess verifies stopping ends the CLI session and the
// container side.
func TestDockerStopProcess(t *testing.T) {
	ex, _ := newFakeDocker(t)
	defer ex.Close()

	p, err := ex.StartProcess(context.Background(), Command{Command: "sleep 30"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("stop took %s", elapsed)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != -1 {
		t.Fatalf("exit code = %d, want -1", code)
	}
	// The stop script scans the container's /proc by marker before the
	// CLI is killed.
	log := readHelperLog(t)
	if !strings.Contains(log, "AH_RUN_ID=$1") {
		t.Fatalf("stop scan not recorded:\n%s", log)
	}
}
