package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func TestLoadVerificationAutoDetectsProject(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "go.mod"), []byte("module example.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs []string
	setup, err := loadVerification(
		&config.Config{Verification: &config.VerificationConfig{AutoDetect: true}},
		workdir, ext.NewBus(), tools.NewRegistry(), nil,
		func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if setup == nil {
		t.Fatal("verification was not installed")
	}
	t.Cleanup(setup.Close)
	commands := setup.verifier.Commands()
	if len(commands) != 1 || commands[0].Command != "go test ./..." {
		t.Fatalf("commands = %#v", commands)
	}
	if len(logs) == 0 || !strings.Contains(logs[0], "auto-detected") {
		t.Errorf("logs = %#v", logs)
	}
}

func TestLoadVerificationDisabled(t *testing.T) {
	tests := []struct {
		name string
		cfg  *config.Config
	}{
		{"no block", &config.Config{}},
		{"explicitly disabled", &config.Config{Verification: &config.VerificationConfig{
			Enabled: boolPointer(false),
		}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setup, err := loadVerification(test.cfg, t.TempDir(), ext.NewBus(), tools.NewRegistry(), nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if setup != nil {
				t.Fatal("a disabled verification block produced a setup")
			}
		})
	}
}

func TestLoadVerificationNoDetectedProject(t *testing.T) {
	var logs []string
	setup, err := loadVerification(
		&config.Config{Verification: &config.VerificationConfig{AutoDetect: true}},
		t.TempDir(), ext.NewBus(), tools.NewRegistry(), nil,
		func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		t.Fatal("an empty project produced a setup")
	}
	if len(logs) == 0 || !strings.Contains(logs[0], "no supported project") {
		t.Errorf("logs = %#v", logs)
	}
}

func TestLoadVerificationRejectsBadConfig(t *testing.T) {
	_, err := loadVerification(
		&config.Config{Verification: &config.VerificationConfig{Mode: "later", AutoDetect: true}},
		t.TempDir(), ext.NewBus(), tools.NewRegistry(), nil, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("error = %v", err)
	}
}

func boolPointer(value bool) *bool { return &value }
