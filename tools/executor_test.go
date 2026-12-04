package tools

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

// fakeContainerExecutor maps /workspace onto a host temp directory. It
// is an executor.Executor with Docker's path namespace, so the tool
// path policy and the executor plumbing are tested without a daemon.
type fakeContainerExecutor struct {
	root string
	run  func(req executor.Command) (executor.Result, error)
}

func (f *fakeContainerExecutor) Name() string      { return executor.BackendDocker }
func (f *fakeContainerExecutor) Workspace() string { return "/workspace" }

func (f *fakeContainerExecutor) hostPath(path string) string {
	if path == "/workspace" {
		return f.root
	}
	if strings.HasPrefix(path, "/workspace/") {
		return filepath.Join(f.root, strings.TrimPrefix(path, "/workspace/"))
	}
	return path
}

func (f *fakeContainerExecutor) Run(_ context.Context, req executor.Command) (executor.Result, error) {
	if f.run != nil {
		return f.run(req)
	}
	return executor.Result{}, nil
}

func (f *fakeContainerExecutor) ReadFile(_ context.Context, path string) ([]byte, error) {
	return os.ReadFile(f.hostPath(path))
}

func (f *fakeContainerExecutor) WriteFile(_ context.Context, path string, data []byte, mode fs.FileMode) error {
	path = f.hostPath(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

func (f *fakeContainerExecutor) Stat(_ context.Context, path string) (executor.FileInfo, error) {
	info, err := os.Stat(f.hostPath(path))
	if err != nil {
		return executor.FileInfo{}, err
	}
	return executor.FileInfo{
		Path:    path,
		Size:    info.Size(),
		Mode:    info.Mode(),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
	}, nil
}

func (f *fakeContainerExecutor) Close() error { return nil }

func TestExecutorFileToolsUseContainerPaths(t *testing.T) {
	root := t.TempDir()
	ex := &fakeContainerExecutor{root: root}

	write := NewWriteToolWithExecutor(ex, "/workspace")
	read := NewReadToolWithExecutor(ex, "/workspace")
	edit := NewEditToolWithExecutor(ex, "/workspace")

	res := execTool(t, write, `{"path":"sub/a.txt","content":"line1\nline2\n"}`)
	if res.IsError || !strings.Contains(res.Content, "/workspace/sub/a.txt") {
		t.Fatalf("write = %+v", res)
	}
	if data, err := os.ReadFile(filepath.Join(root, "sub", "a.txt")); err != nil || string(data) != "line1\nline2\n" {
		t.Fatalf("host file = %q, %v", data, err)
	}

	res = execTool(t, read, `{"path":"sub/a.txt"}`)
	if res.IsError || !strings.Contains(res.Content, "line2") {
		t.Fatalf("read = %+v", res)
	}
	res = execTool(t, read, `{"path":"sub/a.txt"}`)
	if !strings.HasPrefix(res.Content, "unchanged:") {
		t.Fatalf("second read = %q, want unchanged", res.Content)
	}

	res = execTool(t, edit, `{"path":"sub/a.txt","old_string":"line2","new_string":"changed"}`)
	if res.IsError {
		t.Fatalf("edit = %+v", res)
	}
	res = execTool(t, read, `{"path":"sub/a.txt"}`)
	if res.IsError || !strings.Contains(res.Content, "changed") {
		t.Fatalf("read after edit = %+v", res)
	}
}

func TestExecutorFileToolsRejectHostPaths(t *testing.T) {
	ex := &fakeContainerExecutor{root: t.TempDir()}
	read := NewReadToolWithExecutor(ex, "/workspace")
	res := execTool(t, read, `{"path":"/etc/passwd"}`)
	if !res.IsError || !strings.Contains(res.Content, "outside") {
		t.Fatalf("outside read = %+v", res)
	}
	write := NewWriteToolWithExecutor(ex, "/workspace")
	res = execTool(t, write, `{"path":"../escape.txt","content":"no"}`)
	if !res.IsError || !strings.Contains(res.Content, "outside") {
		t.Fatalf("outside write = %+v", res)
	}
	// A host path from a Windows model or user names nothing in the
	// container; it must be refused, not joined under the mount.
	res = execTool(t, read, `{"path":"C:\\Users\\me\\a.txt"}`)
	if !res.IsError || !strings.Contains(res.Content, "outside") {
		t.Fatalf("drive-letter read = %+v", res)
	}
}

func TestResolveContainerPathIsPOSIX(t *testing.T) {
	cases := map[string]string{
		"sub/a.txt":            "/workspace/sub/a.txt",
		`sub\a.txt`:            "/workspace/sub/a.txt",
		"/workspace/sub/a.txt": "/workspace/sub/a.txt",
		"./sub/../b":           "/workspace/b",
	}
	for input, want := range cases {
		got, err := resolveContainerPath("/workspace", input)
		if err != nil || got != want {
			t.Errorf("resolveContainerPath(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestExecutorReadReturnsImages(t *testing.T) {
	root := t.TempDir()
	im := image.NewRGBA(image.Rect(0, 0, 4, 4))
	im.Set(0, 0, color.RGBA{G: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pic.png"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := &fakeContainerExecutor{root: root}
	read := NewReadToolWithExecutor(ex, "/workspace")

	res := execTool(t, read, `{"path":"pic.png"}`)
	if res.IsError || len(res.Images) != 1 {
		t.Fatalf("image read = %+v", res)
	}
	if res.Images[0].MediaType != "image/png" || res.Images[0].ByteSize != buf.Len() {
		t.Fatalf("image = %+v", res.Images[0])
	}
}

func TestBashToolUsesExecutor(t *testing.T) {
	var got executor.Command
	ex := &fakeContainerExecutor{
		root: t.TempDir(),
		run: func(req executor.Command) (executor.Result, error) {
			got = req
			return executor.Result{Output: "hello\n"}, nil
		},
	}
	if err := os.MkdirAll(filepath.Join(ex.root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	tool := NewBashToolWithExecutor(ex, "/workspace")

	res := execTool(t, tool, `{"command":"pwd","workdir":"sub"}`)
	if res.IsError || res.Content != "hello\n" {
		t.Fatalf("result = %+v", res)
	}
	if got.Command != "pwd" || got.Workdir != "/workspace/sub" {
		t.Fatalf("executor request = %+v", got)
	}

	ex.run = func(req executor.Command) (executor.Result, error) {
		return executor.Result{Output: "", ExitCode: 3}, nil
	}
	res = execTool(t, tool, `{"command":"false"}`)
	if !res.IsError || res.ExitCode != 3 || !strings.Contains(res.Content, "exit status 3") {
		t.Fatalf("failing result = %+v", res)
	}
}

func TestBashToolExecutorErrorIsReported(t *testing.T) {
	ex := &fakeContainerExecutor{
		root: t.TempDir(),
		run: func(req executor.Command) (executor.Result, error) {
			return executor.Result{}, fmt.Errorf("daemon unavailable")
		},
	}
	tool := NewBashToolWithExecutor(ex, "/workspace")
	res := execTool(t, tool, `{"command":"true"}`)
	if !res.IsError || !strings.Contains(res.Content, "daemon unavailable") {
		t.Fatalf("result = %+v", res)
	}
}
