package codex

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MCPServer is an MCP server for one run: a command Codex starts (stdio) or
// a URL (streamable HTTP; Codex has no SSE transport), set as
// `-c mcp_servers.<name>.<key>=<TOML>` overrides, its tools approved up front.
//
// Codex takes every value literally: it expands no ${VAR}. It starts a stdio
// server with a cleared environment (HOME, PATH, USER and a few others), plus
// Env and the variables named in EnvVars, which it copies from its own
// environment (RunOpts.Env included). For an HTTP server, EnvHTTPHeaders and
// BearerTokenEnvVar take header values from Codex's environment. Use them to
// keep a secret off the command line: put it in RunOpts.Env and name it here.
type MCPServer struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// EnvVars names variables of Codex's environment passed on to a stdio
	// server (env_vars).
	EnvVars []string          `json:"env_vars,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"` // http_headers
	// EnvHTTPHeaders maps a header name to the variable of Codex's
	// environment holding its value (env_http_headers).
	EnvHTTPHeaders map[string]string `json:"env_http_headers,omitempty"`
	// BearerTokenEnvVar names the variable of Codex's environment holding a
	// bearer token, sent as "Authorization: Bearer <token>"
	// (bearer_token_env_var).
	BearerTokenEnvVar string `json:"bearer_token_env_var,omitempty"`
	// EnabledTools: only these tools of the server (enabled_tools); nil: all.
	EnabledTools []string `json:"enabled_tools,omitempty"`
	// StartupTimeoutSec and ToolTimeoutSec (startup_timeout_sec,
	// tool_timeout_sec); zero: Codex's defaults.
	StartupTimeoutSec int `json:"startup_timeout_sec,omitempty"`
	ToolTimeoutSec    int `json:"tool_timeout_sec,omitempty"`
}

// mcpServerNameRegex keeps a server name a bare TOML key: Codex splits the
// -c key path on ".", and a name can't start with - and pass for a flag.
var mcpServerNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// mcpServerNames is the servers' names, sorted.
func mcpServerNames(servers map[string]MCPServer) []string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// mcpArgs is the -c overrides for servers: none without servers, else
// approval_policy="never" (`codex exec` can't ask, so a call needing approval
// would only be cancelled) followed by each server's keys, sorted by name,
// each server's tools approved up front (default_tools_approval_mode).
func mcpArgs(servers map[string]MCPServer) ([]string, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	args := []string{"-c", `approval_policy="never"`}
	for _, name := range mcpServerNames(servers) {
		if !mcpServerNameRegex.MatchString(name) {
			return nil, fmt.Errorf("invalid MCP server name %q: use letters, digits, _ and -, starting with a letter or digit", name)
		}
		s := servers[name]
		if !validUTF8(s) {
			// TOML strings are UTF-8; tomlString would replace the bad bytes.
			return nil, fmt.Errorf("MCP server %q has a value that is not valid UTF-8", name)
		}
		var kv []string // key, TOML value pairs
		set := func(key, value string) { kv = append(kv, key, value) }
		switch {
		case s.Command != "" && s.URL != "":
			return nil, fmt.Errorf("MCP server %q has both a command and a url", name)
		case s.Command != "":
			if len(s.Headers) > 0 || len(s.EnvHTTPHeaders) > 0 || s.BearerTokenEnvVar != "" {
				return nil, fmt.Errorf("MCP server %q has a command: headers are for a url", name)
			}
			set("command", tomlString(s.Command))
			if s.Args != nil {
				set("args", tomlArray(s.Args))
			}
			if len(s.Env) > 0 {
				set("env", tomlTable(s.Env))
			}
			if len(s.EnvVars) > 0 {
				set("env_vars", tomlArray(s.EnvVars))
			}
		case s.URL != "":
			if s.Args != nil || len(s.Env) > 0 || len(s.EnvVars) > 0 {
				return nil, fmt.Errorf("MCP server %q has a url: args and env are for a command", name)
			}
			set("url", tomlString(s.URL))
			if len(s.Headers) > 0 {
				set("http_headers", tomlTable(s.Headers))
			}
			if len(s.EnvHTTPHeaders) > 0 {
				set("env_http_headers", tomlTable(s.EnvHTTPHeaders))
			}
			if s.BearerTokenEnvVar != "" {
				set("bearer_token_env_var", tomlString(s.BearerTokenEnvVar))
			}
		default:
			return nil, fmt.Errorf("MCP server %q has neither a command nor a url", name)
		}
		if s.EnabledTools != nil {
			set("enabled_tools", tomlArray(s.EnabledTools))
		}
		if s.StartupTimeoutSec < 0 || s.ToolTimeoutSec < 0 {
			return nil, fmt.Errorf("MCP server %q has a negative timeout", name)
		}
		if s.StartupTimeoutSec > 0 {
			set("startup_timeout_sec", strconv.Itoa(s.StartupTimeoutSec))
		}
		if s.ToolTimeoutSec > 0 {
			set("tool_timeout_sec", strconv.Itoa(s.ToolTimeoutSec))
		}
		set("default_tools_approval_mode", `"approve"`)
		for i := 0; i < len(kv); i += 2 {
			args = append(args, "-c", "mcp_servers."+name+"."+kv[i]+"="+kv[i+1])
		}
	}
	return args, nil
}

// tomlString is s as a TOML basic string: quoted, with quotes, backslashes and
// control characters escaped. A value TOML can't parse would not fail: Codex
// would take it as a literal string, its quotes stripped.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// tomlArray is ss as a TOML array of basic strings.
func tomlArray(ss []string) string {
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = tomlString(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// tomlTable is m as a TOML inline table, its keys quoted and sorted.
func tomlTable(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = tomlString(k) + " = " + tomlString(m[k])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// validUTF8 reports whether every string of s is valid UTF-8, as TOML needs.
func validUTF8(s MCPServer) bool {
	ss := []string{s.Command, s.URL, s.BearerTokenEnvVar}
	ss = append(ss, s.Args...)
	ss = append(ss, s.EnvVars...)
	ss = append(ss, s.EnabledTools...)
	for _, m := range []map[string]string{s.Env, s.Headers, s.EnvHTTPHeaders} {
		for k, v := range m {
			ss = append(ss, k, v)
		}
	}
	for _, x := range ss {
		if !utf8.ValidString(x) {
			return false
		}
	}
	return true
}
