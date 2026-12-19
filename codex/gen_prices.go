//go:build ignore

// gen_prices writes prices.json, the snapshot of LiteLLM's OpenAI prices the
// codex package embeds to price runs (see cost.go). Run it with
// `go generate ./codex` from the module root; it downloads LiteLLM's
// model_prices_and_context_window.json, or reads the file or URL given as its
// first argument.
//
// It keeps the models whose litellm_provider is "openai" and whose mode is
// "chat" or "responses", priced per input and output token, with only the
// keys Price reads. An entry that is only an alias_of such a model gets its
// prices. The output is sorted, one model per line, so diffs stay readable.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

const source = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// keys are the LiteLLM keys Price reads; every other key is dropped.
var keys = []string{
	"input_cost_per_token",
	"cache_read_input_token_cost",
	"cache_creation_input_token_cost",
	"output_cost_per_token",
	"input_cost_per_token_above_272k_tokens",
	"cache_read_input_token_cost_above_272k_tokens",
	"cache_creation_input_token_cost_above_272k_tokens",
	"output_cost_per_token_above_272k_tokens",
}

func main() {
	from := source
	if len(os.Args) > 1 {
		from = os.Args[1]
	}
	raw, err := read(from)
	if err != nil {
		fail(err)
	}
	out, err := generate(raw)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile("prices.json", out, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gen_prices:", err)
	os.Exit(1)
}

// read fetches from over HTTP(S), or reads it as a file path.
func read(from string) ([]byte, error) {
	if !strings.HasPrefix(from, "http://") && !strings.HasPrefix(from, "https://") {
		return os.ReadFile(from)
	}
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Get(from)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", from, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// generate filters LiteLLM's price file down to prices.json.
func generate(raw []byte) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("decoding LiteLLM prices: %w", err)
	}
	all := map[string]map[string]json.RawMessage{}
	for name, v := range top {
		var entry map[string]json.RawMessage
		if json.Unmarshal(v, &entry) == nil {
			all[name] = entry
		}
	}

	kept := map[string]map[string]json.RawMessage{}
	for name, entry := range all {
		if p, ok := priced(entry); ok {
			kept[name] = p
		}
	}
	for name := range all {
		if _, ok := kept[name]; ok {
			continue
		}
		if target := aliasTarget(all, name); target != "" {
			if p, ok := kept[target]; ok {
				kept[name] = p
			}
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("no OpenAI chat or responses models found")
	}

	names := make([]string, 0, len(kept))
	for name := range kept {
		names = append(names, name)
	}
	slices.Sort(names)

	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, name := range names {
		k, _ := json.Marshal(name)
		v, err := json.Marshal(kept[name]) // map keys come out sorted
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&buf, "  %s: %s", k, v)
		if i < len(names)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

// priced returns entry's price keys when it is an OpenAI chat or responses
// model with input and output prices.
func priced(entry map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	if str(entry["litellm_provider"]) != "openai" {
		return nil, false
	}
	if mode := str(entry["mode"]); mode != "chat" && mode != "responses" {
		return nil, false
	}
	if entry["input_cost_per_token"] == nil || entry["output_cost_per_token"] == nil {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for _, k := range keys {
		if v, ok := entry[k]; ok && string(v) != "null" {
			out[k] = v
		}
	}
	return out, true
}

// aliasTarget follows name's alias_of chain to the entry it ends at, or ""
// when name is no alias or the chain loops.
func aliasTarget(all map[string]map[string]json.RawMessage, name string) string {
	seen := map[string]bool{}
	for {
		target := str(all[name]["alias_of"])
		if target == "" {
			if len(seen) == 0 {
				return ""
			}
			return name
		}
		if seen[target] {
			return ""
		}
		seen[name] = true
		name = target
	}
}

// str decodes raw as a JSON string, or "" when it is none.
func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}
