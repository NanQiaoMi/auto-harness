package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// TestNotifySessionChangeStopsAndRepointsProcesses verifies a session
// switch stops the old session's processes and puts new logs with the
// new session.
func TestNotifySessionChangeStopsAndRepointsProcesses(t *testing.T) {
	dir := t.TempDir()
	sess, err := session.New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ex := executor.NewLocal(t.TempDir())
	defer ex.Close()
	mgr := tools.NewProcessManager(ex, filepath.Join(dir, "artifacts", sess.Meta.ID, "processes"))
	defer mgr.Close()

	rt := &Runtime{
		Config:    &config.Config{SessionDir: dir},
		Session:   sess,
		processes: mgr,
	}
	if _, err := mgr.Start(context.Background(), "sleep 30", ""); err != nil {
		t.Fatal(err)
	}

	next, err := session.New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	rt.NotifySessionChange(next)

	if list := mgr.List(); len(list) != 0 {
		t.Fatalf("process table after a session change = %+v", list)
	}
	info, err := mgr.Start(context.Background(), "echo hi", "")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "artifacts", next.Meta.ID, "processes")
	if !strings.HasPrefix(info.LogPath, want+string(filepath.Separator)) {
		t.Fatalf("log path = %s, want under %s", info.LogPath, want)
	}
}
