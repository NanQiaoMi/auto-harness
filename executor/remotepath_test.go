package executor

import "testing"

// The remote rule must give the same answer on every host: these cases
// run on macOS and Linux too, so a Windows-only regression (filepath
// treating "/workspace" as relative, joining with backslashes) shows up
// without a Windows runner.
func TestResolveRemotePath(t *testing.T) {
	cases := []struct {
		root, value, want string
		ok                bool
	}{
		{"/workspace", "", "/workspace", true},
		{"/workspace", "/workspace", "/workspace", true},
		{"/workspace", "/workspace/a", "/workspace/a", true},
		{"/workspace", "sub/a.txt", "/workspace/sub/a.txt", true},
		{"/workspace", `sub\a.txt`, "/workspace/sub/a.txt", true},
		{"/workspace", `\workspace\sub\a.txt`, "/workspace/sub/a.txt", true},
		{"/workspace/", "./a/../b", "/workspace/b", true},
		{`\workspace`, "a", "/workspace/a", true},
		{"/", "etc/x", "/etc/x", true},
		{"/", "/etc/x", "/etc/x", true},
		{"/workspace", "/etc/passwd", "", false},
		{"/workspace", "../escape.txt", "", false},
		{"/workspace", `..\escape.txt`, "", false},
		{"/workspace", "/workspace-other/a", "", false},
		{"/workspace", "/workspace/../etc", "", false},
		{"/workspace", `C:\Users\me\a.txt`, "", false},
		{"/workspace", "c:/x", "", false},
		{"/workspace", "C:", "", false},
		{"/workspace", `\\server\share\a`, "", false},
		{"/workspace", "a\x00b", "", false},
	}
	for _, tc := range cases {
		got, ok := ResolveRemotePath(tc.root, tc.value)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ResolveRemotePath(%q, %q) = %q, %v; want %q, %v", tc.root, tc.value, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIsRemoteAbs(t *testing.T) {
	for value, want := range map[string]bool{
		"/workspace":   true,
		`\workspace`:   true,
		"/":            true,
		"workspace":    false,
		"./workspace":  false,
		`C:\workspace`: false,
		"C:/workspace": false,
	} {
		if got := IsRemoteAbs(value); got != want {
			t.Errorf("IsRemoteAbs(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestRemoteRel(t *testing.T) {
	cases := []struct {
		root, target, want string
		ok                 bool
	}{
		{"/workspace", "/workspace", ".", true},
		{"/workspace", "/workspace/a/b", "a/b", true},
		{"/", "/a/b", "a/b", true},
		{"/workspace", "/workspace2/a", "", false},
		{"/workspace", "/etc", "", false},
	}
	for _, tc := range cases {
		got, ok := RemoteRel(tc.root, tc.target)
		if ok != tc.ok || got != tc.want {
			t.Errorf("RemoteRel(%q, %q) = %q, %v; want %q, %v", tc.root, tc.target, got, ok, tc.want, tc.ok)
		}
	}
}
