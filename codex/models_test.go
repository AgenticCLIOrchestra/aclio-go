package codex

import (
	"slices"
	"testing"
)

// Every constant is a well-formed --model value that buildArgs passes on.
func TestModelsBuildArgs(t *testing.T) {
	for _, m := range Models() {
		if !modelRegex.MatchString(string(m)) {
			t.Errorf("%q doesn't match modelRegex", m)
		}
		args, err := buildArgs(RunOpts{Prompt: "hi", Model: m}, "")
		if err != nil {
			t.Errorf("buildArgs(%q): %v", m, err)
			continue
		}
		if i := slices.Index(args, "--model"); i < 0 || i+1 >= len(args) || args[i+1] != string(m) {
			t.Errorf("buildArgs(%q) = %v, want --model %s", m, args, m)
		}
	}
}

// Default leaves --model off.
func TestModelDefault(t *testing.T) {
	args, err := buildArgs(RunOpts{Prompt: "hi", Model: Default}, "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "--model") {
		t.Errorf("buildArgs(Default) = %v, want no --model", args)
	}
}

// The constants are a convenience, not a whitelist: other model names still
// pass, and malformed ones are still rejected.
func TestModelNotWhitelist(t *testing.T) {
	for _, m := range []Model{"o3", "gpt-5.4", "my-provider.model_1"} {
		if _, err := buildArgs(RunOpts{Prompt: "hi", Model: m}, ""); err != nil {
			t.Errorf("buildArgs(%q): %v", m, err)
		}
	}
	for _, m := range []Model{"--full-auto", "-m", "gpt 6", "a;b"} {
		if _, err := buildArgs(RunOpts{Prompt: "hi", Model: m}, ""); err == nil {
			t.Errorf("buildArgs(%q) accepted", m)
		}
	}
}

// Every constant has a price in the embedded snapshot, so runs on it aren't
// reported as Unpriced.
func TestModelsPriced(t *testing.T) {
	for _, m := range Models() {
		if _, ok := PriceOf(string(m)); !ok {
			t.Errorf("no price for %q", m)
		}
	}
}

func TestModelsOrder(t *testing.T) {
	want := []Model{
		"gpt-6.3-astra",
		"gpt-6.2-sol",
		"gpt-6.2-astra",
		"gpt-6.1-terra",
		"gpt-6.1-sol",
		"gpt-6-astra",
		"gpt-6-sol",
		"gpt-6-luna",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-5.6-luna",
		"gpt-5.5",
	}
	got := Models()
	if !slices.Equal(got, want) {
		t.Errorf("Models() = %v, want %v", got, want)
	}
	// A fresh slice each call: changing one doesn't change the next.
	got[0] = "changed"
	if Models()[0] != GPT63Astra {
		t.Error("Models() shares its backing array between calls")
	}
}
