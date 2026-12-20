package codex

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// configKeyRegex keeps a Config key a dotted path of bare TOML keys, as Codex
// splits a -c key on "." with no quoting: no "=", no spaces, and no leading
// "-" that would pass for a flag.
var configKeyRegex = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)*$`)

// reservedConfigKeys are the first key segments RunOpts already sets
// (Sandbox, the MCP servers' approval policy and servers, Model): a Config key
// starting with one would fight the value RunOpts gives. Segments are compared
// whole, so model_provider and model_providers.* stay free.
var reservedConfigKeys = map[string]string{
	"sandbox_mode":    "Sandbox",
	"approval_policy": "MCPServers",
	"mcp_servers":     "MCPServers",
	"model":           "Model",
}

// configKeys is config's keys, sorted.
func configKeys(config map[string]string) []string {
	keys := make([]string, 0, len(config))
	for k := range config {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// configArgs is the -c <key>=<value> overrides for config, sorted by key:
// none without config. A key must be a dotted path of letters, digits, _ and
// -, outside what RunOpts already sets; a value non-blank valid UTF-8 without
// a newline or NUL. Errors name the key, never the value: values can hold
// URLs or tokens, and the error lands in the debug dumps.
func configArgs(config map[string]string) ([]string, error) {
	if len(config) == 0 {
		return nil, nil
	}
	var args []string
	for _, key := range configKeys(config) {
		if !configKeyRegex.MatchString(key) {
			return nil, fmt.Errorf("invalid config key %q: use a dotted path of letters, digits, _ and -", key)
		}
		first, _, _ := strings.Cut(key, ".")
		if field, ok := reservedConfigKeys[first]; ok {
			return nil, fmt.Errorf("config key %q is set by RunOpts.%s: use that field instead", key, field)
		}
		value := config[key]
		switch {
		case strings.TrimSpace(value) == "":
			return nil, fmt.Errorf("config key %q has an empty value (Codex trims it)", key)
		case !utf8.ValidString(value):
			return nil, fmt.Errorf("config key %q has a value that is not valid UTF-8", key)
		case strings.ContainsAny(value, "\n\r\x00"):
			return nil, fmt.Errorf("config key %q has a value with a newline or NUL", key)
		}
		args = append(args, "-c", key+"="+value)
	}
	return args, nil
}
