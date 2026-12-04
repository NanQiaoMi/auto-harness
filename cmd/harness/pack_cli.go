package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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
  index [dir...]    build a searchable index from pack directories
  search <query>    search a pack index

pack install options:
  -index <path|url>     registry index for remote installs
  -allow-unsigned       allow an unsigned remote registry

pack index options:
  -o <path>             write the index here (default: stdout)

pack search options:
  -index <path|url>     index to search (required)
  -domain <name>        keep one domain
  -tag <tag>            keep entries with this tag (repeatable with commas)
  -json                 print the matches as JSON
  -limit <n>            cap the results (default 20)

pack eval options:
  -report <path>        JSON report (default: pack-eval-report.json)
  -markdown <path>      Markdown report
  -parallel <n>         concurrent task runs (default 1)
  -repeats <n>          override each task's repeat count
  -filter <text>        keep matching task ids, names or tags
  -keep                 keep temporary eval workspaces
  -traces <mode>        which runs keep their event stream under
                        <report dir>/traces/: failed (default), all or none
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
	case "index":
		return runPackIndex(rest)
	case "search":
		return runPackSearch(rest)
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
	traces := flags.String("traces", "failed", "which runs keep their event stream: failed, all or none")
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
		Traces:        *traces,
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

// runPackIndex builds an index from pack directories.
func runPackIndex(args []string) (int, error) {
	output := ""
	var roots []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-o" || arg == "--output":
			if index+1 >= len(args) {
				return 1, fmt.Errorf("-o needs a value")
			}
			index++
			output = args[index]
		case strings.HasPrefix(arg, "-o="):
			output = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "-"):
			return 1, fmt.Errorf("unknown option %q", arg)
		default:
			roots = append(roots, arg)
		}
	}
	if len(roots) == 0 {
		roots = []string{"packs"}
	}
	index, err := pack.BuildIndex(roots, time.Now())
	if err != nil {
		return 1, err
	}
	if output != "" {
		if err := pack.WriteIndex(output, index); err != nil {
			return 1, err
		}
		fmt.Printf("wrote %s (%d pack(s))\n", output, len(index.Packs))
		return 0, nil
	}
	encoded, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return 1, err
	}
	fmt.Println(string(encoded))
	return 0, nil
}

// runPackSearch searches a pack index.
func runPackSearch(args []string) (int, error) {
	indexSource := ""
	domain := ""
	var tags []string
	asJSON := false
	limit := 20
	var query []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		value := func(name string) (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			index++
			return args[index], nil
		}
		switch arg {
		case "-index", "--index":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			indexSource = raw
		case "-domain":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			domain = raw
		case "-tag":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			for _, part := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					tags = append(tags, trimmed)
				}
			}
		case "-json":
			asJSON = true
		case "-limit":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			if _, err := fmt.Sscanf(raw, "%d", &limit); err != nil {
				return 1, fmt.Errorf("-limit needs a number")
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return 1, fmt.Errorf("unknown option %q", arg)
			}
			query = append(query, arg)
		}
	}
	if strings.TrimSpace(indexSource) == "" {
		indexSource = os.Getenv("HARNESS_PACK_INDEX")
	}
	if strings.TrimSpace(indexSource) == "" {
		return 1, fmt.Errorf("pack search needs -index or HARNESS_PACK_INDEX")
	}
	index, err := pack.LoadIndex(indexSource)
	if err != nil {
		return 1, err
	}
	matches := index.Search(strings.Join(query, " "), domain, tags)
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	if asJSON {
		// A flat shape: the search output is a list of packs, and a nested
		// "Entry" object would make every consumer unpack twice.
		flat := make([]map[string]any, 0, len(matches))
		for _, match := range matches {
			flat = append(flat, map[string]any{
				"name":        match.Entry.Name,
				"version":     match.Entry.Version,
				"domain":      match.Entry.Domain,
				"description": match.Entry.Description,
				"profile":     match.Entry.Profile,
				"tags":        match.Entry.Tags,
				"requires":    match.Entry.Requires,
				"source":      match.Entry.Source,
				"score":       match.Points,
			})
		}
		encoded, err := json.MarshalIndent(flat, "", "  ")
		if err != nil {
			return 1, err
		}
		fmt.Println(string(encoded))
		return 0, nil
	}
	if len(matches) == 0 {
		fmt.Println("no matching packs")
		return 0, nil
	}
	for _, match := range matches {
		requires := ""
		if len(match.Entry.Requires.Binaries) > 0 {
			requires = " requires: " + strings.Join(match.Entry.Requires.Binaries, ",")
		}
		fmt.Printf("%-12s %-9s %-8s %s%s\n",
			match.Entry.Name, match.Entry.Version, match.Entry.Domain, match.Entry.Description, requires)
	}
	return 0, nil
}
