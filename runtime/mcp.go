package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/envsubst"
	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// mcpSetup holds the MCP configuration and the connection manager.
type mcpSetup struct {
	// manager holds the connected servers.
	manager *mcp.Manager
	// configs are the server configurations that were attempted.
	configs []mcp.ServerConfig
	// sources records where each server's configuration came from.
	sources map[string]string
	// errors holds the connection failures, by server name.
	errors map[string]error
	// userPath is the user-level mcp.json.
	userPath string
	// projectPath is the project-level mcp.json.
	projectPath string
	// selected is the profile's server allowlist. nil means all.
	selected []string
	// missing are profile selections that no configuration provided.
	missing []string
}

// loadMCPServers reads the MCP configuration and connects the servers.
//
// The configuration comes from three places, later ones winning:
//   - ~/.harness/mcp.json (user level)
//   - ./.harness/mcp.json (project level, only when trusted)
//   - the "mcp_servers" key in the harness config file
//
// A server that fails to connect is reported but does not stop the
// others.
//
// policy is the same network policy the web tools use: a server the
// policy refuses fails at connect before a socket is opened. A nil policy
// leaves the connections unrestricted.
func loadMCPServers(ctx context.Context, cfg *config.Config, projectRoot string, registry *tools.Registry, trusted bool, selected []string, inheritedEnv map[string]string, policy *egress.Policy) *mcpSetup {
	setup := &mcpSetup{
		manager:     mcp.NewManager(registry),
		sources:     map[string]string{},
		errors:      map[string]error{},
		userPath:    mcp.DefaultUserPath(),
		projectPath: mcp.DefaultProjectPath(projectRoot),
		selected:    selected,
	}
	// The policy is installed on the manager before any connection is
	// attempted, so a refused server cannot be reached by a later
	// reconnect path either.
	setup.manager.SetEgressPolicy(policy)
	if cfg.NoMCP {
		return setup
	}

	// The configuration files. The project's loads only when the
	// project is trusted; when the project file is the user's own, it
	// was already read as the user's.
	trustProject := (trusted || cfg.TrustProject) && setup.projectPath != setup.userPath
	merged, err := mcp.LoadConfig(setup.userPath, setup.projectPath, trustProject)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[warn] mcp config: %v\n", err)
	}
	byName := map[string]mcp.ServerConfig{}
	for _, s := range merged.Servers {
		byName[s.Name] = s
		setup.sources[s.Name] = merged.Sources[s.Name]
	}

	// The servers declared in the harness config file win.
	for name, s := range cfg.MCPServers {
		if s.Name == "" {
			s.Name = name
		}
		byName[s.Name] = s
		setup.sources[s.Name] = "config.json"
	}

	names := make([]string, 0, len(byName))
	if selected == nil {
		for n := range byName {
			names = append(names, n)
		}
	} else {
		for _, name := range selected {
			if _, ok := byName[name]; !ok {
				setup.missing = append(setup.missing, name)
				continue
			}
			names = append(names, name)
		}
	}
	sort.Strings(names)

	for _, name := range names {
		s := byName[name]
		var err error
		s, err = expandMCPServerConfig(s, inheritedEnv)
		if err != nil {
			setup.errors[name] = err
			continue
		}
		if err := mcp.Validate(s); err != nil {
			setup.errors[name] = err
			continue
		}
		if !s.IsEnabled() {
			continue
		}
		setup.configs = append(setup.configs, s)
	}
	// The connections are independent — separate processes or HTTP
	// clients — so they run at the same time. A startup that waits for
	// each server in turn pays the slowest one N times.
	for name, err := range connectMCPServers(ctx, setup.manager, setup.configs, nil) {
		setup.errors[name] = err
	}

	// The resource tools cover every server with resources. They are
	// registered last, so a server's own tool cannot collide with
	// them.
	if err := setup.manager.RegisterResourceTools(); err != nil {
		fmt.Fprintf(os.Stderr, "[warn] mcp resources: %v\n", err)
	}
	return setup
}

// expandMCPServerConfig applies the same strict environment syntax the
// profile and plugin layers use. Profile values win over the process
// environment, and a server's own env entries win over both.
func expandMCPServerConfig(server mcp.ServerConfig, inherited map[string]string) (mcp.ServerConfig, error) {
	lookup := func(name string) (string, bool) {
		if value, ok := inherited[name]; ok {
			return value, true
		}
		return os.LookupEnv(name)
	}
	expand := func(field, value string) (string, error) {
		resolved, err := envsubst.Expand(value, lookup)
		if err != nil {
			return "", fmt.Errorf("mcp %s: %s: %w", server.Name, field, err)
		}
		return resolved, nil
	}

	if resolved, err := expand("command", server.Command); err != nil {
		return server, err
	} else {
		server.Command = resolved
	}
	if resolved, err := expand("cwd", server.CWD); err != nil {
		return server, err
	} else {
		server.CWD = resolved
	}
	if resolved, err := expand("url", server.URL); err != nil {
		return server, err
	} else {
		server.URL = resolved
	}
	for i, arg := range server.Args {
		resolved, err := expand(fmt.Sprintf("args[%d]", i), arg)
		if err != nil {
			return server, err
		}
		server.Args[i] = resolved
	}
	for key, value := range server.Headers {
		resolved, err := expand("headers."+key, value)
		if err != nil {
			return server, err
		}
		server.Headers[key] = resolved
	}

	env := make(map[string]string, len(inherited)+len(server.Env))
	for key, value := range inherited {
		env[key] = value
	}
	for key, value := range server.Env {
		env[key] = value
	}
	for key, value := range env {
		resolved, err := expand("env."+key, value)
		if err != nil {
			return server, err
		}
		env[key] = resolved
	}
	server.Env = env
	return server, nil
}

// report prints the state of every configured MCP server.
func (s *mcpSetup) report() {
	if len(s.configs) == 0 && len(s.errors) == 0 {
		if s.selected != nil {
			fmt.Println("no MCP servers selected by the profile")
		} else {
			fmt.Println("no MCP servers configured")
		}
		return
	}
	connected := map[string]bool{}
	for _, st := range s.manager.Statuses() {
		connected[st.Name] = true
		fmt.Printf("%-20s connected  %d tools  %s\n", st.Name, st.Tools, st.Description)
	}
	// The servers that offer resources get their own line: the model
	// can reach their content through the resource tools.
	for _, rs := range s.manager.ResourceServers() {
		fmt.Printf("%-20s resources available\n", rs.Name)
	}
	// The servers that failed come first: they need attention.
	var failed []string
	for name := range s.errors {
		failed = append(failed, name)
	}
	sort.Strings(failed)
	for _, name := range failed {
		fmt.Printf("%-20s failed     %v\n", name, s.errors[name])
	}
	for _, name := range s.missing {
		fmt.Printf("%-20s missing    selected by the profile, not configured\n", name)
	}
}

// toolNames returns the names of the tools a server contributed.
func (s *mcpSetup) toolNames(server string) []string {
	client, ok := s.manager.Client(server)
	if !ok {
		return nil
	}
	var out []string
	for _, t := range client.Tools() {
		out = append(out, mcp.ToolName(server, t.Name))
	}
	return out
}

// selectedFailures returns configured servers the profile named that
// did not connect. Normal discovery keeps the historical best-effort
// behavior; an explicit profile selection is a stronger contract.
func (s *mcpSetup) selectedFailures() []string {
	if s == nil || s.selected == nil {
		return nil
	}
	var failed []string
	for _, name := range s.selected {
		if _, ok := s.errors[name]; ok {
			failed = append(failed, name)
		}
	}
	sort.Strings(failed)
	return failed
}

// addCommand adds a server to the user-level mcp.json.
func (s *mcpSetup) addCommand(name string, server mcp.ServerConfig) error {
	f := &mcp.File{MCPServers: map[string]mcp.ServerConfig{}}
	if existing, err := mcp.LoadFile(s.userPath); err == nil {
		f = existing
		if f.MCPServers == nil {
			f.MCPServers = map[string]mcp.ServerConfig{}
		}
	}
	if err := mcp.Validate(server); err != nil {
		return err
	}
	f.MCPServers[name] = server
	return mcp.SaveFile(s.userPath, f)
}

// removeCommand removes a server from the user-level mcp.json.
func (s *mcpSetup) removeCommand(name string) error {
	f, err := mcp.LoadFile(s.userPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no MCP configuration at %s", s.userPath)
		}
		return err
	}
	if _, ok := f.MCPServers[name]; !ok {
		return fmt.Errorf("no MCP server named %q", name)
	}
	delete(f.MCPServers, name)
	return mcp.SaveFile(s.userPath, f)
}

// listCommand prints the configured servers with their state.
func (s *mcpSetup) listCommand() {
	fmt.Printf("user config:    %s\n", s.userPath)
	fmt.Printf("project config: %s\n", s.projectPath)
	fmt.Println()
	s.report()
}

// parseServerFlags turns the flags of the "mcp add" command into a
// server configuration.
func parseServerFlags(args []string) (name string, server mcp.ServerConfig, err error) {
	if len(args) == 0 {
		return "", server, fmt.Errorf("usage: /mcp add <name> [--url <url>] [-- <command> [args...]]")
	}
	name = args[0]
	rest := args[1:]

	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--url":
			if i+1 >= len(rest) {
				return "", server, fmt.Errorf("--url needs a value")
			}
			server.URL = rest[i+1]
			i++
		case "--env":
			if i+1 >= len(rest) {
				return "", server, fmt.Errorf("--env needs a value")
			}
			key, value, found := strings.Cut(rest[i+1], "=")
			if !found {
				return "", server, fmt.Errorf("--env needs KEY=VALUE")
			}
			if server.Env == nil {
				server.Env = map[string]string{}
			}
			server.Env[key] = value
			i++
		case "--description":
			if i+1 >= len(rest) {
				return "", server, fmt.Errorf("--description needs a value")
			}
			server.Description = rest[i+1]
			i++
		case "--":
			// The rest is the command.
			cmd := rest[i+1:]
			if len(cmd) == 0 {
				return "", server, fmt.Errorf("no command given")
			}
			server.Command = cmd[0]
			server.Args = cmd[1:]
			return name, server, nil
		default:
			return "", server, fmt.Errorf("unknown flag %q", rest[i])
		}
	}
	return name, server, nil
}

// expandHome replaces a leading ~/ with the home directory.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// mcpConnector connects one server. It is a parameter so a test can prove the
// connections overlap without spawning processes.
type mcpConnector func(ctx context.Context, manager *mcp.Manager, cfg mcp.ServerConfig) error

// connectMCPServers connects every server concurrently and returns the
// failures by name.
//
// The manager registers tools under its own lock and the tool registry is
// concurrency-safe, so the only shared state is the error map, which this
// function owns. A bounded pool keeps a machine with twenty servers from
// starting twenty processes at once.
func connectMCPServers(ctx context.Context, manager *mcp.Manager, configs []mcp.ServerConfig, connect mcpConnector) map[string]error {
	errors := map[string]error{}
	if len(configs) == 0 {
		return errors
	}
	if connect == nil {
		connect = func(ctx context.Context, manager *mcp.Manager, cfg mcp.ServerConfig) error {
			return manager.Connect(ctx, cfg)
		}
	}
	limit := len(configs)
	if limit > 4 {
		limit = 4
	}
	var mu sync.Mutex
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, cfg := range configs {
		cfg := cfg
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := connect(ctx, manager, cfg); err != nil {
				mu.Lock()
				errors[cfg.Name] = err
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors
}
