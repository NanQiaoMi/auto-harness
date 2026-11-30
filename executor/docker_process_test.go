package executor

import (
	"bytes"
	"context"
	"io"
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
