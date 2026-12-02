// Package config loads harness configuration from defaults, an optional
// ~/.harness/config.json file, and environment variables (lowest to
// highest precedence for values the CLI also flags).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/secret"
)

// Config is the effective harness configuration.
type Config struct {
	// Version is the config file format version. A file without the key
	// is version 1; the loader migrates it in memory to VersionCurrent.
	// Only `harness config migrate` writes the file back.
	Version int `json:"version,omitempty"`
	// Provider: "openai" (OpenAI-compatible) or "anthropic".
	Provider string `json:"provider"`
	// Model ID passed to the provider.
	Model string `json:"model"`
	// BaseURL overrides the provider endpoint (gateways, local servers).
	BaseURL string `json:"base_url"`
	// APIKey overrides the environment-provided key when set.
	APIKey string `json:"api_key,omitempty"`
	// MaxTokens bounds one completion (provider default when 0).
	MaxTokens int `json:"max_tokens,omitempty"`
	// Context controls request-level context budgeting and automatic
	// compaction. Zero values use model metadata and safe defaults.
	Context *ContextConfig `json:"context,omitempty"`
	// Executor selects where shell commands and file tools run. It is
	// local by default; a docker block runs them in a container whose
	// only host mount is the workspace.
	Executor *ExecutorConfig `json:"executor,omitempty"`
	// Web configures the webfetch and websearch tools. Fetching is on
	// by default with private addresses refused; searching needs a
	// provider and a key.
	Web *WebConfig `json:"web,omitempty"`
	// Memory configures durable notes across runs. Recall and extraction
	// are on by default; notes stay in local JSONL files.
	Memory *MemoryConfig `json:"memory,omitempty"`
	// Knowledge configures the local document store behind the knowledge
	// tools. It is on by default and empty until something is ingested.
	Knowledge *KnowledgeConfig `json:"knowledge,omitempty"`
	// ToolDirs lists directories of declarative tool manifests
	// (`tool.json`). The user's ~/.harness/tools and, for a trusted
	// project, <workdir>/.harness/tools are always scanned; these extra
	// directories are the user's explicit choice.
	ToolDirs []string `json:"tool_dirs,omitempty"`
	// Egress limits which hosts the network tools may reach. Empty means
	// unrestricted, which is the developer-machine default.
	Egress *EgressConfig `json:"egress,omitempty"`
	// Audit controls the append-only decision log: permission verdicts,
	// tool outcomes, trust and plugin loads, chained by hash. It is on by
	// default.
	Audit *AuditConfig `json:"audit,omitempty"`
	// Environment controls the environment probe behind `harness env`,
	// `harness doctor` and the <environment> block in the system prompt.
	Environment *EnvironmentConfig `json:"environment,omitempty"`
	// MaxTurns caps agent loop iterations (default 25).
	MaxTurns int `json:"max_turns,omitempty"`
	// MaxRetries bounds how often a failed model request is retried
	// (default 3). Zero keeps the default; a negative value disables
	// retries.
	MaxRetries int `json:"max_retries,omitempty"`
	// RetryBaseDelayMs is the first backoff delay (default 1000).
	RetryBaseDelayMs int `json:"retry_base_delay_ms,omitempty"`
	// RetryMaxDelayMs caps one backoff delay (default 60000).
	RetryMaxDelayMs int `json:"retry_max_delay_ms,omitempty"`
	// RateLimitRetries bounds how often a throttled (HTTP 429) model
	// request is retried (default 6). Zero keeps the default; a
	// negative value disables these retries. It is separate from
	// MaxRetries so throttling gets a longer budget without making
	// ordinary errors retry more.
	RateLimitRetries int `json:"rate_limit_retries,omitempty"`
	// RateLimitRetryBaseDelayMs is the first backoff for a throttled
	// request that carried no Retry-After header (default 5000). Later
	// attempts double it with jitter, capped by RetryMaxDelayMs.
	RateLimitRetryBaseDelayMs int `json:"rate_limit_retry_base_delay_ms,omitempty"`
	// RateLimitRetryBudgetMs caps the total time one request may spend
	// sleeping between throttled attempts (default 120000). The
	// request's context is still the final word.
	RateLimitRetryBudgetMs int `json:"rate_limit_retry_budget_ms,omitempty"`
	// ToolMaxRetries bounds how often a failed execution of a retryable
	// tool is tried again (default 1). A negative value disables tool
	// retries.
	ToolMaxRetries int `json:"tool_max_retries,omitempty"`
	// ToolRetryDelayMs is the first backoff before a tool retry
	// (default 500).
	ToolRetryDelayMs int `json:"tool_retry_delay_ms,omitempty"`
	// MaxRunTokens bounds the tokens one run may spend. Zero means no
	// limit.
	MaxRunTokens int `json:"max_run_tokens,omitempty"`
	// Verification configures the post-change project checks. It is off
	// when nil; a present block is enabled unless it says otherwise.
	Verification *VerificationConfig `json:"verification,omitempty"`
	// Guard configures duplicate-call and no-progress detection. The
	// runtime enables it with defaults when the block is absent; a
	// present block can tune or disable it.
	Guard *GuardConfig `json:"guard,omitempty"`
	// PromptCache configures stable-prefix reuse. The runtime enables it
	// with defaults when the block is absent; a present block can tune or
	// disable it.
	PromptCache *PromptCacheConfig `json:"prompt_cache,omitempty"`
	// Routing selects the primary model, ordered fallbacks, the utility
	// model for background work and a per-run cost limit.
	Routing *RoutingConfig `json:"routing,omitempty"`
	// ModelAllowlist restricts the model ids this deployment may call.
	//
	// Empty means no restriction: any model the provider serves may be
	// requested, which is the historical behavior. Non-empty means only
	// the listed ids may be requested at all; every other model is
	// refused before a request leaves the process, and a routing target
	// (primary, fallbacks, utility_model) outside the list is a load
	// error rather than a surprise at request time.
	ModelAllowlist []string `json:"model_allowlist,omitempty"`
	// Planning controls the initial task plan a utility-model call writes
	// before a session's first run. It is enabled when the block is
	// absent.
	Planning *PlanningConfig `json:"planning,omitempty"`
	// Subagents bounds delegated background agents.
	Subagents *SubagentConfig `json:"subagents,omitempty"`
	// SystemPrompt replaces the built-in system prompt when non-empty.
	SystemPrompt string `json:"system_prompt,omitempty"`
	// SessionDir stores session transcripts (default ~/.harness/sessions).
	SessionDir string `json:"session_dir,omitempty"`
	// Extensions lists extension names to activate (reserved; static
	// extensions are registered in code today).
	Extensions []string `json:"extensions,omitempty"`
	// ExtensionDirs are directories scanned for process extensions.
	// Each subdirectory may hold an executable that speaks the
	// extension RPC protocol over stdio (see ext.ProcessExtension).
	// Defaults to ~/.harness/extensions and ./.harness/extensions.
	ExtensionDirs []string `json:"extension_dirs,omitempty"`
	// ExtensionCommand is a single command started as a process
	// extension (e.g. "python3 my_ext.py").
	ExtensionCommand string `json:"extension_command,omitempty"`
	// MCPServers configures MCP servers, using the same shape as
	// mcp.json. Servers listed here are merged with the ones in
	// ~/.harness/mcp.json and ./.harness/mcp.json.
	MCPServers map[string]mcp.ServerConfig `json:"mcp_servers,omitempty"`
	// NoMCP disables MCP for this run.
	NoMCP bool `json:"no_mcp,omitempty"`
	// TrustProject trusts the project's local resources — its
	// extensions, MCP servers, permission rules, skills and prompt
	// templates — without asking. It is the "always trust" switch; the
	// per-project answers live in ~/.harness/trust.json.
	TrustProject bool `json:"trust_project,omitempty"`
	// Permissions configures the permission rules. The rules are
	// merged with the ones in ~/.harness/permissions.json and
	// ./.harness/permissions.json.
	Permissions *perm.Set `json:"permissions,omitempty"`
	// Sandbox enables the operating-system sandbox for shell commands.
	Sandbox bool `json:"sandbox,omitempty"`
	// SandboxWritePaths are the directories a sandboxed command may
	// write. Defaults to the working directory.
	SandboxWritePaths []string `json:"sandbox_write_paths,omitempty"`
	// SandboxAllowNetwork permits network access in the sandbox.
	SandboxAllowNetwork bool `json:"sandbox_allow_network,omitempty"`
	// SandboxPlugins confines plugin child processes with the same
	// operating-system sandbox the bash tool uses.
	//
	// It is off by default because it is a compatibility break, not a
	// hardening default: a plugin that writes outside its own directory
	// or talks to the network stops working. The capability list is not
	// a substitute — it limits the protocol surfaces, not the process.
	SandboxPlugins bool `json:"sandbox_plugins,omitempty"`
	// SandboxPluginsRequire refuses to load a plugin on a platform with
	// no sandbox, rather than running it unconfined.
	SandboxPluginsRequire bool `json:"sandbox_plugins_require,omitempty"`
	// SandboxPluginsNetwork lets a sandboxed plugin reach the network.
	// It is separate from SandboxAllowNetwork because a plugin usually
	// wants network access the shell does not.
	SandboxPluginsNetwork bool `json:"sandbox_plugins_network,omitempty"`
	// NoPermissions disables the permission layer.
	NoPermissions bool `json:"no_permissions,omitempty"`
	// Providers configures additional provider endpoints, enabling
	// model switching across providers (/model).
	Providers []llm.ProviderConfig `json:"providers,omitempty"`
	// ModelPrices overrides the built-in cost estimates (USD per one
	// million tokens). Reports label the result as an estimate: real
	// gateway prices may differ.
	ModelPrices map[string]llm.Price `json:"model_prices,omitempty"`
	// CatalogURL is an optional remote model catalog to sync at startup.
	CatalogURL string `json:"catalog_url,omitempty"`
	// Telemetry enables the telemetry collector for this run. It is off
	// by default: telemetry is local diagnostics, not something a run
	// starts on its own.
	Telemetry bool `json:"telemetry,omitempty"`
	// TelemetryPath is the JSONL file the spans are written to. It
	// defaults to ~/.harness/telemetry.jsonl.
	TelemetryPath string `json:"telemetry_path,omitempty"`
	// TelemetryFile turns the local JSONL file on. It is on whenever a
	// telemetry path is configured, and off otherwise.
	TelemetryFile *bool `json:"telemetry_file,omitempty"`
	// TelemetryEndpoint is an OTLP/HTTP collector to ship the
	// telemetry to, e.g. http://localhost:4318/v1/traces. The metrics
	// endpoint is derived from it.
	TelemetryEndpoint string `json:"telemetry_endpoint,omitempty"`
	// TelemetryHeaders are sent with every OTLP request, e.g. an
	// Authorization header.
	TelemetryHeaders map[string]string `json:"telemetry_headers,omitempty"`
	// TelemetryIntervalMs is how often the metrics go out, in
	// milliseconds. It defaults to 30000.
	TelemetryIntervalMs int `json:"telemetry_interval_ms,omitempty"`
	// TelemetryTimeoutMs bounds one OTLP request, in milliseconds. It
	// defaults to 10000.
	TelemetryTimeoutMs int `json:"telemetry_timeout_ms,omitempty"`
	// TelemetryPrometheusEndpoint is a Prometheus server's remote write
	// endpoint, e.g. http://localhost:9090/api/v1/write. The metrics go
	// there as Prometheus time series.
	TelemetryPrometheusEndpoint string `json:"telemetry_prometheus_endpoint,omitempty"`
	// TelemetryPrometheusHeaders are sent with every remote write
	// request, e.g. an Authorization header.
	TelemetryPrometheusHeaders map[string]string `json:"telemetry_prometheus_headers,omitempty"`
}

// ContextConfig configures the context window and compression pipeline.
type ContextConfig struct {
	// Window overrides the model catalog's context window.
	Window int `json:"window,omitempty"`
	// ReserveTokens is the safety margin for tokenizer differences.
	ReserveTokens int `json:"reserve_tokens,omitempty"`
	// CompactAt is the fraction of the prompt budget at which
	// automatic compaction starts. Default 0.75.
	CompactAt float64 `json:"compact_at,omitempty"`
	// KeepRecentTokens is the approximate recent transcript budget.
	KeepRecentTokens int `json:"keep_recent_tokens,omitempty"`
	// KeepRecentMessages is the minimum number of recent units kept.
	KeepRecentMessages int `json:"keep_recent_messages,omitempty"`
	// SummaryMaxTokens bounds one context-capsule completion.
	SummaryMaxTokens int `json:"summary_max_tokens,omitempty"`
	// SummaryChunkTokens bounds one summarizer input chunk.
	SummaryChunkTokens int `json:"summary_chunk_tokens,omitempty"`
	// ArtifactThreshold is the byte size at which tool output moves to
	// the artifact store.
	ArtifactThreshold int `json:"artifact_threshold,omitempty"`
	// ArtifactPreview is the number of bytes kept in the prompt.
	ArtifactPreview int `json:"artifact_preview,omitempty"`
	// ArtifactDir stores oversized tool output. Empty uses
	// <session_dir>/artifacts/<session-id>.
	ArtifactDir string `json:"artifact_dir,omitempty"`
	// EstimateCalibration learns a correction factor for the token
	// estimate from provider-reported prompt usage. Nil means enabled;
	// false restores the fixed heuristic for reproducible experiments.
	EstimateCalibration *bool `json:"estimate_calibration,omitempty"`
}

// ExecutorConfig configures the command and file execution backend.
type ExecutorConfig struct {
	// Backend is "local" or "docker". Empty means local.
	Backend string `json:"backend,omitempty"`
	// Image is the container image for the docker backend. It must
	// provide /bin/sh, cat, chmod, mkdir, wc and ideally stat.
	Image string `json:"image,omitempty"`
	// Network is the container's --network value; default "none".
	// Builds that download dependencies must opt in with "bridge".
	Network string `json:"network,omitempty"`
	// CPUs and Memory are optional docker run limits, e.g. "2" and
	// "4g".
	CPUs   string `json:"cpus,omitempty"`
	Memory string `json:"memory,omitempty"`
	// Docker is the docker CLI executable; default "docker".
	Docker string `json:"docker,omitempty"`
	// Workspace is the container mount point; default /workspace.
	Workspace string `json:"workspace,omitempty"`

	// SSHHost is the ssh destination ("host" or "user@host") for the ssh
	// backend. The workspace is copied to RemoteRoot with rsync, commands
	// run there, and Close copies the result back.
	SSHHost string `json:"ssh_host,omitempty"`
	// SSHPort, SSHIdentity, SSHOptions and SSHConnectTimeoutSeconds refine
	// the connection. BatchMode and accept-new are always applied.
	SSHPort                  string   `json:"ssh_port,omitempty"`
	SSHIdentity              string   `json:"ssh_identity,omitempty"`
	SSHOptions               []string `json:"ssh_options,omitempty"`
	SSHConnectTimeoutSeconds int      `json:"ssh_connect_timeout_seconds,omitempty"`
	// SSH and Rsync are the CLI executables; defaults "ssh" and "rsync".
	SSH   string `json:"ssh,omitempty"`
	Rsync string `json:"rsync,omitempty"`
	// RemoteRoot is the remote workspace directory; empty generates one
	// under /tmp/auto-harness-.
	RemoteRoot string `json:"remote_root,omitempty"`
	// SSHPullBack copies the remote workspace back on close. Nil means
	// yes.
	SSHPullBack *bool `json:"ssh_pull_back,omitempty"`
}

// Merge overlays a profile's executor block on the global one. Fields
// the profile leaves empty keep the global value, so a profile can
// switch only the image or the network.
func (c *ExecutorConfig) Merge(over *ExecutorConfig) *ExecutorConfig {
	if c == nil && over == nil {
		return nil
	}
	merged := ExecutorConfig{}
	if c != nil {
		merged = *c
	}
	if over == nil {
		return &merged
	}
	if over.Backend != "" {
		merged.Backend = over.Backend
	}
	if over.Image != "" {
		merged.Image = over.Image
	}
	if over.Network != "" {
		merged.Network = over.Network
	}
	for _, field := range []struct {
		dst *string
		src string
	}{
		{&merged.SSHHost, over.SSHHost},
		{&merged.SSHPort, over.SSHPort},
		{&merged.SSHIdentity, over.SSHIdentity},
		{&merged.SSH, over.SSH},
		{&merged.Rsync, over.Rsync},
		{&merged.RemoteRoot, over.RemoteRoot},
	} {
		if field.src != "" {
			*field.dst = field.src
		}
	}
	if len(over.SSHOptions) > 0 {
		merged.SSHOptions = append([]string{}, over.SSHOptions...)
	}
	if over.SSHConnectTimeoutSeconds > 0 {
		merged.SSHConnectTimeoutSeconds = over.SSHConnectTimeoutSeconds
	}
	if over.SSHPullBack != nil {
		value := *over.SSHPullBack
		merged.SSHPullBack = &value
	}
	if over.CPUs != "" {
		merged.CPUs = over.CPUs
	}
	if over.Memory != "" {
		merged.Memory = over.Memory
	}
	if over.Docker != "" {
		merged.Docker = over.Docker
	}
	if over.Workspace != "" {
		merged.Workspace = over.Workspace
	}
	return &merged
}

// SubagentConfig configures delegated agents.
type SubagentConfig struct {
	// MaxConcurrent is the number of child agents allowed to run at
	// once. Default 4.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxDepth bounds recursive delegation. Default 3.
	MaxDepth int `json:"max_depth,omitempty"`
	// TimeoutSeconds bounds one child run. Default 1800.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// ResultBytes bounds the summary returned to the parent. Default
	// 6000.
	ResultBytes int `json:"result_bytes,omitempty"`
}

// TelemetryInterval returns how often the metrics go out.
func (c *Config) TelemetryInterval() time.Duration {
	if c.TelemetryIntervalMs > 0 {
		return time.Duration(c.TelemetryIntervalMs) * time.Millisecond
	}
	return 30 * time.Second
}

// TelemetryTimeout returns the bound on one OTLP request.
func (c *Config) TelemetryTimeout() time.Duration {
	if c.TelemetryTimeoutMs > 0 {
		return time.Duration(c.TelemetryTimeoutMs) * time.Millisecond
	}
	return 10 * time.Second
}

// Dir returns the harness config directory (~/.harness).
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".harness"
	}
	return filepath.Join(home, ".harness")
}

// Path returns the config file Load reads: HARNESS_CONFIG when set,
// otherwise ~/.harness/config.json.
func Path() string {
	// HARNESS_CONFIG lets a caller run with an isolated configuration
	// instead of the user's ~/.harness/config.json. Evaluation runs use
	// it so a user's global permissions or model do not silently change
	// a benchmark.
	if path := os.Getenv("HARNESS_CONFIG"); path != "" {
		return path
	}
	return filepath.Join(Dir(), "config.json")
}

// Load builds the effective config. Precedence: built-in defaults <
// config file < environment variables. CLI flags are applied by the
// caller on top of the returned value. When Provider is not set
// explicitly, it is inferred from the model ID ("claude*" -> anthropic,
// anything else -> openai-compatible).
//
// A config file is read-only here: an older format is migrated in
// memory and the user's file is left byte-for-byte untouched until they
// run `harness config migrate`. A file from a newer harness is an
// error, never a best-effort guess.
func Load() (*Config, error) {
	cfg := &Config{
		Version: VersionCurrent,
		Model:   "claude-sonnet-5-5",
	}

	path := Path()
	fc, _, err := LoadFile(path)
	switch {
	case err == nil:
		merge(cfg, fc)
	case errors.Is(err, os.ErrNotExist):
		// No file: the defaults are the whole configuration.
	default:
		return nil, err
	}

	if v := os.Getenv("HARNESS_PROVIDER"); v != "" {
		cfg.Provider = v
	}
	if v := os.Getenv("HARNESS_MODEL"); v != "" {
		cfg.Model = v
	}
	if v := os.Getenv("HARNESS_BASE_URL"); v != "" {
		cfg.BaseURL = v
	}
	if v := os.Getenv("HARNESS_SESSION_DIR"); v != "" {
		cfg.SessionDir = v
	}

	if cfg.Provider == "" {
		cfg.Provider = llm.GuessProvider(cfg.Model)
	}
	// A routing target outside model_allowlist is a configuration error,
	// not something to discover at the first background completion. The
	// effective main model is checked after CLI/profile resolution, since
	// those can still change it.
	if err := cfg.ValidateModelAllowlist(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ResolveSecrets replaces secret:// references in the configuration with
// their values and registers each value in the redactor.
//
// It runs before the provider is built, so a reference behaves exactly like an
// inline key from that point on. Every resolved value is added to the
// redactor: keeping the key out of the file is pointless if it then appears in
// an event stream.
func (c *Config) ResolveSecrets(redactor *secret.Redactor) error {
	if c == nil {
		return nil
	}
	resolve := func(field *string, label string) error {
		if !secret.IsReference(*field) {
			return nil
		}
		value, err := secret.Resolve(*field)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		*field = value
		if redactor != nil {
			redactor.Add(value)
		}
		return nil
	}
	if err := resolve(&c.APIKey, "api_key"); err != nil {
		return err
	}
	if c.Web != nil && c.Web.Search != nil {
		if err := resolve(&c.Web.Search.APIKey, "web.search.api_key"); err != nil {
			return err
		}
	}
	return nil
}

// ResolveProviderEnvironment fills empty provider credentials from the
// conventional environment variables for the *final* provider.
//
// The harness resolves a profile and applies CLI flags after loading
// config. Binding ANTHROPIC_* or OPENAI_* too early would carry the
// original provider's endpoint and credential into a profile that
// deliberately switches provider. Explicit config-file or environment
// values are already non-empty and stay authoritative.
func (c *Config) ResolveProviderEnvironment() {
	if c == nil {
		return
	}
	if c.BaseURL == "" {
		c.BaseURL = llm.EnvBaseURLFor(c.Provider)
	}
	if c.APIKey == "" {
		c.APIKey = llm.EnvKeyFor(c.Provider)
	}
}

func merge(dst *Config, src Config) {
	if src.Provider != "" {
		dst.Provider = src.Provider
	}
	if src.Model != "" {
		dst.Model = src.Model
	}
	if src.BaseURL != "" {
		dst.BaseURL = src.BaseURL
	}
	if src.APIKey != "" {
		dst.APIKey = src.APIKey
	}
	if src.MaxTokens > 0 {
		dst.MaxTokens = src.MaxTokens
	}
	if src.Context != nil {
		dst.Context = src.Context
	}
	if src.Executor != nil {
		dst.Executor = src.Executor
	}
	if src.Web != nil {
		dst.Web = dst.Web.Merge(src.Web)
	}
	if src.Memory != nil {
		dst.Memory = dst.Memory.Merge(src.Memory)
	}
	if src.Knowledge != nil {
		dst.Knowledge = dst.Knowledge.Merge(src.Knowledge)
	}
	if src.Audit != nil {
		dst.Audit = dst.Audit.Merge(src.Audit)
	}
	// The network policy is a file-level setting; dropping it here would
	// leave the harness enforcing a policy nobody configured and, worse,
	// silently not enforcing the one the file asks for.
	if src.Egress != nil {
		dst.Egress = src.Egress
	}
	if src.MaxTurns > 0 {
		dst.MaxTurns = src.MaxTurns
	}
	if src.MaxRetries != 0 {
		dst.MaxRetries = src.MaxRetries
	}
	if src.RetryBaseDelayMs > 0 {
		dst.RetryBaseDelayMs = src.RetryBaseDelayMs
	}
	if src.RetryMaxDelayMs > 0 {
		dst.RetryMaxDelayMs = src.RetryMaxDelayMs
	}
	if src.RateLimitRetries != 0 {
		dst.RateLimitRetries = src.RateLimitRetries
	}
	if src.RateLimitRetryBaseDelayMs > 0 {
		dst.RateLimitRetryBaseDelayMs = src.RateLimitRetryBaseDelayMs
	}
	if src.RateLimitRetryBudgetMs > 0 {
		dst.RateLimitRetryBudgetMs = src.RateLimitRetryBudgetMs
	}
	if src.ToolMaxRetries != 0 {
		dst.ToolMaxRetries = src.ToolMaxRetries
	}
	if src.ToolRetryDelayMs > 0 {
		dst.ToolRetryDelayMs = src.ToolRetryDelayMs
	}
	if src.MaxRunTokens > 0 {
		dst.MaxRunTokens = src.MaxRunTokens
	}
	if src.Verification != nil {
		dst.Verification = src.Verification
	}
	if src.Guard != nil {
		dst.Guard = src.Guard
	}
	if src.PromptCache != nil {
		dst.PromptCache = src.PromptCache
	}
	if src.Routing != nil {
		dst.Routing = src.Routing
	}
	// The allowlist is a restriction, so an explicit empty array in the
	// file is meaningful ("this deployment sets no restriction") and is
	// copied like any other list. An absent key keeps the base value.
	if src.ModelAllowlist != nil {
		dst.ModelAllowlist = append([]string{}, src.ModelAllowlist...)
	}
	if src.Planning != nil {
		dst.Planning = src.Planning
	}
	if src.Subagents != nil {
		dst.Subagents = src.Subagents
	}
	if src.SystemPrompt != "" {
		dst.SystemPrompt = src.SystemPrompt
	}
	if src.SessionDir != "" {
		dst.SessionDir = src.SessionDir
	}
	if len(src.Extensions) > 0 {
		dst.Extensions = src.Extensions
	}
	if len(src.ExtensionDirs) > 0 {
		dst.ExtensionDirs = src.ExtensionDirs
	}
	if src.ExtensionCommand != "" {
		dst.ExtensionCommand = src.ExtensionCommand
	}
	if len(src.MCPServers) > 0 {
		dst.MCPServers = src.MCPServers
	}
	if src.NoMCP {
		dst.NoMCP = true
	}
	if src.TrustProject {
		dst.TrustProject = true
	}
	if src.Permissions != nil {
		dst.Permissions = src.Permissions
	}
	if src.Sandbox {
		dst.Sandbox = true
	}
	if len(src.SandboxWritePaths) > 0 {
		dst.SandboxWritePaths = src.SandboxWritePaths
	}
	if src.SandboxAllowNetwork {
		dst.SandboxAllowNetwork = true
	}
	if src.SandboxPlugins {
		dst.SandboxPlugins = true
	}
	if src.SandboxPluginsRequire {
		dst.SandboxPluginsRequire = true
	}
	if src.SandboxPluginsNetwork {
		dst.SandboxPluginsNetwork = true
	}
	if src.NoPermissions {
		dst.NoPermissions = true
	}
	if len(src.Providers) > 0 {
		dst.Providers = src.Providers
	}
	if src.CatalogURL != "" {
		dst.CatalogURL = src.CatalogURL
	}
	if src.Telemetry {
		dst.Telemetry = true
	}
	if src.TelemetryPath != "" {
		dst.TelemetryPath = src.TelemetryPath
	}
	if src.TelemetryFile != nil {
		dst.TelemetryFile = src.TelemetryFile
	}
	if src.TelemetryEndpoint != "" {
		dst.TelemetryEndpoint = src.TelemetryEndpoint
	}
	if len(src.TelemetryHeaders) > 0 {
		dst.TelemetryHeaders = src.TelemetryHeaders
	}
	if src.TelemetryIntervalMs > 0 {
		dst.TelemetryIntervalMs = src.TelemetryIntervalMs
	}
	if src.TelemetryTimeoutMs > 0 {
		dst.TelemetryTimeoutMs = src.TelemetryTimeoutMs
	}
	if src.TelemetryPrometheusEndpoint != "" {
		dst.TelemetryPrometheusEndpoint = src.TelemetryPrometheusEndpoint
	}
	if len(src.TelemetryPrometheusHeaders) > 0 {
		dst.TelemetryPrometheusHeaders = src.TelemetryPrometheusHeaders
	}
}
