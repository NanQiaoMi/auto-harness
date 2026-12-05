//go:build windows

package executor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLocalStopEndsTheWholeTreeOnWindows verifies Stop ends the program
// cmd.exe started, not just cmd.exe. ping is a child of the cmd.exe /C
// wrapper and inherits the log file; if it outlived Stop, Wait would not
// return and the log could not be removed ("being used by another
// process").
func TestLocalStopEndsTheWholeTreeOnWindows(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "out.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	ex := NewLocal(dir)
	defer ex.Close()

	p, err := ex.StartProcess(context.Background(), Command{Command: "ping -n 60 127.0.0.1"}, log)
	if err != nil {
		t.Fatal(err)
	}
	// Give cmd.exe time to start ping, so the test is about the child.
	time.Sleep(500 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	code, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if code != -1 {
		t.Fatalf("exit code = %d, want -1 for a killed process", code)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatalf("the log is still held after Stop: %v", err)
	}
}

// TestLocalRunTimeoutEndsTheWholeTreeOnWindows verifies a timed-out Run
// returns promptly: the job ends ping, so nothing holds the output pipe
// until WaitDelay.
func TestLocalRunTimeoutEndsTheWholeTreeOnWindows(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := ex.Run(ctx, Command{Command: "ping -n 60 127.0.0.1"}); err == nil {
		t.Fatal("a timed-out run reported success")
	}
	if elapsed := time.Since(start); elapsed > waitDelay/2+500*time.Millisecond {
		t.Fatalf("run took %s after its timeout; the child outlived the kill", elapsed)
	}
}
