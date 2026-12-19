package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/internal/cliexec"
)

// TestWriteSchemaFileStampPrefixed — the schema file shares the call's stamp
// prefix and normalised name, and the dir is created if missing.
func TestWriteSchemaFileStampPrefixed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dbg")
	opts := RunOpts{Name: "My Op", OutputSchema: `{"type":"object"}`, TempDir: dir}

	path, cleanup, err := writeSchemaFile(opts, "20260727-120000.000-1-000001")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	if filepath.Dir(path) != dir {
		t.Errorf("schema path = %q, want it in %q", path, dir)
	}
	base := filepath.Base(path)
	if !strings.HasPrefix(base, "20260727-120000.000-1-000001-my-op-") || !strings.HasSuffix(base, "-schema.json") {
		t.Errorf("schema file = %q, want 20260727-120000.000-1-000001-my-op-*-schema.json", base)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("schema file not written: %v", err)
	}
	if string(data) != opts.OutputSchema {
		t.Errorf("schema file = %q, want %q", data, opts.OutputSchema)
	}
}

// TestWriteSchemaFileSameStampDistinct — two calls with the same stamp and
// name into the same TempDir get their own files, so neither overwrites the
// other's schema before codex reads it.
func TestWriteSchemaFileSameStampDistinct(t *testing.T) {
	dir := t.TempDir()
	a := RunOpts{Name: "op", OutputSchema: `{"title":"a"}`, TempDir: dir}
	b := RunOpts{Name: "op", OutputSchema: `{"title":"b"}`, TempDir: dir}

	pathA, cleanupA, err := writeSchemaFile(a, "s")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupA()
	pathB, cleanupB, err := writeSchemaFile(b, "s")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupB()

	if pathA == pathB {
		t.Fatalf("both calls got schema path %q", pathA)
	}
	for path, want := range map[string]string{pathA: a.OutputSchema, pathB: b.OutputSchema} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Errorf("%s = %q (%v), want %q", path, data, err, want)
		}
	}
}

// TestWriteSchemaFileEphemeralCleanup — without a TempDir the schema goes to
// its own OS temp dir, removed by cleanup.
func TestWriteSchemaFileEphemeralCleanup(t *testing.T) {
	path, cleanup, err := writeSchemaFile(RunOpts{OutputSchema: `{"type":"object"}`}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `{"type":"object"}` {
		t.Fatalf("schema file = %q (%v)", data, err)
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("schema temp dir survives cleanup: %v", err)
	}
}

// TestDebugSettingsBlanksPrompt — the prompt is dumped separately, so the
// settings JSON must not duplicate it.
func TestDebugSettingsBlanksPrompt(t *testing.T) {
	dir := t.TempDir()
	debugSettings(dir, "s", RunOpts{Name: "op", Prompt: "secret"})

	data, err := os.ReadFile(filepath.Join(dir, "s-op-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var dumped RunOpts
	if err := json.Unmarshal(data, &dumped); err != nil {
		t.Fatal(err)
	}
	if dumped.Prompt != "" {
		t.Errorf("settings dump kept the prompt %q; want it blanked", dumped.Prompt)
	}
}

// TestDebugSettingsOmitsEnv — Env carries secrets such as API keys, so the
// settings dump must never write it to disk.
func TestDebugSettingsOmitsEnv(t *testing.T) {
	dir := t.TempDir()
	debugSettings(dir, "s", RunOpts{Name: "op", Env: []string{"OPENAI_API_KEY=sk-secret-value"}})

	data, err := os.ReadFile(filepath.Join(dir, "s-op-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("sk-secret-value")) || bytes.Contains(data, []byte("OPENAI_API_KEY")) {
		t.Errorf("settings dump leaked Env: %s", data)
	}
}

// captureLog runs fn with a logger that writes to a fresh buffer under
// prefix, and returns what was written. Each call gets its own writer, so
// tests never touch the process-wide sink.
func captureLog(t *testing.T, prefix string, fn func(cliexec.Logger)) string {
	t.Helper()
	var buf bytes.Buffer
	fn(cliexec.Logger{Writer: &buf, Prefix: prefix})
	return buf.String()
}

// TestLogStart — one greppable [codex] [start] line per call, carrying the op
// name (pairing with the [codex] [usage] completion line), model, and prompt
// size. An unset model logs as "default".
func TestLogStart(t *testing.T) {
	got := captureLog(t, "[codex] [triage]", func(l cliexec.Logger) {
		logStart(RunOpts{Name: "triage", Model: "o3", Prompt: "12345"}, l)
	})
	want := "[codex] [triage] [start] op=triage model=o3 prompt_chars=5\n"
	if got != want {
		t.Errorf("logStart wrote %q, want %q", got, want)
	}

	got = captureLog(t, "[codex]", func(l cliexec.Logger) {
		logStart(RunOpts{}, l)
	})
	want = "[codex] [start] op=unnamed model=default prompt_chars=0\n"
	if got != want {
		t.Errorf("logStart wrote %q, want %q", got, want)
	}
}
