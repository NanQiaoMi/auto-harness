package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/pack"
	"github.com/NanQiaoMi/auto-harness/plugins"
)

const packUsage = `usage: harness pack <command> [options]

commands:
  init [dir]        scaffold a new pack (default: current directory)
  validate [dir]    validate a pack directory
  install <spec>    install a pack directory or registry entry
  list              list installed packs
  remove <name>     remove an installed pack
  eval <spec>       run the pack's eval suite with the pack active

pack install options:
  -index <path|url>     registry index for remote installs
  -allow-unsigned       allow an unsigned remote registry

pack eval options:
  -report <path>        JSON report (default: pack-eval-report.json)
  -markdown <path>      Markdown report
  -parallel <n>         concurrent task runs (default 1)
  -repeats <n>          override each task's repeat count
  -filter <text>        keep matching task ids, names or tags
  -keep                 keep temporary eval workspaces
  -user-config          use the user's harness config in child runs
  -verify               enable auto-detected verification in child runs
`

// runPackCommand handles "harness pack ..." before any flag parsing or
// config load, so the command works without a model or a session.
func runPackCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, packUsage)
		return 1, nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "init":
		return runPackInit(rest)
	case "validate":
		return runPackValidate(rest)
	case "install":
		return runPackInstall(rest)
	case "list":
		return runPackList(rest)
	case "remove":
		return runPackRemove(rest)
	case "eval":
		return runPackEval(rest)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, packUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown pack command %q\n\n%s", command, packUsage)
	}
}

func runPackInit(args []string) (int, error) {
	flags := flag.NewFlagSet("pack init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "pack name (default: the directory's base name)")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	dir := "."
	if flags.NArg() > 1 {
		return 1, fmt.Errorf("usage: harness pack init [dir]")
	}
	if flags.NArg() == 1 {
		dir = flags.Arg(0)
	}
	if err := pack.Init(dir, *name); err != nil {
		return 1, err
	}
	p, err := pack.Load(dir)
	if err != nil {
		return 1, err
	}
	fmt.Printf("created pack %s %s in %s\n", p.Name(), p.Version(), p.Dir)
	fmt.Println("next: edit pack.json, then run \"harness pack validate .\"")
	return 0, nil
}

func runPackValidate(args []string) (int, error) {
	dir := "."
	if len(args) > 1 {
		return 1, fmt.Errorf("usage: harness pack validate [dir]")
	}
	if len(args) == 1 {
		dir = args[0]
	}
	p, err := pack.Load(dir)
	if err != nil {
		return 1, err
	}
	printPackSummary(p)
	return 0, nil
}

func runPackInstall(args []string) (int, error) {
	flags := flag.NewFlagSet("pack install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	index := flags.String("index", os.Getenv("HARNESS_PLUGIN_INDEX"), "registry path or HTTPS URL")
	allowUnsigned := flags.Bool("allow-unsigned", false, "allow an unsigned remote registry")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() != 1 {
		return 1, fmt.Errorf("usage: harness pack install <directory|name[@constraint]> [-index path|url]")
	}
	root := pack.DefaultDir()
	spec := strings.TrimSpace(flags.Arg(0))
	var record pack.Record
	var err error
	if _, statErr := os.Stat(spec); statErr == nil || looksLikePackPath(spec) {
		record, err = pack.InstallLocal(root, spec)
	} else {
		source := strings.TrimSpace(*index)
		if source == "" {
			return 1, fmt.Errorf("remote install requires -index or HARNESS_PLUGIN_INDEX")
		}
		name, constraint, specErr := splitPluginSpec(spec)
		if specErr != nil {
			return 1, specErr
		}
		store, storeErr := plugins.LoadPublisherStore(plugins.PublisherStorePath())
		if storeErr != nil {
			return 1, storeErr
		}
		requireSignature := plugins.IsRemoteRegistry(source) && !*allowUnsigned
		policy, policyErr := store.Policy(requireSignature)
		if policyErr != nil {
			return 1, policyErr
		}
		catalog, catalogErr := plugins.OpenCatalogWithPolicy(source, policy)
		if catalogErr != nil {
			return 1, catalogErr
		}
		if plugins.IsRemoteRegistry(source) && !catalog.Verified {
			fmt.Fprintln(os.Stderr,
				"warning: installing an unsigned pack because -allow-unsigned is set")
		}
		record, err = pack.InstallRemote(root, catalog, name, constraint)
	}
	if err != nil {
		return 1, err
	}
	fmt.Printf("installed pack %s %s\n", record.Name, record.Version)
	fmt.Printf("root: %s\n", root)
	return 0, nil
}

func runPackList(args []string) (int, error) {
	if len(args) > 0 {
		return 1, fmt.Errorf("usage: harness pack list")
	}
	root := pack.DefaultDir()
	installed, issues, err := pack.Inspect(root)
	if err != nil {
		return 1, err
	}
	if len(installed) == 0 {
		fmt.Printf("no packs installed in %s\n", root)
		return 0, nil
	}
	for _, item := range installed {
		state := "ok"
		if !item.Healthy {
			state = "BROKEN: " + item.Problem
		}
		source := item.Source
		if source == "" {
			source = "local"
		}
		fmt.Printf("%-20s %-10s %-8s %s\n", item.Name, item.Version, state, source)
	}
	if len(issues) > 0 {
		for _, issue := range issues {
			fmt.Fprintf(os.Stderr, "[warn] %s\n", issue)
		}
	}
	return 0, nil
}

func runPackRemove(args []string) (int, error) {
	if len(args) != 1 {
		return 1, fmt.Errorf("usage: harness pack remove <name>")
	}
	name := strings.TrimSpace(args[0])
	if err := pack.Remove(pack.DefaultDir(), name); err != nil {
		return 1, err
	}
	fmt.Printf("removed pack %s\n", name)
	return 0, nil
}

func runPackEval(args []string) (int, error) {
	flags := flag.NewFlagSet("pack eval", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	report := flags.String("report", "pack-eval-report.json", "JSON report path")
	markdown := flags.String("markdown", "", "Markdown report path")
	parallel := flags.Int("parallel", 1, "concurrent task runs")
	repeats := flags.Int("repeats", 0, "override each task's repeat count")
	filter := flags.String("filter", "", "keep matching task ids, names or tags")
	keep := flags.Bool("keep", false, "keep temporary eval workspaces")
	useUserConfig := flags.Bool("user-config", false, "use the user's harness config in child runs")
	verify := flags.Bool("verify", false, "enable auto-detected verification in child runs")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() != 1 {
		return 1, fmt.Errorf("usage: harness pack eval <directory|name> [options]")
	}
	p, err := pack.Resolve(flags.Arg(0), pack.DefaultDir())
	if err != nil {
		return 1, err
	}
	evalsDir, ok := p.EvalsDir()
	if !ok {
		return 1, fmt.Errorf("pack %s declares no evals directory", p.Name())
	}
	if missing := p.CheckRequires(); !missing.OK() {
		if len(missing.MissingBinaries) > 0 {
			fmt.Fprintf(os.Stderr, "[warn] pack %s: missing binaries: %s\n",
				p.Name(), strings.Join(missing.MissingBinaries, ", "))
		}
		if len(missing.MissingEnv) > 0 {
			fmt.Fprintf(os.Stderr, "[warn] pack %s: missing environment: %s\n",
				p.Name(), strings.Join(missing.MissingEnv, ", "))
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return 1, err
	}
	return runEvalSuite(cfg, evalSuiteFlags{
		Dir:           evalsDir,
		Report:        *report,
		Markdown:      *markdown,
		Parallel:      *parallel,
		Repeats:       *repeats,
		Filter:        *filter,
		Keep:          *keep,
		UseUserConfig: *useUserConfig,
		Verify:        *verify,
		ExtraArgs:     []string{"-pack", p.Dir},
	})
}

func printPackSummary(p *pack.Pack) {
	m := p.Manifest
	fmt.Printf("pack:        %s %s\n", m.Name, m.Version)
	fmt.Printf("domain:      %s\n", m.Domain)
	if m.Description != "" {
		fmt.Printf("description: %s\n", m.Description)
	}
	fmt.Printf("path:        %s\n", p.Dir)
	fmt.Printf("profiles:    %s\n", strings.Join(m.Profiles, ", "))
	if len(m.Plugins) > 0 {
		fmt.Printf("plugins:     %s\n", strings.Join(m.Plugins, ", "))
	}
	if len(m.MCPServers) > 0 {
		fmt.Printf("MCP servers: %s\n", strings.Join(m.MCPServers, ", "))
	}
	if len(m.Skills) > 0 {
		fmt.Printf("skills:      %s\n", strings.Join(m.Skills, ", "))
	}
	if len(m.Prompts) > 0 {
		fmt.Printf("prompts:     %s\n", strings.Join(m.Prompts, ", "))
	}
	if m.Permissions != "" {
		fmt.Printf("permissions: %s\n", m.Permissions)
	}
	if m.Evals != "" {
		fmt.Printf("evals:       %s\n", m.Evals)
	}
	if len(m.Requires.Binaries) > 0 || len(m.Requires.Env) > 0 {
		fmt.Printf("requires:    binaries [%s], env [%s]\n",
			strings.Join(m.Requires.Binaries, ", "), strings.Join(m.Requires.Env, ", "))
	}
	missing := p.CheckRequires()
	if len(missing.MissingBinaries) > 0 {
		fmt.Printf("missing:     binaries [%s]\n", strings.Join(missing.MissingBinaries, ", "))
	}
	if len(missing.MissingEnv) > 0 {
		fmt.Printf("missing:     env [%s]\n", strings.Join(missing.MissingEnv, ", "))
	}
}

func looksLikePackPath(selector string) bool {
	return strings.Contains(selector, "/") || strings.HasPrefix(selector, ".") ||
		strings.HasPrefix(selector, "~") || strings.HasSuffix(selector, pack.ManifestFile) ||
		strings.HasPrefix(selector, `\`)
}
