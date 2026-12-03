package executor

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// TestLocalStartProcessStreamsOutputAndExit verifies a background
// command reports its merged output and exit code.
func TestLocalStartProcessStreamsOutputAndExit(t *testing.T) {
	requirePOSIXShell(t, "the fixture runs `echo …; exit 3` through the shell")
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	var out bytes.Buffer
	p, err := ex.StartProcess(context.Background(),
		Command{Command: "echo hello; echo oops >&2; exit 3"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
	text := out.String()
	if !strings.Contains(text, "hello") || !strings.Contains(text, "oops") {
		t.Fatalf("output = %q, want both streams", text)
	}
}

// TestLocalStopEndsProcessGroup verifies Stop terminates a running
// command and is safe to call twice.
func TestLocalStopEndsProcessGroup(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	p, err := ex.StartProcess(context.Background(), Command{Command: "sleep 30"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if p.PID() <= 0 {
		t.Fatalf("pid = %d", p.PID())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stop took %s", elapsed)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != -1 {
		t.Fatalf("exit code = %d, want -1 for a killed process", code)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}

// TestLocalProcessOutlivesStartContext verifies cancelling the start
// context does not stop the background command.
func TestLocalProcessOutlivesStartContext(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	ctx, cancel := context.WithCancel(context.Background())
	p, err := ex.StartProcess(ctx, Command{Command: "sleep 30"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := p.Stop(stopCtx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != -1 {
		t.Fatalf("exit code = %d, want -1: the cancelled start context still stopped the process", code)
	}
}

// TestLocalStopAfterExitIsNoop verifies Stop on an exited process
// changes nothing.
func TestLocalStopAfterExitIsNoop(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	p, err := ex.StartProcess(context.Background(), Command{Command: "exit 0"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := p.Wait(); err != nil || code != 0 {
		t.Fatalf("wait = %d, %v", code, err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
