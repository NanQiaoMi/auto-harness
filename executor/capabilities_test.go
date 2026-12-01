package executor

import (
	"strings"
	"testing"
)

func TestCapabilitiesPerBackend(t *testing.T) {
	local := CapabilitiesOf(NewLocal(t.TempDir()))
	if !local.Shell || !local.Argv || !local.Files || !local.Processes || local.Network != "host" {
		t.Fatalf("local = %+v", local)
	}
	if missing := local.Missing("shell", "processes"); len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}

	docker := CapabilitiesOf(&Docker{cfg: Config{Network: "bridge"}})
	if !docker.Processes || docker.Network != "bridge" {
		t.Fatalf("docker = %+v", docker)
	}

	ssh := CapabilitiesOf(&SSH{cfg: Config{SSHHost: "h"}, remoteRoot: "/tmp/x"})
	if !ssh.Shell || !ssh.Argv || !ssh.Files {
		t.Fatalf("ssh = %+v", ssh)
	}
	// Background processes over ssh would outlive the executor; the matrix
	// says so instead of failing at the first `process start`.
	if ssh.Processes {
		t.Fatalf("ssh processes = %+v", ssh)
	}
	if missing := ssh.Missing("processes"); len(missing) != 1 || missing[0] != "processes" {
		t.Fatalf("missing = %v", missing)
	}
	if missing := ssh.Missing("teleport"); len(missing) != 1 || missing[0] != "teleport" {
		t.Fatalf("an unknown capability must be reported: %v", missing)
	}
}

func TestCapabilitiesOfNilAndUnknown(t *testing.T) {
	if info := CapabilitiesOf(nil); info.Backend != "none" || info.Shell {
		t.Fatalf("nil = %+v", info)
	}
}

func TestCapabilitiesRenderInMissingList(t *testing.T) {
	caps := Capabilities{Backend: BackendSSH, Shell: true}
	joined := strings.Join(caps.Missing("argv", "files"), ",")
	if joined != "argv,files" {
		t.Fatalf("joined = %q", joined)
	}
}
