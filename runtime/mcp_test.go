package runtime

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// TestConnectMCPServersRunsConcurrently proves the startup win: the connections
// overlap instead of running one by one.
//
// The proof is a barrier, not a stopwatch: every connector reports in and waits
// until all of them have started. Sequential code deadlocks here and fails on
// the timeout; concurrent code passes immediately.
func TestConnectMCPServersRunsConcurrently(t *testing.T) {
	configs := []mcp.ServerConfig{
		{Name: "a", Command: "true"}, {Name: "b", Command: "true"}, {Name: "c", Command: "true"},
	}
	var started atomic.Int32
	release := make(chan struct{})
	connector := func(ctx context.Context, manager *mcp.Manager, cfg mcp.ServerConfig) error {
		if started.Add(1) == int32(len(configs)) {
			close(release)
		}
		select {
		case <-release:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("connectors did not overlap")
		}
	}
	manager := mcp.NewManager(tools.NewRegistry())
	failures := connectMCPServers(context.Background(), manager, configs, connector)
	if len(failures) != 0 {
		t.Fatalf("errors = %v", failures)
	}
	if got := started.Load(); got != int32(len(configs)) {
		t.Fatalf("started = %d", got)
	}
}

// TestConnectMCPServersCollectsErrors keeps a broken server from taking the
// others with it.
func TestConnectMCPServersCollectsErrors(t *testing.T) {
	configs := []mcp.ServerConfig{{Name: "ok", Command: "true"}, {Name: "bad", Command: "true"}}
	connector := func(ctx context.Context, manager *mcp.Manager, cfg mcp.ServerConfig) error {
		if cfg.Name == "bad" {
			return errors.New("handshake failed")
		}
		return nil
	}
	manager := mcp.NewManager(tools.NewRegistry())
	failures := connectMCPServers(context.Background(), manager, configs, connector)
	if len(failures) != 1 || failures["bad"] == nil {
		t.Fatalf("errors = %v", failures)
	}
	if failures := connectMCPServers(context.Background(), manager, nil, connector); len(failures) != 0 {
		t.Fatalf("empty = %v", failures)
	}
}
