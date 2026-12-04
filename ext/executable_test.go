package ext

import (
	"io/fs"
	"testing"
)

// These run on every host: the Windows rule is a pure function of the
// name and PATHEXT, so a regression shows up without a Windows runner.
func TestExecutableForWindowsUsesExtension(t *testing.T) {
	cases := []struct {
		path, pathext string
		mode          fs.FileMode
		want          bool
	}{
		{`C:\p\tool.exe`, "", 0o666, true},
		{`C:\p\tool.EXE`, "", 0o666, true},
		{`C:\p\tool.cmd`, "", 0o666, true},
		{`C:\p\tool.bat`, "", 0o666, true},
		{`C:\p\tool`, "", 0o777, false},
		{`C:\p\tool.sh`, "", 0o777, false},
		{`C:\p\plugin.py`, "", 0o666, false},
		{`C:\p\plugin.py`, ".COM;.EXE;.PY", 0o666, true},
		{`C:\p\tool.exe`, ".COM;.BAT", 0o666, false},
	}
	for _, tc := range cases {
		if got := executableFor("windows", tc.path, tc.mode, tc.pathext); got != tc.want {
			t.Errorf("windows %q (PATHEXT %q) = %v, want %v", tc.path, tc.pathext, got, tc.want)
		}
	}
}

func TestExecutableForUnixUsesModeBits(t *testing.T) {
	if !executableFor("linux", "/p/tool", 0o755, "") {
		t.Error("0755 must be executable on unix")
	}
	if executableFor("darwin", "/p/tool.exe", 0o644, "") {
		t.Error("an .exe name without the bit must not be executable on unix")
	}
}

func TestResolveForAddsWindowsExtension(t *testing.T) {
	present := map[string]bool{`C:\p\demo.exe`: true, `C:\p\run.cmd`: true}
	exists := func(p string) bool { return present[p] }
	cases := map[string]string{
		`C:\p\demo`:     `C:\p\demo.exe`,
		`C:\p\run`:      `C:\p\run.cmd`,
		`C:\p\demo.exe`: `C:\p\demo.exe`,
		`C:\p\missing`:  `C:\p\missing`,
	}
	for in, want := range cases {
		if got := resolveFor("windows", in, "", exists); got != want {
			t.Errorf("resolveFor(windows, %q) = %q, want %q", in, got, want)
		}
	}
	if got := resolveFor("linux", "/p/demo", "", func(string) bool { return true }); got != "/p/demo" {
		t.Errorf("unix path changed: %q", got)
	}
}

func TestExecutableNames(t *testing.T) {
	if got := executableNameFor("windows", "old-plugin.exe", ""); got != "old-plugin" {
		t.Errorf("windows name = %q", got)
	}
	if got := executableNameFor("windows", "notes.txt", ""); got != "notes.txt" {
		t.Errorf("windows non-exe name = %q", got)
	}
	if got := executableNameFor("linux", "tool.exe", ""); got != "tool.exe" {
		t.Errorf("unix name = %q", got)
	}
	if got := executableFileNameFor("windows", "demo"); got != "demo.exe" {
		t.Errorf("windows build name = %q", got)
	}
	if got := executableFileNameFor("windows", "demo.bin"); got != "demo.bin" {
		t.Errorf("windows build name with ext = %q", got)
	}
	if got := executableFileNameFor("linux", "demo"); got != "demo" {
		t.Errorf("unix build name = %q", got)
	}
}
