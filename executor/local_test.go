package executor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLocalRunReportsOutputAndExitCode(t *testing.T) {
	requirePOSIXShell(t, "the fixture runs `printf` and `echo …; exit 7`")
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	res, err := ex.Run(context.Background(), Command{Command: "printf hello"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "hello" || res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}

	res, err = ex.Run(context.Background(), Command{Command: "echo bad >&2; exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 || !strings.Contains(res.Output, "bad") {
		t.Fatalf("failing result = %+v", res)
	}
}

func TestLocalFilesAndStat(t *testing.T) {
	root := t.TempDir()
	ex := NewLocal(root)
	defer ex.Close()

	path := filepath.Join(root, "nested", "a.txt")
	if err := ex.WriteFile(context.Background(), path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ex.ReadFile(context.Background(), path)
	if err != nil || string(data) != "hello" {
		t.Fatalf("read = %q, %v", data, err)
	}
	info, err := ex.Stat(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir || info.Size != 5 {
		t.Fatalf("stat = %+v", info)
	}
	// Windows has no POSIX mode: Go reports 0666 whatever was asked for, so the
	// bits are checked only where they exist (docs/security.md §7).
	if runtime.GOOS != "windows" && info.Mode.Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode.Perm())
	}

	if _, err := ex.Stat(context.Background(), filepath.Join(root, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing stat error = %v", err)
	}
}

func TestLocalRunHonorsWorkdir(t *testing.T) {
	requirePOSIXShell(t, "the fixture runs `pwd`")
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	ex := NewLocal(root)
	defer ex.Close()

	res, err := ex.Run(context.Background(), Command{Command: "pwd", Workdir: sub})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Output) != sub {
		t.Fatalf("pwd = %q, want %q", res.Output, sub)
	}
}

func TestLocalCancellationReturnsPromptly(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ex.Run(ctx, Command{Command: "sleep 10"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
}

func TestClosedExecutorRejectsWork(t *testing.T) {
	ex := NewLocal(t.TempDir())
	if err := ex.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.Run(context.Background(), Command{Command: "true"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("run error = %v, want ErrClosed", err)
	}
	if _, err := ex.ReadFile(context.Background(), "x"); !errors.Is(err, ErrClosed) {
		t.Fatalf("read error = %v, want ErrClosed", err)
	}
}

func TestLocalRunArgvPassesArgumentsVerbatim(t *testing.T) {
	ex := NewLocal(t.TempDir())
	defer ex.Close()

	res, err := ex.RunArgv(context.Background(), []string{"printf", "%s", "a; echo b $(id) `date`"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "a; echo b $(id) `date`" {
		t.Fatalf("argv was reinterpreted by a shell: %q", res.Output)
	}

	res, err = ex.RunArgv(context.Background(), []string{"sh", "-c", "exit 3"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit code = %d", res.ExitCode)
	}
	if _, err := ex.RunArgv(context.Background(), nil, ""); err == nil {
		t.Fatal("an empty argv was accepted")
	}
}

func TestLocalWriteFileLeavesNoTempFile(t *testing.T) {
	root := t.TempDir()
	ex := NewLocal(root)
	defer ex.Close()
	path := filepath.Join(root, "a.txt")
	if err := ex.WriteFile(context.Background(), path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ex.WriteFile(context.Background(), path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "a.txt" {
		t.Fatalf("entries = %v", entries)
	}
	if data, _ := os.ReadFile(path); string(data) != "two" {
		t.Fatalf("content = %q", data)
	}
}
