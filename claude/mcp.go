package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// MCPServer is one MCP server's configuration, in the shape of an entry of
// Claude Code's mcpServers JSON: Command, Args and Env for a stdio server
// (Type empty or "stdio"); Type ("http", "sse", ...), URL and Headers for a
// remote one. The CLI expands ${VAR} and ${VAR:-default} in Command, Args,
// Env, URL and Headers from its environment, so a secret can stay out of the
// config file: put "Authorization": "Bearer ${GH_TOKEN}" in Headers and pass
// GH_TOKEN in RunOpts.Env. The flip side: a literal ${...} in a value is
// expanded too.
type MCPServer struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Type    string            `json:"type,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// mcpServerNameRegex accepts server names of letters, digits, _ and -, not
// starting with - or _, so a name can't smuggle a flag; validateMCPServers
// also rejects "__" and a trailing "_", which would make the CLI's
// mcp__<server>__<tool> tool names ambiguous.
var mcpServerNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// validateMCPServers checks every server's name and shape before anything is
// written or spawned.
func validateMCPServers(servers map[string]MCPServer) error {
	for _, name := range mcpServerNames(servers) {
		if !mcpServerNameRegex.MatchString(name) || strings.Contains(name, "__") || strings.HasSuffix(name, "_") {
			return fmt.Errorf("invalid MCP server name %q: use letters, digits, _ and -, without __ or a trailing _", name)
		}
		s := servers[name]
		if s.Type == "" || s.Type == "stdio" {
			if s.URL != "" {
				return fmt.Errorf("MCP server %q is a stdio server (type %q) but has a url: give it a type (http, sse, ...) or a command instead", name, s.Type)
			}
			if s.Command == "" {
				return fmt.Errorf("MCP server %q has no command", name)
			}
			continue
		}
		if s.URL == "" {
			return fmt.Errorf("MCP server %q of type %q has no url", name, s.Type)
		}
	}
	return nil
}

// mcpServerNames is the servers' names, sorted.
func mcpServerNames(servers map[string]MCPServer) []string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// mcpArgs is the MCP flags for opts, given the config file written for its
// servers: --mcp-config path when there is one, and --strict-mcp-config when
// opts.StrictMCPConfig says so, or, left nil, whenever servers are given.
func mcpArgs(opts RunOpts, path string) []string {
	var args []string
	if path != "" {
		args = append(args, "--mcp-config", path)
	}
	strict := len(opts.MCPServers) > 0
	if opts.StrictMCPConfig != nil {
		strict = *opts.StrictMCPConfig
	}
	if strict {
		args = append(args, "--strict-mcp-config")
	}
	return args
}

// writeMCPConfig writes servers as {"mcpServers": ...} to a new file in the
// OS temp dir, never in RunOpts.TempDir, so it is never part of the debug
// dumps. It may hold secrets (Env, Headers), so only the owner may read it
// (mode 0600); cleanup removes it. No servers: an empty path and a no-op
// cleanup.
func writeMCPConfig(servers map[string]MCPServer) (path string, cleanup func(), err error) {
	if len(servers) == 0 {
		return "", func() {}, nil
	}
	data, err := json.Marshal(struct {
		MCPServers map[string]MCPServer `json:"mcpServers"`
	}{servers})
	if err != nil {
		return "", func() {}, fmt.Errorf("encoding MCP config: %w", err)
	}
	f, err := os.CreateTemp("", "aclio-mcp-*.json")
	if err != nil {
		return "", func() {}, fmt.Errorf("creating MCP config file: %w", err)
	}
	cleanup = func() { _ = os.Remove(f.Name()) }
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(data)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("writing MCP config file: %w", err)
	}
	return f.Name(), cleanup, nil
}
