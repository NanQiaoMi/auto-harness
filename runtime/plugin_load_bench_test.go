package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/plugins"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// BenchmarkPluginLoad measures how long the production loader takes to
// discover N process plugins and finish every Setup (start, manifest
// handshake, tool registration). It exists to answer R2-8 (should plugin
// loading be parallel?) with numbers; see
// docs/design/plugin-load-parallel.md §8.
//
// Run it with:
//
//	go test ./runtime/ -run '^$' -bench PluginLoad -benchtime 5x
//
// Each iteration is one cold load: a fresh manager, N new child
// processes, then a full shutdown outside the timed region.
func BenchmarkPluginLoad(b *testing.B) {
	native := buildPluginFixture(b)
	// Captured before any sub-benchmark isolates HOME; see writeBenchPlugin.
	childHome, _ := os.UserHomeDir()
	kinds := []benchPluginKind{
		{name: "native", command: []string{"./plugin-bin"}, file: "plugin-bin", src: native},
	}
	if _, err := exec.LookPath("python3"); err == nil {
		kinds = append(kinds, benchPluginKind{
			name: "python3", command: []string{"python3", "plugin.py"},
			file: "plugin.py", src: filepath.Join("testdata", "pluginfixture", "plugin.py"),
		})
	}

	for _, kind := range kinds {
		for _, n := range []int{1, 3, 5, 8} {
			b.Run(fmt.Sprintf("%s/plugins=%d", kind.name, n), func(b *testing.B) {
				home := b.TempDir()
				b.Setenv("HOME", home)
				b.Setenv("USERPROFILE", home)
				b.Setenv("HARNESS_PLUGIN_TRUST_FILE", "")
				root := b.TempDir()
				for i := 1; i <= n; i++ {
					writeBenchPlugin(b, root, fmt.Sprintf("bench-%02d", i), kind.command, kind.file, kind.src, childHome)
				}

				samples := make([]time.Duration, 0, b.N)
				b.ResetTimer()
				for iter := 0; iter < b.N; iter++ {
					loader := &extensionLoader{
						projectRoot: b.TempDir(),
						cfg:         &config.Config{ExtensionDirs: []string{root}},
					}
					manager := ext.NewManager(ext.NewAPI(ext.NewBus(), tools.NewRegistry(), ext.NewCommandRegistry()))

					start := time.Now()
					exts := loader.build()
					err := loadExtensionSet(manager, exts)
					elapsed := time.Since(start)

					b.StopTimer()
					if err != nil {
						manager.Shutdown()
						b.Fatalf("load: %v", err)
					}
					loaded := 0
					for _, e := range exts {
						pe, ok := e.(*ext.ProcessExtension)
						if !ok {
							continue
						}
						if !manager.ProcessExtensionLoaded(pe) || pe.Manifest().Name == "" {
							manager.Shutdown()
							b.Fatalf("%s did not finish its handshake", pe.Command)
						}
						loaded++
					}
					manager.Shutdown()
					if loaded != n {
						b.Fatalf("loaded %d process plugins, want %d", loaded, n)
					}
					samples = append(samples, elapsed)
					b.StartTimer()
				}
				b.StopTimer()
				reportLoadSamples(b, samples)
			})
		}
	}
}

// reportLoadSamples reports the first load separately from the rest.
//
// The first load of a freshly written binary can include one-time
// operating-system work (on macOS, the first launch of a new unsigned
// executable is scanned), so mixing it into one average hides both
// numbers: cold-ms is that first load, warm-median-ms the median of the
// others.
func reportLoadSamples(b *testing.B, samples []time.Duration) {
	if len(samples) == 0 {
		return
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	b.ReportMetric(ms(samples[0]), "cold-ms")
	if len(samples) > 1 {
		warm := append([]time.Duration(nil), samples[1:]...)
		sort.Slice(warm, func(i, j int) bool { return warm[i] < warm[j] })
		b.ReportMetric(ms(warm[len(warm)/2]), "warm-median-ms")
	}
}

// benchPluginKind is one way a plugin is packaged: a native binary or an
// interpreter plus script.
type benchPluginKind struct {
	name    string
	command []string
	file    string
	src     string
}

// buildPluginFixture compiles testdata/pluginfixture once per benchmark
// run and returns the binary's path.
func buildPluginFixture(b *testing.B) string {
	b.Helper()
	out := filepath.Join(b.TempDir(), "plugin-bin")
	if goruntime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./testdata/pluginfixture")
	if msg, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("build fixture: %v\n%s", err, msg)
	}
	return out
}

// writeBenchPlugin lays out one plugin directory: a plugin.json manifest
// plus the executable or script it launches.
//
// childHome is passed to the plugin process as HOME. The benchmark points
// the harness's own HOME at an empty directory so no installed plugin of
// the machine's user joins the measurement, but a child that inherited
// that empty HOME would start slower than it does for a real user (the
// macOS python3 shim and the interpreter both look things up under HOME),
// which would inflate the numbers with a cost no real run pays.
func writeBenchPlugin(b *testing.B, root, name string, command []string, file, src, childHome string) {
	b.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), data, 0o755); err != nil {
		b.Fatal(err)
	}
	env := map[string]string{"HARNESS_PLUGIN_NAME": name}
	if childHome != "" {
		env["HOME"] = childHome
	}
	manifest, err := json.MarshalIndent(map[string]any{
		"schema_version": 1,
		"name":           name,
		"version":        "0.0.1",
		"description":    "plugin load benchmark fixture",
		"command":        command,
		"env":            env,
		"capabilities":   []string{"tools"},
	}, "", "  ")
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), manifest, 0o644); err != nil {
		b.Fatal(err)
	}
}
