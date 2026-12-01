package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NanQiaoMi/auto-harness/agentprofile"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/toolforge"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/toolsmith"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// loadDeclarativeTools registers every manifest tool it can bind.
//
// The directories follow the same trust rule as the rest of the project's
// resources: a manifest from the project is code the project chose, so it
// waits for the trust decision, while the user's own directory always
// loads. Explicit `tool_dirs` count as the user's choice, because the user
// named them.
//
// A manifest that fails to parse, or whose name is already taken, is a
// warning rather than a startup failure: one bad file in a directory must
// not stop the harness, and the model never sees a tool that did not
// validate.
func loadDeclarativeTools(cfg *config.Config, workdir string, trusted bool, profileDirs []string, exec executor.Executor, registry *tools.Registry, logf func(string, ...any)) []toolspec.Spec {
	runner, ok := exec.(executor.ArgvRunner)
	if !ok {
		// Only a backend that can run one program directly may host a
		// manifest tool; wrapping it in a shell would defeat the format's
		// central safety property.
		if len(toolDirs(cfg, workdir, trusted, profileDirs)) > 0 {
			fmt.Fprintln(os.Stderr, "[warn] declarative tools need an executor with direct argv support; this backend has none")
		}
		return nil
	}
	loaded := make([]toolspec.Spec, 0, 4)
	for _, dir := range toolDirs(cfg, workdir, trusted, profileDirs) {
		if _, statErr := os.Stat(dir); statErr != nil {
			// A tool directory that does not exist is the normal state of
			// a fresh machine, not a problem worth a warning.
			continue
		}
		specs, err := toolspec.Discover(dir)
		if err != nil {
			// The valid manifests in the same directory still load.
			fmt.Fprintf(os.Stderr, "[warn] tools %s: %v\n", dir, err)
		}
		for _, spec := range specs {
			tool, err := spec.Tool(runner)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[warn] tool %s: %v\n", dir, err)
				continue
			}
			if err := registry.Register(tool); err != nil {
				fmt.Fprintf(os.Stderr, "[warn] tool %s: %v\n", spec.Name, err)
				continue
			}
			loaded = append(loaded, spec)
			if logf != nil {
				logf("declarative tool %s from %s", spec.Name, dir)
			}
		}
	}
	return loaded
}

// toolDirs lists the directories declarative tools come from, most
// specific first so a project tool shadows a user tool of the same name.
func toolDirs(cfg *config.Config, workdir string, trusted bool, profileDirs []string) []string {
	var dirs []string
	if cfg != nil {
		dirs = append(dirs, cfg.ToolDirs...)
	}
	dirs = append(dirs, profileDirs...)
	if trusted {
		dirs = append(dirs, filepath.Join(workdir, ".harness", "tools"))
	}
	dirs = append(dirs, filepath.Join(config.Dir(), "tools"))

	seen := map[string]bool{}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			continue
		}
		trimmed = expandLeadingHome(trimmed)
		if !filepath.IsAbs(trimmed) && workdir != "" {
			trimmed = filepath.Join(workdir, trimmed)
		}
		if seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// expandLeadingHome resolves a leading `~` without a dependency on the
// config package's unexported helper.
func expandLeadingHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// profileDirSelection returns a profile's extra tool directories, or nil.
func profileDirSelection(profile *agentprofile.Profile) []string {
	if profile == nil {
		return nil
	}
	return profile.ToolDirs
}

// installToolForge registers the authoring tool.
//
// It needs an executor that can run one program directly, because that is
// what a forged tool becomes; a shell-only backend has nothing to bind, so
// the tool is simply absent (and the reason is reported once).
func installToolForge(registry *tools.Registry, exec executor.Executor, quiet bool) error {
	runner, ok := exec.(executor.ArgvRunner)
	if !ok {
		if !quiet {
			fmt.Fprintln(os.Stderr, "[warn] tool_forge is disabled: this executor cannot run a program directly")
		}
		return nil
	}
	manager := toolsmith.NewManager(
		filepath.Join(config.Dir(), "tools"),
		filepath.Join(config.Dir(), "tool-candidates"),
		runner,
	)
	forge := toolforge.New(toolforge.Options{
		Manager: manager,
		Register: func(spec toolspec.Spec, path string) error {
			bound, err := spec.Tool(runner)
			if err != nil {
				return err
			}
			if _, exists := registry.Get(spec.Name); exists {
				return registry.Replace(bound)
			}
			return registry.Register(bound)
		},
	})
	return registry.Register(forge)
}
