package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/plugins"
	"github.com/NanQiaoMi/auto-harness/tools"
)

const pluginUsage = `usage: harness plugin <command> [options]

commands:
  new <name> [dir]   scaffold a process extension
  validate <path>    static checks: manifest, version, capabilities, launch command
  test <path>        build if needed, then handshake + schema check + smoke call
  list [dir]         list the extensions under a directory
  sbom               print a bill of materials for the managed plugins

new options:
  -lang <language>     python (default) | node | go
  -description <text>  what the extension adds
  -tool <name>         the example tool's name (default: greet)

sbom options:
  -root <dir>          plugin root (default ~/.harness/plugins)
  -o <path>            write to a file instead of stdout

A process extension is a program that speaks the extension protocol on
stdin/stdout: one JSON object per line, methods manifest / tool.execute /
shutdown, notifications without an id. The generated skeleton uses only the
language's standard library so it runs the moment it is written.
`

// runPluginCommand handles "harness plugin ..." before flag parsing and
// config load, so scaffolding and contract tests need neither a model nor a
// credential.
func runPluginScaffoldCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, pluginUsage)
		return 1, nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "new":
		return runPluginNew(rest)
	case "validate":
		return runPluginValidate(rest)
	case "test":
		return runPluginTest(rest)
	case "list":
		return runPluginList(rest)
	case "sbom":
		return runPluginSBOM(rest)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, pluginUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown plugin command %q\n\n%s", command, pluginUsage)
	}
}

// runPluginNew scaffolds a runnable extension.
func runPluginNew(args []string) (int, error) {
	name, root := "", "."
	language := "python"
	description, toolName := "", ""
	positional := 0
	for index := 0; index < len(args); index++ {
		arg := args[index]
		value := func(flag string) (string, bool) {
			if index+1 >= len(args) {
				return "", false
			}
			index++
			return args[index], true
		}
		switch {
		case arg == "-lang" || arg == "--lang":
			next, ok := value(arg)
			if !ok {
				return 1, fmt.Errorf("-lang needs a value")
			}
			language = next
		case strings.HasPrefix(arg, "-lang="):
			language = strings.TrimPrefix(arg, "-lang=")
		case strings.HasPrefix(arg, "--lang="):
			language = strings.TrimPrefix(arg, "--lang=")
		case arg == "-description" || arg == "--description":
			next, ok := value(arg)
			if !ok {
				return 1, fmt.Errorf("-description needs a value")
			}
			description = next
		case strings.HasPrefix(arg, "-description="):
			description = strings.TrimPrefix(arg, "-description=")
		case strings.HasPrefix(arg, "--description="):
			description = strings.TrimPrefix(arg, "--description=")
		case arg == "-tool" || arg == "--tool":
			next, ok := value(arg)
			if !ok {
				return 1, fmt.Errorf("-tool needs a value")
			}
			toolName = next
		case strings.HasPrefix(arg, "-tool="):
			toolName = strings.TrimPrefix(arg, "-tool=")
		case strings.HasPrefix(arg, "--tool="):
			toolName = strings.TrimPrefix(arg, "--tool=")
		case strings.HasPrefix(arg, "-"):
			return 1, fmt.Errorf("unknown option %q\n\n%s", arg, pluginUsage)
		default:
			positional++
			switch positional {
			case 1:
				name = arg
			case 2:
				root = arg
			default:
				return 1, fmt.Errorf("usage: harness plugin new <name> [dir]")
			}
		}
	}
	if name == "" {
		return 1, fmt.Errorf("usage: harness plugin new <name> [dir]")
	}
	files, err := scaffoldPlugin(name, description, language, toolName)
	if err != nil {
		return 1, err
	}
	dir := filepath.Join(root, name)
	if _, err := os.Stat(filepath.Join(dir, plugins.ManifestFile)); err == nil {
		return 1, fmt.Errorf("%s already exists", filepath.Join(dir, plugins.ManifestFile))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 1, err
	}
	for _, file := range files {
		path := filepath.Join(dir, file.Name)
		if err := os.WriteFile(path, []byte(file.Body), os.FileMode(file.Mode)); err != nil {
			return 1, err
		}
	}
	fmt.Printf("created %s/\n", dir)
	for _, file := range files {
		fmt.Printf("  %s\n", file.Name)
	}
	fmt.Printf("\nnext: harness plugin validate %s && harness plugin test %s\n", dir, dir)
	return 0, nil
}

// pluginStatic is the result of the checks that need no process.
type pluginStatic struct {
	Dir          string
	Manifest     plugins.Manifest
	Source       string
	Problems     []string
	Warnings     []string
	Program      string
	Args         []string
	NeedsBuild   bool
	BuildCommand []string
}

// inspectPlugin performs the static half of validation.
func inspectPlugin(path string) (pluginStatic, error) {
	info, err := os.Stat(path)
	if err != nil {
		return pluginStatic{}, err
	}
	dir := path
	if !info.IsDir() {
		// A single executable: the legacy extension shape.
		abs, absErr := filepath.Abs(path)
		if absErr != nil {
			return pluginStatic{}, absErr
		}
		return pluginStatic{
			Dir:      filepath.Dir(abs),
			Program:  abs,
			Manifest: plugins.Manifest{Name: filepath.Base(abs)},
		}, nil
	}
	abs, absErr := filepath.Abs(dir)
	if absErr != nil {
		return pluginStatic{}, absErr
	}
	result := pluginStatic{Dir: abs}
	manifestPath := filepath.Join(abs, plugins.ManifestFile)
	data, readErr := os.ReadFile(manifestPath)
	if readErr != nil {
		// Without plugin.json the directory still works if it holds one
		// executable; say what is missing rather than guessing silently.
		entries, _ := os.ReadDir(abs)
		var executables []string
		for _, entry := range entries {
			if entry.IsDir() || !entry.Type().IsRegular() {
				continue
			}
			if ext.IsExecutable(filepath.Join(abs, entry.Name())) {
				executables = append(executables, entry.Name())
			}
		}
		if len(executables) == 1 {
			result.Program = filepath.Join(abs, executables[0])
			result.Manifest.Name = strings.TrimSuffix(executables[0], filepath.Ext(executables[0]))
			result.Warnings = append(result.Warnings,
				"no plugin.json: the executable is launched directly (legacy shape)")
			return result, nil
		}
		return pluginStatic{}, fmt.Errorf("%s: no %s and not exactly one executable", abs, plugins.ManifestFile)
	}
	result.Source = manifestPath
	var manifest plugins.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		result.Problems = append(result.Problems, fmt.Sprintf("%s: %v", plugins.ManifestFile, err))
		return result, nil
	}
	result.Manifest = manifest
	if manifest.SchemaVersion != plugins.SchemaVersion {
		result.Problems = append(result.Problems,
			fmt.Sprintf("schema_version must be %d", plugins.SchemaVersion))
	}
	if strings.TrimSpace(manifest.Name) == "" {
		result.Problems = append(result.Problems, "name is required")
	}
	if strings.TrimSpace(manifest.Version) == "" {
		result.Warnings = append(result.Warnings, "version is empty: the plugin lock cannot pin it")
	} else if _, err := plugins.ParseVersion(manifest.Version); err != nil {
		result.Problems = append(result.Problems, fmt.Sprintf("version %q: %v", manifest.Version, err))
	}
	if len(manifest.Command) == 0 {
		result.Problems = append(result.Problems, "command must have at least one element")
	} else {
		result.Program, result.Args = resolveLaunch(abs, manifest.Command)
		if result.Program == "" {
			result.Problems = append(result.Problems, "command[0] is empty")
		} else if _, err := os.Stat(result.Program); err == nil {
			// Present on disk; make sure it is executable.
			if !ext.IsExecutable(result.Program) {
				result.Problems = append(result.Problems, fmt.Sprintf("%s is not executable", result.Program))
			}
		} else if _, lookErr := exec.LookPath(manifest.Command[0]); lookErr != nil {
			if _, modErr := os.Stat(filepath.Join(abs, "go.mod")); modErr == nil {
				// go build -o writes exactly the name it is given, so on
				// Windows the .exe must be asked for or the binary is
				// one exec.LookPath will never pick up.
				binary := ext.ExecutableFileName(strings.TrimPrefix(manifest.Command[0], "./"))
				result.NeedsBuild = true
				result.BuildCommand = []string{"go", "build", "-o", binary, "."}
				result.Program = filepath.Join(abs, binary)
				result.Warnings = append(result.Warnings, "the binary is not built yet: `harness plugin test` will build it")
			} else {
				result.Problems = append(result.Problems,
					fmt.Sprintf("command[0] %q resolves to nothing on PATH and nothing in the plugin directory", manifest.Command[0]))
			}
		}
	}
	for _, capability := range manifest.Capabilities {
		switch capability {
		case ext.CapabilityTools, ext.CapabilityCommands, ext.CapabilityHooks, ext.CapabilityEvents:
		default:
			result.Problems = append(result.Problems, fmt.Sprintf("unknown capability %q", capability))
		}
	}
	if strings.TrimSpace(manifest.Description) == "" {
		result.Warnings = append(result.Warnings, "description is empty: /plugins will show a blank line")
	}
	return result, nil
}

// resolveLaunch turns a manifest command into a program and its arguments,
// resolving a relative program inside the plugin directory.
func resolveLaunch(dir string, command []string) (string, []string) {
	program := command[0]
	if strings.HasPrefix(program, "./") || strings.HasPrefix(program, "../") || filepath.IsAbs(program) {
		if !filepath.IsAbs(program) {
			program = filepath.Join(dir, program)
		}
		// "./demo" is demo.exe on Windows.
		return ext.ResolveExecutable(filepath.Clean(program)), command[1:]
	}
	return program, command[1:]
}

func runPluginValidate(args []string) (int, error) {
	if len(args) != 1 {
		return 1, fmt.Errorf("usage: harness plugin validate <path>")
	}
	info, err := inspectPlugin(args[0])
	if err != nil {
		return 1, err
	}
	printPluginStatic(info)
	if len(info.Problems) > 0 {
		return 1, fmt.Errorf("%d problem(s)", len(info.Problems))
	}
	fmt.Printf("ok %s\n", info.Manifest.Name)
	return 0, nil
}

// printPluginStatic prints the static findings in one place so validate and
// test agree.
func printPluginStatic(info pluginStatic) {
	if info.Source != "" {
		fmt.Printf("  manifest:   %s\n", info.Source)
	}
	if info.Manifest.Name != "" {
		fmt.Printf("  name:       %s %s\n", info.Manifest.Name, info.Manifest.Version)
	}
	if len(info.Manifest.Capabilities) > 0 {
		fmt.Printf("  capability: %s\n", strings.Join(info.Manifest.Capabilities, ", "))
	}
	if info.Program != "" {
		fmt.Printf("  command:    %s %s\n", info.Program, strings.Join(info.Args, " "))
	}
	for _, problem := range info.Problems {
		fmt.Printf("  [fail] %s\n", problem)
	}
	for _, warning := range info.Warnings {
		fmt.Printf("  [warn] %s\n", warning)
	}
}

func runPluginTest(args []string) (int, error) {
	if len(args) != 1 {
		return 1, fmt.Errorf("usage: harness plugin test <path>")
	}
	info, err := inspectPlugin(args[0])
	if err != nil {
		return 1, err
	}
	printPluginStatic(info)
	if len(info.Problems) > 0 {
		return 1, fmt.Errorf("%d problem(s); fix them before testing", len(info.Problems))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if info.NeedsBuild {
		fmt.Printf("  building:   %s\n", strings.Join(info.BuildCommand, " "))
		build := exec.CommandContext(ctx, info.BuildCommand[0], info.BuildCommand[1:]...)
		build.Dir = info.Dir
		if out, err := build.CombinedOutput(); err != nil {
			return 1, fmt.Errorf("build failed: %v\n%s", err, strings.TrimSpace(string(out)))
		}
	}

	api := ext.NewAPI(ext.NewBus(), tools.NewRegistry(), ext.NewCommandRegistry())
	extension := ext.NewProcessExtension(info.Program, info.Args...)
	extension.Dir = info.Dir
	extension.Capabilities = info.Manifest.Capabilities
	started := time.Now()
	if err := extension.Setup(api); err != nil {
		return 1, fmt.Errorf("handshake failed: %w", err)
	}
	defer func() {
		if err := extension.Teardown(); err != nil {
			fmt.Printf("  [warn] teardown: %v\n", err)
		}
	}()

	manifest := extension.Manifest()
	fmt.Printf("  handshake:  %s (%s)\n", manifest.Name, time.Since(started).Round(time.Millisecond))
	if len(manifest.Tools) == 0 && len(manifest.Commands) == 0 && len(manifest.Consults) == 0 {
		return 1, fmt.Errorf("the manifest offers no tools, commands or consults: the extension does nothing")
	}
	if info.Manifest.Name != "" && manifest.Name != "" && manifest.Name != info.Manifest.Name {
		fmt.Printf("  [warn] the runtime manifest is named %q but plugin.json says %q\n", manifest.Name, info.Manifest.Name)
	}

	failures := 0
	for _, advertised := range manifest.Tools {
		if strings.TrimSpace(advertised.Description) == "" {
			fmt.Printf("  [warn] tool %s has no description: the model cannot choose it\n", advertised.Name)
		}
		if advertised.Parameters != nil {
			if kind, _ := advertised.Parameters["type"].(string); kind != "object" && kind != "" {
				fmt.Printf("  [fail] tool %s parameters.type is %q, want object\n", advertised.Name, kind)
				failures++
				continue
			}
		}
		callStarted := time.Now()
		registered, found := api.Tools.Get(advertised.Name)
		if !found {
			fmt.Printf("  [fail] tool %s did not register in the host registry\n", advertised.Name)
			failures++
			continue
		}
		callResult, err := registered.Execute(ctx, "contract-test", json.RawMessage(`{}`), nil)
		switch {
		case err != nil:
			fmt.Printf("  [fail] tool %s: %v\n", advertised.Name, err)
			failures++
		case callResult.IsError:
			// The tool answered with a refusal or a missing argument: the
			// transport works, which is what this test checks.
			fmt.Printf("  [ok]   tool %s answered an error in %s: %s\n",
				advertised.Name, time.Since(callStarted).Round(time.Millisecond), firstLineOf(callResult.Content))
		default:
			fmt.Printf("  [ok]   tool %s replied in %s: %s\n",
				advertised.Name, time.Since(callStarted).Round(time.Millisecond), firstLineOf(callResult.Content))
		}
	}
	for _, advertised := range manifest.Commands {
		fmt.Printf("  [ok]   command /%s registered\n", advertised.Name)
	}
	if len(manifest.Consults) > 0 {
		fmt.Printf("  [ok]   consults: %s\n", strings.Join(manifest.Consults, ", "))
	}
	if failures > 0 {
		return 1, fmt.Errorf("%d contract failure(s)", failures)
	}
	fmt.Printf("ok %s\n", manifest.Name)
	return 0, nil
}

func runPluginList(args []string) (int, error) {
	root := "."
	if len(args) > 1 {
		return 1, fmt.Errorf("usage: harness plugin list [dir]")
	}
	if len(args) == 1 {
		root = args[0]
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 1, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	found := 0
	for _, name := range names {
		info, err := inspectPlugin(filepath.Join(root, name))
		if err != nil {
			continue
		}
		found++
		status := "ok"
		if len(info.Problems) > 0 {
			status = "broken"
		}
		fmt.Printf("%-24s %-8s %-9s %s\n", info.Manifest.Name, info.Manifest.Version, status, firstLineOf(info.Manifest.Description))
	}
	if found == 0 {
		fmt.Printf("no plugin directories in %s\n", root)
	}
	return 0, nil
}

// runPluginSBOM prints the managed plugins as a bill of materials.
func runPluginSBOM(args []string) (int, error) {
	root := plugins.InstallDir()
	output := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		takeValue := func(name string) (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			index++
			return args[index], nil
		}
		switch {
		case arg == "-root" || arg == "--root":
			value, err := takeValue(arg)
			if err != nil {
				return 1, err
			}
			root = value
		case strings.HasPrefix(arg, "-root="):
			root = strings.TrimPrefix(arg, "-root=")
		case arg == "-o" || arg == "--output":
			value, err := takeValue(arg)
			if err != nil {
				return 1, err
			}
			output = value
		case strings.HasPrefix(arg, "-o="):
			output = strings.TrimPrefix(arg, "-o=")
		default:
			return 1, fmt.Errorf("unknown option %q", arg)
		}
	}
	sbom, err := plugins.BuildSBOM(root, time.Now())
	if err != nil {
		return 1, err
	}
	if output != "" {
		if err := plugins.WriteSBOM(output, sbom); err != nil {
			return 1, err
		}
		fmt.Printf("wrote %s (%d components)\n", output, len(sbom.Components))
		return 0, nil
	}
	encoded, err := json.MarshalIndent(sbom, "", "  ")
	if err != nil {
		return 1, err
	}
	fmt.Println(string(encoded))
	return 0, nil
}
