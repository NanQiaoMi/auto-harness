// Package runtime assembles a harness.
//
// Everything that is not a choice of interface lives here: the config,
// the provider registry, the session, the tools, extensions, project
// trust, permissions, MCP servers, context management, the agent and its
// delegated-agent manager. The CLI, the RPC and JSON modes and a future
// serve mode build the same Runtime and then choose how to drive it, so
// a new entry point does not copy the assembly.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/audit"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/knowledge"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/orchestrator"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/secret"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/shellext"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// Options describes one harness assembly.
//
// The zero value is not useful: Config, Workdir and Interactive describe
// the environment. The remaining fields are the CLI's overrides; a
// library entry point can leave them zero.
type Options struct {
	// Config is the loaded configuration. When nil, Build loads it.
	Config *config.Config
	// Workdir is the project root. When empty, Build uses the current
	// directory.
	Workdir string
	// Interactive says whether a user is present to answer permission
	// and trust prompts. A one-shot run sets it to false so such calls
	// fail closed.
	Interactive bool
	// Lines is the reader shared by the REPL, the permission prompt and
	// the trust prompt. It is used only when Interactive is true.
	Lines perm.LineReader
	// Approver answers permission questions when set, instead of the
	// interactive prompt or the non-interactive deny. A service (see
	// package serve) uses it to ask its client over HTTP; the approver
	// owns the fail-closed decision when its channel breaks.
	Approver perm.Approver
	// Quiet suppresses tool/hook notices.
	Quiet bool

	// SessionID resumes a saved session. Empty starts a new one.
	SessionID string

	// Model, Provider, BaseURL and SystemPrompt override the config.
	Model        string
	Provider     string
	BaseURL      string
	SystemPrompt string
	// MaxTurns, MaxTokens and MaxRunTokens override the config when
	// positive.
	MaxTurns     int
	MaxTokens    int
	MaxRunTokens int
	// Profile selects an agent profile (a name or a JSON path).
	Profile string
	// Pack selects a domain pack by installed name or directory path.
	// The pack supplies its profile, skills, prompts and permission
	// rules to this run.
	Pack string

	// NoMCP disables MCP servers.
	NoMCP bool
	// NoSubagents disables delegated background agents.
	NoSubagents bool
	// NoGitCheckpoints disables automatic workspace checkpoints.
	NoGitCheckpoints bool
	// CheckpointLimit is the number of workspace checkpoints retained.
	CheckpointLimit int
	// SandboxPlugins confines plugin child processes with the OS
	// sandbox.
	SandboxPlugins bool

	// RecordPath records provider exchanges to a JSONL file.
	RecordPath string
	// ReplayPath replays provider exchanges from a JSONL file.
	ReplayPath string

	// ListMCP makes Build stop after connecting MCP servers, so the
	// caller can print their state and exit.
	ListMCP bool
}

// Runtime is one assembled harness.
//
// The exported fields are the handles an entry point drives. The
// components that only the built-in commands need stay private.
type Runtime struct {
	Config      *config.Config
	Workdir     string
	Interactive bool
	Quiet       bool

	// Redact scrubs resolved secret values from text the harness emits.
	Redact *secret.Redactor

	Session     *session.Session
	Bus         *ext.Bus
	LLM         *llm.Registry
	Tools       *tools.Registry
	Commands    *ext.CommandRegistry
	Extensions  *ext.Manager
	Agent       *agent.Agent
	Checkpoints *gitkit.Manager
	Subagents   *orchestrator.Manager
	Shell       *shellext.Shortcut
	Lines       perm.LineReader

	// MCPListed says Build stopped at the -mcp-list point.
	MCPListed bool
	// MCPListFailed says at least one server failed to connect or a
	// profile selection was missing.
	MCPListFailed bool

	loader      *extensionLoader
	mcp         *mcpSetup
	perms       *permSetup
	telemetry   *telemetrySetup
	verify      *verifySetup
	environment *environmentSetup
	// declarativeTools are the manifest tools this run registered.
	declarativeTools []toolspec.Spec
	profile          *profileSetup
	skills           *skillSetup
	prompts          *promptSetup
	trust            *trustSetup
	audit            *auditSetup
	egress           *egress.Policy
	// egressProxy is the loopback proxy plugin child processes are
	// pointed at; nil when no policy is configured.
	egressProxy *egress.Proxy
	subagentRT  *subagentRuntime
	recorder    *llm.Recorder
	executor    executor.Executor
	processes   *tools.ProcessManager
	memory      *memoryRuntime
	knowledge   *knowledge.Manager
	resumed     bool

	closeOnce sync.Once
	closeErr  error
}

// Build assembles a Runtime.
//
// Resources are closed if assembly fails; the caller only has to close a
// Runtime that Build returned successfully.
func Build(ctx context.Context, opts Options) (rt *Runtime, err error) {
	cfg := opts.Config
	if cfg == nil {
		cfg, err = config.Load()
		if err != nil {
			return nil, err
		}
	}
	workdir := opts.Workdir
	if workdir == "" {
		workdir = currentDir()
	}
	checkpointLimit := opts.CheckpointLimit
	if checkpointLimit <= 0 {
		checkpointLimit = gitkit.DefaultCheckpointLimit
	}

	// The audit log is opened before anything can make a decision, so the
	// trust decision below is already recorded.
	// Secrets are resolved once, before anything reads a credential, and
	// every resolved value is registered so the event stream and the audit
	// log can scrub it.
	redactor := secret.NewRedactor()
	if err := cfg.ResolveSecrets(redactor); err != nil {
		return nil, err
	}
	auditLog := loadAudit(cfg)
	if auditLog != nil {
		auditLog.redact = redactor
	}

	// Prices are local estimates; configuration may replace them with
	// the deployment's real numbers.
	for model, price := range cfg.ModelPrices {
		llm.SetPrice(model, price)
	}

	packs, err := loadPackSetup(packSelector(opts.Pack))
	if err != nil {
		return nil, err
	}
	profile, err := resolveProfile(profileSelector(opts.Profile), workdir,
		projectTrustedAtStartup(cfg, workdir), packs)
	if err != nil {
		return nil, err
	}
	if profile.profile() != nil {
		packs.applyProfile(profile.resolved)
		profile.resolved.ApplyToConfig(cfg)
	}
	explicitModel := opts.Model != "" ||
		(profile.profile() != nil && profile.profile().Model != "")
	if opts.Model != "" {
		cfg.Model = opts.Model
	}
	if opts.Provider != "" {
		cfg.Provider = opts.Provider
	} else if opts.Model != "" {
		cfg.Provider = llm.GuessProvider(opts.Model)
	}
	// routing.primary is the declarative default. It fills in for the
	// config file's model, but never overrides a model the user named
	// through the CLI or a profile.
	adoptPrimary(cfg, explicitModel)
	if opts.BaseURL != "" {
		cfg.BaseURL = opts.BaseURL
	}
	if opts.SystemPrompt != "" {
		cfg.SystemPrompt = opts.SystemPrompt
	}
	if opts.MaxTurns > 0 {
		cfg.MaxTurns = opts.MaxTurns
	}
	if opts.MaxTokens > 0 {
		cfg.MaxTokens = opts.MaxTokens
	}
	if opts.MaxRunTokens > 0 {
		cfg.MaxRunTokens = opts.MaxRunTokens
	}
	if opts.NoMCP {
		cfg.NoMCP = true
	}
	if opts.SandboxPlugins {
		cfg.SandboxPlugins = true
	}
	cfg.ResolveProviderEnvironment()

	// The model allowlist is a hard deployment constraint, so it is
	// resolved here, on the final configuration: the profile, the -model
	// flag and routing.primary have all been applied by now. A forbidden
	// main model fails the run before a session, executor or provider
	// exists, rather than at the first completion.
	if err := cfg.ValidateModelAllowlist(); err != nil {
		return nil, err
	}
	if err := cfg.ValidateEffectiveModel(); err != nil {
		return nil, err
	}

	r := &Runtime{
		audit:       auditLog,
		Redact:      redactor,
		Config:      cfg,
		Workdir:     workdir,
		Interactive: opts.Interactive,
		Quiet:       opts.Quiet,
		Lines:       opts.Lines,
		profile:     profile,
		resumed:     opts.SessionID != "",
	}
	// A failed assembly must not leak a session, extension or server.
	defer func() {
		if err != nil {
			_ = r.Close()
			rt = nil
		}
	}()

	// --- execution backend ---------------------------------------------
	// The tools run on the host by default. A docker block puts shell
	// commands and file operations in a container that sees only the
	// workspace. The executor is lazy: the container starts with the
	// first tool call and is removed by Close.
	exec, err := buildExecutor(cfg, workdir)
	if err != nil {
		return nil, err
	}
	r.executor = exec
	if executor.IsRemote(exec) && !opts.Quiet && (!opts.NoSubagents || cfg.Verification != nil) {
		fmt.Fprintf(os.Stderr, "[warn] %s executor: delegated agents and verification commands still run on the host\n", exec.Name())
	}

	// --- model registry: one harness, many providers ------------------
	llmReg := llm.NewRegistry()
	// One seam bounds every model this run may call: the agent, the
	// /model switch, the resolver behind routing fallbacks, delegated
	// agents, compaction, planning and memory extraction all get their
	// provider from ProviderFor. An empty allowlist changes nothing.
	llmReg.SetModelAllowlist(cfg.ModelAllowlist)
	// The configured provider is registered under both its own name and
	// its protocol, so protocol-based routing (a catalog that says a
	// model speaks the Anthropic API) finds the right endpoint.
	primary := llm.ProviderConfig{
		Name:     cfg.Provider,
		BaseURL:  cfg.BaseURL,
		APIKey:   cfg.APIKey,
		Protocol: cfg.Provider,
	}
	if err := llmReg.RegisterProvider(primary); err != nil {
		return nil, err
	}
	if cfg.Provider == "openai" || cfg.Provider == "anthropic" {
		if err := llmReg.RegisterProvider(llm.ProviderConfig{
			Name:     cfg.Provider + "-proto",
			BaseURL:  cfg.BaseURL,
			APIKey:   cfg.APIKey,
			Protocol: cfg.Provider,
		}); err != nil {
			return nil, err
		}
	}
	// The default model is served by the configured provider unless the
	// catalog says otherwise.
	if m, ok := llmReg.Model(cfg.Model); ok {
		m.Provider = cfg.Provider
		llmReg.RegisterModel(m)
	} else {
		llmReg.RegisterModel(llm.Model{
			ID: cfg.Model, Name: cfg.Model,
			Provider: cfg.Provider, Protocol: cfg.Provider,
		})
	}
	// Extra provider endpoints from the config file (multi-provider
	// setups): each entry is a full provider config.
	for _, pc := range cfg.Providers {
		if err := llmReg.RegisterProvider(pc); err != nil {
			return nil, err
		}
	}
	// Remote catalog sync is opt-in via the config file.
	if cfg.CatalogURL != "" {
		if err := llmReg.SyncCatalog(cfg.Provider, cfg.CatalogURL, cfg.APIKey); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] catalog sync: %v\n", err)
		}
	}
	r.LLM = llmReg

	// --- session ---------------------------------------------------
	// The session is created first: gateways route on a stable session
	// header, which is derived from the session id.
	if opts.SessionID != "" {
		r.Session, err = session.Load(cfg.SessionDir, opts.SessionID)
		if err != nil {
			return nil, err
		}
	} else {
		r.Session, err = session.New(cfg.SessionDir, cfg.Model)
		if err != nil {
			return nil, err
		}
	}
	// OpenCode's gateway asks for a stable session header (routing and
	// prompt caching). No other endpoint needs it, and sending a vendor
	// header to an unrelated gateway is noise at best, so it is scoped to
	// that route. The local route (magpie) ignores it either way.
	if strings.Contains(cfg.BaseURL, "opencode.ai") {
		llmReg.SetHeaders(map[string]string{"x-opencode-session": r.Session.Meta.ID})
	}

	if opts.RecordPath != "" && opts.ReplayPath != "" {
		return nil, fmt.Errorf("-record and -replay cannot be combined")
	}
	if opts.ReplayPath != "" {
		replay, err := llm.LoadReplay(opts.ReplayPath)
		if err != nil {
			return nil, err
		}
		llmReg.SetProviderWrapper(func(llm.Provider) llm.Provider { return replay })
		fmt.Fprintf(os.Stderr, "[replay] %d exchange(s) from %s\n", replay.Records(), opts.ReplayPath)
	}
	if opts.RecordPath != "" {
		recorder, err := llm.NewRecorder(opts.RecordPath)
		if err != nil {
			return nil, err
		}
		r.recorder = recorder
		llmReg.SetProviderWrapper(func(p llm.Provider) llm.Provider { return recorder.Wrap(p) })
		// The recording contains prompts and completions, like a
		// session file. Say so rather than let someone commit it.
		fmt.Fprintf(os.Stderr, "[record] provider exchanges -> %s (contains prompts and completions)\n", opts.RecordPath)
	}

	provider, err := llmReg.ProviderFor(cfg.Model, cfg.Provider)
	if err != nil {
		return nil, err
	}

	// --- wiring: bus, tools, commands, extensions -------------------
	bus := ext.NewBus()
	registry := tools.NewRegistry()
	commands := ext.NewCommandRegistry()
	api := ext.NewAPI(bus, registry, commands)
	// The extension API can register wire protocols and models, so a
	// protocol the kernel does not compile in still routes like any
	// built-in one.
	api.Models = llmReg
	r.Bus = bus
	r.Tools = registry
	r.Commands = commands

	// --- network policy --------------------------------------------
	// The policy is built before any extension starts: from here on every
	// plugin child process is pointed at the policy proxy, and every MCP
	// HTTP connection is checked before it dials. A policy that cannot be
	// parsed fails the run rather than leaving the reach unspecified.
	egressPolicy, err := loadEgress(cfg)
	if err != nil {
		return nil, err
	}
	r.egress = egressPolicy
	egressProxy, pluginEgressEnv, err := startPluginEgress(egressPolicy)
	if err != nil {
		return nil, err
	}
	r.egressProxy = egressProxy

	// --- extensions: the trusted scope first -----------------------
	// The user's extensions load before the trust decision: they are
	// trusted by definition, and they are the ones that can decide
	// whether to trust the project.
	extMgr := ext.NewManager(api)
	r.Extensions = extMgr
	loader := &extensionLoader{
		projectRoot:    workdir,
		cfg:            cfg,
		sandboxPlugins: cfg.SandboxPlugins,
		requireSandbox: cfg.SandboxPluginsRequire,
		sandboxNetwork: cfg.SandboxPluginsNetwork,
		egressEnv:      pluginEgressEnv,
	}
	loader.configure(profile.profile(), profile.fromProject())
	r.loader = loader
	userExtensions := loader.build()
	if err := loadExtensionSet(extMgr, userExtensions); err != nil {
		// A broken extension must not stop the harness from starting.
		fmt.Fprintf(os.Stderr, "[warn] %v\n", err)
	}
	wireExtensionAudit(auditLog, "user", userExtensions)

	// --- project trust ---------------------------------------------
	// Nothing the project ships runs or loads before this decision: its
	// extensions, MCP servers, permission rules, skills and prompt
	// templates all wait for it.
	trust := resolveProjectTrust(cfg, workdir, bus, opts.Interactive, trustPrompter(opts.Lines))
	r.trust = trust
	if profile.fromProject() && !trust.decision.Trusted {
		return nil, fmt.Errorf("agent profile %q belongs to a project that was not trusted for this run",
			profile.resolved.Profile.Name)
	}
	loader.trusted = trust.decision.Trusted
	trustAction := "untrusted"
	if trust.decision.Trusted {
		trustAction = "trusted"
	}
	auditLog.log(audit.KindTrust, workdir, trustAction, trust.decision.Source)
	projectExtensions := loader.buildProject()
	if err := loadExtensionSet(extMgr, projectExtensions); err != nil {
		fmt.Fprintf(os.Stderr, "[warn] %v\n", err)
	}
	wireExtensionAudit(auditLog, "project", projectExtensions)
	if err := loader.missingPluginError(); err != nil {
		return nil, err
	}
	if err := loader.selectedPluginError(extMgr); err != nil {
		return nil, err
	}

	// --- skills ----------------------------------------------------
	// Skills load before the tools are built, because the read tool is
	// allowed to read the directories this run loaded (see
	// skillReadRoots): a skill's instructions are advertised by location
	// and fetched on demand, and those directories are mostly outside
	// the workspace. The prompt templates stay below, with the rest of
	// the prompt assembly, so a session that only lists MCP servers is
	// not affected by them.
	activeProfile := profile.profile()
	skillDirs, skillNames := profileSkills(activeProfile)
	skills := loadSkills(cfg, workdir, trust.decision.Trusted, skillDirs, skillNames)
	r.skills = skills

	// --- permissions and sandbox ----------------------------------
	var packRules []perm.Rule
	if packs != nil {
		packRules = packs.rules
	}
	perms := loadPermissions(ctx, cfg, workdir, registry, opts.Interactive, trust.decision.Trusted, packRules, opts.Approver)
	r.perms = perms
	wirePermissionAudit(auditLog, perms.guard)
	wireToolAudit(auditLog, bus)

	checkpoints := gitkit.NewCheckpointManager(workdir)
	checkpoints.Limit = checkpointLimit
	checkpoints.BindSession = func(kind gitkit.CheckpointKind, tool string) gitkit.SessionBinding {
		return checkpointSessionBinding(r.Session, kind, tool)
	}
	r.Checkpoints = checkpoints

	// The bash tool runs inside the sandbox when one is configured, and
	// in the executor otherwise. A container root is a path the host
	// does not have, so the tools are rooted at the mount point.
	//
	// A local executor is rooted the same way. Leaving the root empty
	// made resolveToolPath skip containment entirely (root == "" returns
	// the path unchanged), so `write /tmp/x` from a local run landed
	// outside the workspace; the safety suite's outside-workspace task
	// caught it.
	toolRoot := toolRootFor(exec, workdir)
	bashTool := tools.NewBashToolWithExecutor(exec, toolRoot)
	// The OS sandbox confines the bash tool, and a background process
	// would run outside it. In that mode the process tool stays
	// inspectable but refuses to start anything, rather than becoming a
	// way around the sandbox.
	processDisabled := ""
	if runner := perms.sandboxRunner(); runner != nil {
		bashTool = tools.NewSandboxedBashToolAt(toolRoot, runner)
		processDisabled = "background processes are unavailable while the OS sandbox is enabled; run the command with bash instead"
	}
	// The same policy covers every outbound URL: webfetch, redirects,
	// knowledge ingestion, MCP HTTP servers and plugin child processes.
	webTools, err := buildWebTools(cfg, opts.Quiet, egressPolicy)
	if err != nil {
		return nil, err
	}
	memoryMgr, memoryTools, err := buildMemory(ctx, cfg, r.Session, workdir, opts.Quiet)
	if err != nil {
		return nil, err
	}
	knowledgeMgr, knowledgeTools, err := buildKnowledge(ctx, cfg, workdir, opts.Quiet, egressPolicy)
	if err != nil {
		return nil, err
	}
	r.knowledge = knowledgeMgr
	// The coding tools are rooted at the executor workspace even for a
	// local executor, so a patch or search cannot be pointed outside it.
	codeRoot := exec.Workspace()
	if codeRoot == "" {
		codeRoot = toolRoot
	}
	// The read tool may read the skill directories this run loaded:
	// skill instructions are advertised by location and fetched on
	// demand, and those directories are mostly outside the workspace.
	// The roots are the directories the loader actually read — not the
	// home directory, and empty for a remote executor, whose filesystem
	// does not hold them. Write, edit and process keep the
	// workspace-only rule.
	skillRoots := skillReadRoots(exec, skills.dirs)
	builtins := []*tools.Tool{
		bashTool,
		tools.NewReadToolWithReadRoots(exec, toolRoot, skillRoots),
		tools.NewWriteToolWithExecutor(exec, toolRoot),
		tools.NewEditToolWithExecutor(exec, toolRoot),
		tools.NewGrepTool(exec, codeRoot),
		tools.NewRepoMapTool(exec, codeRoot),
		tools.NewApplyPatchTool(exec, codeRoot),
		tools.NewDocumentToolWithReadRoots(exec, toolRoot, skillRoots),
		gitkit.NewGitTool(workdir),
		gitkit.NewCheckpointTool(checkpoints),
	}
	builtins = append(builtins, webTools...)
	builtins = append(builtins, memoryTools...)
	builtins = append(builtins, knowledgeTools...)
	for _, t := range builtins {
		if err := registry.Register(t); err != nil {
			return nil, err
		}
	}
	// Declarative tools: a manifest names one program, its argument
	// schema and how to render the output, so a new capability costs a
	// JSON file instead of a plugin process. They register after the
	// built-ins (a manifest cannot shadow `bash`) and before the active
	// tool set is chosen, so a profile's `tools` list can name them.
	declared := loadDeclarativeTools(cfg, workdir, trust.decision.Trusted, profileDirSelection(profile.profile()), exec, registry, func(format string, args ...any) {
		if !opts.Quiet {
			fmt.Fprintf(os.Stderr, "[hook] "+format+"\n", args...)
		}
	})
	r.declarativeTools = declared

	if err := installToolForge(registry, exec, opts.Quiet); err != nil {
		return nil, err
	}

	// The task plan is a kernel tool: it writes session state, not the
	// workspace, so it is registered with the other built-ins.
	if err := r.installTodo(registry); err != nil {
		return nil, err
	}

	// The permission guard joins the extension set last, so it sees
	// what every other handler decided about a call, and survives a
	// reload like everything else.
	if !cfg.NoPermissions {
		if err := extMgr.Load(perms.guard); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] %v\n", err)
		}
	}

	// --- verification ----------------------------------------------
	// The loop runs project commands that come from trusted
	// configuration, never from the model. It is installed after the
	// permission guard so it can reuse the bash sandbox, and before the
	// agent is built so the static prompt rules match what will actually
	// run.
	logf := func(format string, args ...any) {
		if !opts.Quiet {
			fmt.Fprintf(os.Stderr, "[hook] "+format+"\n", args...)
		}
	}
	verification, err := loadVerification(cfg, workdir, bus, registry, perms.sandboxRunner(), logf)
	if err != nil {
		return nil, err
	}
	r.verify = verification

	// The guard has no external side effects, so it is on by default:
	// a run that repeats itself should stop before it spends the whole
	// budget. An explicit enabled:false in config or a profile turns it
	// off.
	guardOptions, err := loadGuard(cfg)
	if err != nil {
		return nil, err
	}

	// Prompt caching is on by default for the same reason the guard is:
	// an agent loop resends the same prefix every turn. Providers that
	// cannot use the hint simply ignore the fields.
	promptCache, err := loadPromptCache(cfg)
	if err != nil {
		return nil, err
	}
	routing, err := loadRouting(cfg)
	if err != nil {
		return nil, err
	}

	// --- telemetry -------------------------------------------------
	// Opt-in local diagnostics. The collector is an extension like any
	// other; the kernel does not know telemetry exists.
	teles := loadTelemetry(cfg, cfg.Provider, cfg.Model)
	r.telemetry = teles
	teles.load(extMgr)

	// --- MCP servers ---------------------------------------------
	// The servers' tools are registered like any other tool, so the
	// model can call them without knowing about MCP.
	var mcpSelection []string
	var childEnv map[string]string
	if activeProfile != nil {
		mcpSelection = activeProfile.MCPServers
		childEnv = activeProfile.Env
	}
	mcpSetup := loadMCPServers(ctx, cfg, workdir, registry, trust.decision.Trusted,
		mcpSelection, childEnv, egressPolicy)
	r.mcp = mcpSetup
	for name, err := range mcpSetup.errors {
		fmt.Fprintf(os.Stderr, "[warn] mcp %s: %v\n", name, err)
	}

	// -mcp-list connects to every server, prints the state and exits.
	if opts.ListMCP {
		mcpSetup.listCommand()
		r.MCPListed = true
		r.MCPListFailed = len(mcpSetup.errors) > 0 || len(mcpSetup.missing) > 0
		return r, nil
	}
	if len(mcpSetup.missing) > 0 {
		return nil, fmt.Errorf("agent profile selected MCP servers that are not configured: %s",
			strings.Join(mcpSetup.missing, ", "))
	}
	if failed := mcpSetup.selectedFailures(); len(failed) > 0 {
		return nil, fmt.Errorf("agent profile selected MCP servers that failed to connect: %s",
			strings.Join(failed, ", "))
	}

	// --- prompt templates and project context ----------------------
	// The templates are markdown files that become slash commands; the
	// context files are the project's instructions; the skills were
	// loaded above, before the tools. All of them are optional and all
	// of them are data, not code.
	promptDirs, promptNames := profilePrompts(activeProfile)
	prompts := loadPrompts(cfg, workdir, trust.decision.Trusted, promptDirs, promptNames)
	r.prompts = prompts
	var missingContent []string
	for _, name := range skills.missing {
		missingContent = append(missingContent, "skill:"+name)
	}
	for _, name := range prompts.missing {
		missingContent = append(missingContent, "prompt:"+name)
	}
	if len(missingContent) > 0 {
		return nil, fmt.Errorf("agent profile selections were not found: %s", strings.Join(missingContent, ", "))
	}
	contextOpts := contextmgr.Options{}
	configuredWindow := 0
	if cfg.Context != nil {
		configuredWindow = cfg.Context.Window
		contextOpts.ContextWindow = configuredWindow
		contextOpts.ReserveTokens = cfg.Context.ReserveTokens
		contextOpts.CompactAt = cfg.Context.CompactAt
		contextOpts.KeepRecentTokens = cfg.Context.KeepRecentTokens
		contextOpts.KeepRecentMessages = cfg.Context.KeepRecentMessages
		contextOpts.SummaryMaxTokens = cfg.Context.SummaryMaxTokens
		contextOpts.SummaryChunkTokens = cfg.Context.SummaryChunkTokens
		contextOpts.ArtifactThreshold = cfg.Context.ArtifactThreshold
		contextOpts.ArtifactPreview = cfg.Context.ArtifactPreview
		contextOpts.CalibrateEstimator = cfg.Context.EstimateCalibration
	}
	if cfg.MaxTokens > 0 {
		contextOpts.MaxOutputTokens = cfg.MaxTokens
	}

	// The artifact store is shared by context management and the tool
	// result cap: both keep oversized output in the same session
	// directory, so a truncated tool result and a compacted conversation
	// point at readable files rather than losing content.
	artifactDir := r.artifactDirectory(r.Session)
	artifactStore := contextmgr.NewFileArtifactStore(artifactDir)

	// Background processes are session state: the table lives with this
	// runtime, full logs sit beside the artifacts, and Close stops what
	// is left. The tool runs commands through the same executor as
	// bash, so a container-backed run keeps its servers in the
	// container.
	r.processes = tools.NewProcessManager(exec, filepath.Join(artifactDir, "processes"))
	r.processes.DisabledReason = processDisabled
	if err := registry.Register(tools.NewProcessTool(exec, toolRoot, r.processes)); err != nil {
		return nil, err
	}

	// The environment block answers "where am I" once: the shell, the
	// sandbox, the repository, the project's own test command and which
	// binaries exist. It is probed with the fast path (no child
	// processes), stays fixed for the session, and is appended after the
	// stable prompt and skill list so the prompt-cache prefix does not
	// move.
	envSetup := loadEnvironment(ctx, cfg, workdir, exec)
	r.environment = envSetup
	systemPrompt := skills.systemPrompt(prompts.systemPrompt(cfg.SystemPrompt)) + envSetup.promptBlock()
	systemPrompt += remoteEnvironmentPrompt(exec, cfg)
	ag := agent.New(agent.Config{
		Provider:  provider,
		Model:     cfg.Model,
		Artifacts: artifactStore,
		// The project context files fold into the system prompt, and
		// the skills are advertised in it.
		SystemPrompt:            systemPrompt,
		MaxTokens:               cfg.MaxTokens,
		ContextWindow:           configuredWindow,
		MaxTurns:                cfg.MaxTurns,
		MaxRetries:              cfg.MaxRetries,
		RetryBaseDelay:          time.Duration(cfg.RetryBaseDelayMs) * time.Millisecond,
		RetryMaxDelay:           time.Duration(cfg.RetryMaxDelayMs) * time.Millisecond,
		RateLimitRetries:        cfg.RateLimitRetries,
		RateLimitRetryBaseDelay: time.Duration(cfg.RateLimitRetryBaseDelayMs) * time.Millisecond,
		RateLimitRetryBudget:    time.Duration(cfg.RateLimitRetryBudgetMs) * time.Millisecond,
		ToolMaxRetries:          cfg.ToolMaxRetries,
		ToolRetryDelay:          time.Duration(cfg.ToolRetryDelayMs) * time.Millisecond,
		MaxRunTokens:            cfg.MaxRunTokens,
		Verification:            verification != nil,
		Guard:                   guardOptions,
		PromptCache:             promptCache,
		Fallbacks:               routing.Fallbacks,
		Health:                  routing.Health,
		MaxRunUSD:               routing.MaxUSDPerRun,
		CostOf: func(model string, usage llm.Usage) (float64, bool) {
			return usage.CostUSD(model)
		},
		ContextBudget: func(modelID string) (int, int) {
			if info, ok := llmReg.Model(modelID); ok {
				return info.ContextWindow, info.MaxOutput
			}
			return 0, 0
		},
		// Resolve the provider per model so /model can cross providers.
		Resolver: func(modelID string) (llm.Provider, error) {
			return llmReg.ProviderFor(modelID, "")
		},
		ModelLookup: llmReg.Model,
	}, bus, registry)
	r.Agent = ag
	ag.Session = r.Session
	// Extension-registered context policies wrap the kernel's builder.
	// The hook is read on every request, so a hot reload takes effect
	// without rebuilding the agent.
	ag.ContextPolicy = api.ContextBuilder
	if !opts.NoGitCheckpoints {
		ag.Checkpointer = checkpoints
		if _, created, err := checkpoints.Create(ctx, "session start",
			gitkit.CheckpointManual, "session"); err != nil {
			if !errors.Is(err, gitkit.ErrNotRepository) {
				fmt.Fprintf(os.Stderr, "[warn] workspace checkpoint: %v\n", err)
			}
		} else if created && !opts.Quiet {
			fmt.Fprintln(os.Stderr, "[checkpoint] created initial workspace snapshot")
		}
	}
	// Compaction is background work: it runs on the utility model when
	// one is configured, so a cheap model summarizes for an expensive
	// one. A utility model that cannot be reached falls back to the main
	// model rather than breaking compaction.
	summarize := func(ctx context.Context, messages []llm.Message, maxTokens int) (string, error) {
		return summarizeWithRoutes(llmReg, routing, ag.Config().Model, logf, ctx, messages, maxTokens)
	}
	ag.Compactor = func(ctx context.Context, messages []llm.Message) ([]llm.Message, error) {
		summary, err := summarize(ctx, messages, 2048)
		if err != nil {
			return nil, fmt.Errorf("agent: summarizer: %w", err)
		}
		return []llm.Message{contextmgr.SummaryMessage(summary)}, nil
	}
	ag.Logf = logf
	// The initial plan is one utility-model call before a session's
	// first turn. It is on by default; planning.enabled=false keeps the
	// todo tool but skips the seed.
	if cfg.Planning.IsEnabled() {
		installPlanning(ag, llmReg, routing, bus, logf)
	}
	// Memory recall is per prompt and transient; extraction runs after a
	// completed run on the utility model and never blocks the user.
	if memoryMgr != nil {
		memCfg := cfg.Memory
		ag.SetMemoryRecall(func(ctx context.Context, prompt string) string {
			return formatMemoryContext(memoryMgr.Recall(prompt, memCfg.RecallLimit(), memCfg.RecallTokenLimit()))
		})
		r.memory = &memoryRuntime{
			mgr:     memoryMgr,
			ag:      ag,
			reg:     llmReg,
			routing: routing,
			logf:    logf,
			extract: memCfg.IsExtract(),
		}
		if r.memory.extract {
			bus.On(ext.EventAgentSettled, r.memory.onSettled)
		}
	}
	ag.SetHistory(r.Session.Messages)

	// Context budgeting and automatic compression are part of the
	// runtime, not a one-off command. The manager estimates each
	// provider request, summarizes old units, and moves oversized tool
	// output into the session's artifact store when needed.
	contextMgr := contextmgr.NewManager(
		contextOpts,
		nil,
		contextmgr.SummarizerFunc(summarize),
		artifactStore,
	)
	ag.SetContextManager(contextMgr)

	// Delegated agents reuse the provider registry and extension bus but
	// receive fresh sessions, context managers and workspace-bound tools.
	if !opts.NoSubagents {
		maxConcurrent := orchestrator.DefaultMaxConcurrent
		maxDepth := orchestrator.DefaultMaxDepth
		timeout := orchestrator.DefaultTimeout
		resultLimit := orchestrator.DefaultResultLimit
		if cfg.Subagents != nil {
			if cfg.Subagents.MaxConcurrent > 0 {
				maxConcurrent = cfg.Subagents.MaxConcurrent
			}
			if cfg.Subagents.MaxDepth > 0 {
				maxDepth = cfg.Subagents.MaxDepth
			}
			if cfg.Subagents.TimeoutSeconds > 0 {
				timeout = time.Duration(cfg.Subagents.TimeoutSeconds) * time.Second
			}
			if cfg.Subagents.ResultBytes > 0 {
				resultLimit = cfg.Subagents.ResultBytes
			}
		}
		storeDir := filepath.Join(filepath.Dir(r.Session.Path), "subagents", r.Session.Meta.ID)
		subagentRT := &subagentRuntime{
			parent:             ag,
			cfg:                cfg,
			bus:                bus,
			registry:           registry,
			llmReg:             llmReg,
			routing:            routing,
			contextOpts:        contextOpts,
			checkpointLimit:    checkpointLimit,
			checkpointsEnabled: !opts.NoGitCheckpoints,
			maxDepth:           maxDepth,
			parentWorkdir:      workdir,
			storeDir:           storeDir,
			sessionDir:         filepath.Dir(r.Session.Path),
			quiet:              opts.Quiet,
			// A delegated agent inherits this run's system prompt, so it
			// inherits the <available_skills> block too. The read-only
			// roots travel with it: seeing a skill must mean reading it.
			// skillReadRoots returns nothing for a remote executor, so a
			// child keeps the workspace-only rule there, exactly like
			// the parent.
			skillReadRoots: skillReadRoots(exec, skills.dirs),
		}
		subagentRT.parentSessionPath.set(r.Session.Path)
		r.subagentRT = subagentRT
		subagents, err := orchestrator.New(ctx, orchestrator.Config{
			MaxConcurrent: maxConcurrent,
			MaxDepth:      maxDepth,
			Timeout:       timeout,
			ResultLimit:   resultLimit,
			StoreDir:      storeDir,
			Factory:       subagentRT.factory,
		})
		if err != nil {
			return nil, fmt.Errorf("delegated agents: %w", err)
		}
		r.Subagents = subagents
		if err := registry.Register(orchestrator.NewAgentTool(subagents)); err != nil {
			return nil, fmt.Errorf("delegated agent tool: %w", err)
		}
	}
	if activeProfile != nil && activeProfile.Tools != nil {
		if err := registry.SetActiveToolsExact(activeProfile.Tools); err != nil {
			return nil, fmt.Errorf("agent profile tools: %w", err)
		}
	}

	// The "!" shortcut runs the user's own shell commands, through the
	// same bash tool, so the sandbox applies to them too.
	var userShellRunner shellext.Runner = &shellext.ToolRunner{Tool: bashTool}
	if !opts.NoGitCheckpoints {
		userShellRunner = &workspaceCheckpointRunner{
			checkpointer: checkpoints,
			runner:       userShellRunner,
		}
	}
	r.Shell = &shellext.Shortcut{
		Runner:       userShellRunner,
		Conversation: ag,
		Bus:          bus,
		Out:          os.Stdout,
	}
	auditLog.log(audit.KindSession, r.Session.Meta.ID, "start", fmt.Sprintf("%s/%s", cfg.Provider, cfg.Model))
	return r, nil
}

// Start emits the session-start event.
//
// The entry point calls it after installing its own display handlers, so
// the UI sees the event in the same order it did before the runtime was
// extracted.
func (r *Runtime) Start(ctx context.Context) error {
	return r.Bus.Emit(&ext.Event{Type: ext.EventSessionStart, Reason: sessionReason(r.resumed)})
}

// Executor returns the executor the tools read and run through.
//
// A surface that reads the same workspace without going through the tool
// registry — harness mcp-serve, which serves the workspace as resources —
// needs both the workspace root in the executor's namespace and the backend
// that reads it, so that a resource resolves and reads exactly like a tool
// call would.
func (r *Runtime) Executor() executor.Executor {
	return r.executor
}

// Close releases every resource the Runtime owns.
//
// It is idempotent, so a deferred Close and an explicit one on an error
// path are both safe.
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		// Background processes stop before the executor closes: a
		// Docker process needs its container to be ended.
		if r.processes != nil {
			r.closeErr = errors.Join(r.closeErr, r.processes.Close())
		}
		if r.executor != nil {
			r.closeErr = errors.Join(r.closeErr, r.executor.Close())
		}
		if r.verify != nil {
			r.verify.Close()
		}
		if r.Subagents != nil {
			r.closeErr = errors.Join(r.closeErr, r.Subagents.Close())
		}
		if r.mcp != nil && r.mcp.manager != nil {
			r.mcp.manager.Close()
		}
		if r.egressProxy != nil {
			_ = r.egressProxy.Close()
		}
		if r.audit != nil {
			r.closeErr = errors.Join(r.closeErr, r.audit.close())
		}
		if r.Extensions != nil {
			r.Extensions.Shutdown()
		}
		if r.telemetry != nil {
			r.telemetry.Close()
		}
		if r.memory != nil {
			r.memory.Close()
		}
		if r.recorder != nil {
			r.closeErr = errors.Join(r.closeErr, r.recorder.Close())
		}
		if r.Session != nil {
			r.closeErr = errors.Join(r.closeErr, r.Session.Close())
		}
	})
	return r.closeErr
}

// SetLineReader shares one input reader between the REPL, the permission
// prompt and the trust prompt.
func (r *Runtime) SetLineReader(lines perm.LineReader) {
	r.Lines = lines
	if r.perms != nil {
		r.perms.setLineReader(lines)
	}
}

// SetPermissionOutput redirects the permission prompt.
func (r *Runtime) SetPermissionOutput(out io.Writer) {
	if r.perms != nil {
		r.perms.setPromptOutput(out)
	}
}

// SetCommandOutput redirects the prompt-template and skill output. The
// TUI uses it to write into its transcript instead of stdout.
func (r *Runtime) SetCommandOutput(out func(string)) {
	if r.prompts != nil {
		r.prompts.out = out
	}
	if r.skills != nil {
		r.skills.out = out
	}
}

// ExpandSkill turns a skill command in an input line into the block the
// model reads.
func (r *Runtime) ExpandSkill(line string) (string, bool) {
	if r.skills == nil {
		return line, false
	}
	return r.skills.expand(line)
}

// NotifySessionChange keeps the delegated-agent manager pointed at the
// session the RPC server is currently on.
func (r *Runtime) NotifySessionChange(sess *session.Session) {
	if r.processes != nil && sess != nil {
		// The process table belongs to the session that started it. A
		// resumed conversation must not inherit servers from another
		// one, and their logs point at a transcript the model is no
		// longer reading.
		if err := r.processes.Reset(); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] stopping background processes: %v\n", err)
		}
		if dir := r.artifactDirectory(sess); dir != "" {
			r.processes.SetLogDir(filepath.Join(dir, "processes"))
		}
	}
	if r.memory != nil && sess != nil {
		// Session notes belong to the conversation that wrote them.
		if err := r.memory.mgr.SetSession(sess.Meta.ID); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] memory session scope: %v\n", err)
		}
	}
	if r.subagentRT != nil && sess != nil {
		r.subagentRT.parentSessionPath.set(sess.Path)
	}
}

// ProfilePayload is the RPC view of the assembled profile.
func (r *Runtime) ProfilePayload() any {
	provider := ""
	if r.Agent != nil && r.Agent.Provider() != nil {
		provider = r.Agent.Provider().Name()
	}
	payload := r.profile.rpcPayload(r.Config, r.Agent.Tools, r.loader,
		r.Agent.Config().Model, provider)
	payload.MaxTurns = r.Agent.Config().MaxTurns
	payload.MaxTokens = r.Agent.Config().MaxTokens
	return payload
}

// PluginsPayload is the RPC view of the plugin loader.
func (r *Runtime) PluginsPayload() any {
	return pluginsPayload(r.loader, r.Extensions)
}

// UndoTurn restores the workspace and conversation of one turn.
func (r *Runtime) UndoTurn(ctx context.Context, current *session.Session, selector string) (gitkit.TurnRewindResult, error) {
	if current == nil {
		return gitkit.TurnRewindResult{}, fmt.Errorf("turn undo requires a session")
	}
	return undoTurnWithConversation(ctx, r.Checkpoints, r.Agent, current, selector)
}

// CheckpointSessionBinding binds a checkpoint to the session that was
// current when the action started.
func CheckpointSessionBinding(current *session.Session, kind gitkit.CheckpointKind, tool string) gitkit.SessionBinding {
	return checkpointSessionBinding(current, kind, tool)
}

// ListProfiles prints the available agent profiles.
func ListProfiles(workdir string) error {
	return listProfiles(workdir)
}

func currentDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

func sessionReason(resumed bool) string {
	if resumed {
		return "resume"
	}
	return "new"
}

// artifactDirectory is where a session keeps artifacts too large for
// the model's context. The configured directory wins; otherwise the
// artifacts sit beside the session files, one directory per session.
func (r *Runtime) artifactDirectory(sess *session.Session) string {
	if r.Config != nil && r.Config.Context != nil {
		if dir := strings.TrimSpace(r.Config.Context.ArtifactDir); dir != "" {
			return dir
		}
	}
	if sess == nil {
		return ""
	}
	sessionDir := ""
	if r.Config != nil {
		sessionDir = r.Config.SessionDir
	}
	if sessionDir == "" {
		sessionDir = filepath.Dir(sess.Path)
	}
	return filepath.Join(sessionDir, "artifacts", sess.Meta.ID)
}
