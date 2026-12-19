//go:build unix

package aclio

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/agenticcliorchestra/aclio-go/codex"
	"github.com/agenticcliorchestra/aclio-go/jsonschema"
)

type answer struct {
	Word string  `json:"word"`
	Note string  `json:"note,omitempty"`
	Ref  *string `json:"ref"`
}

// fakeSchemaCodex puts a `codex` first on PATH that copies its
// --output-schema file to <dir>/schema.json and answers with optional
// fields as null, as Codex does under a strict schema.
func fakeSchemaCodex(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
while [ $# -gt 0 ]; do [ "$1" = --output-schema ] && cp "$2" '` + dir + `/schema.json'; shift; done
cat >/dev/null
echo '{"type":"thread.started","thread_id":"t1"}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"{\"word\":\"hi\",\"note\":null,\"ref\":null}"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"cached_input_tokens":0,"output_tokens":1}}'
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func readSchema(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func codexRequest(t *testing.T) Request {
	return Request{
		Provider:  Codex,
		Dir:       t.TempDir(),
		Prompt:    "Reply with the word hi.",
		LogWriter: io.Discard,
		CodexOpts: &codex.RunOpts{Ephemeral: true, SkipGitRepoCheck: true},
	}
}

// A Codex structured run sends T's schema in OpenAI's strict dialect, and
// the nulls Codex writes for optional fields decode as absent.
func TestRunStructuredCodexStrictSchema(t *testing.T) {
	dir := fakeSchemaCodex(t)
	v, _, err := RunStructured[answer](codexRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if v.Word != "hi" || v.Note != "" || v.Ref != nil {
		t.Errorf("v = %+v", v)
	}
	want, err := jsonschema.FromTypeJSONFor(jsonschema.DialectOpenAIStrict, answer{})
	if err != nil {
		t.Fatal(err)
	}
	got := readSchema(t, dir)
	if got != string(want) {
		t.Errorf("--output-schema =\n%s\nwant\n%s", got, want)
	}
	if err := jsonschema.CheckStrict([]byte(got)); err != nil {
		t.Errorf("CheckStrict = %v", err)
	}
}

// codex.RunStructured generates the strict dialect too.
func TestCodexRunStructuredStrictSchema(t *testing.T) {
	dir := fakeSchemaCodex(t)
	if _, _, err := codex.RunStructured[answer](t.TempDir(), codex.RunOpts{Prompt: "x", Ephemeral: true, LogWriter: io.Discard}); err != nil {
		t.Fatal(err)
	}
	want, _ := jsonschema.FromTypeJSONFor(jsonschema.DialectOpenAIStrict, answer{})
	if got := readSchema(t, dir); got != string(want) {
		t.Errorf("--output-schema =\n%s\nwant\n%s", got, want)
	}
}

// An explicit schema reaches the CLI byte for byte, never rewritten.
func TestRunStructuredCodexExplicitSchema(t *testing.T) {
	dir := fakeSchemaCodex(t)
	req := codexRequest(t)
	req.JSONSchema = ` {"type": "object", "properties": {"word": {"type": "string"}}} `
	if _, _, err := RunStructured[answer](req); err != nil {
		t.Fatal(err)
	}
	if got := readSchema(t, dir); got != req.JSONSchema {
		t.Errorf("--output-schema = %q, want %q", got, req.JSONSchema)
	}
}

// A Codex session fixes its schema once, in the strict dialect.
func TestSendStructuredCodexStrictSchema(t *testing.T) {
	dir := fakeSchemaCodex(t)
	req := codexRequest(t)
	req.Prompt = ""
	s, err := StartSession(req)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseSession(s)
	for i := 0; i < 2; i++ {
		v, _, err := SendStructured[answer](s, "go")
		if err != nil {
			t.Fatal(err)
		}
		if v.Word != "hi" {
			t.Errorf("v = %+v", v)
		}
	}
	want, _ := jsonschema.FromTypeJSONFor(jsonschema.DialectOpenAIStrict, answer{})
	if got := readSchema(t, dir); got != string(want) {
		t.Errorf("--output-schema =\n%s\nwant\n%s", got, want)
	}
}

// A Claude structured run keeps the Claude dialect, and an explicit schema
// is passed as given.
func TestRunStructuredClaudeSchema(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
while [ $# -gt 0 ]; do [ "$1" = --json-schema ] && printf '%s' "$2" > '` + dir + `/schema.json'; shift; done
cat >/dev/null
echo '{"type":"result","subtype":"success","session_id":"s1","result":"","total_cost_usd":0.01,"usage":{"input_tokens":1,"output_tokens":1},"structured_output":{"word":"hi"}}'
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := Request{Provider: Claude, Dir: t.TempDir(), Prompt: "x", LogWriter: io.Discard}
	v, _, err := RunStructured[answer](req)
	if err != nil {
		t.Fatal(err)
	}
	if v.Word != "hi" {
		t.Errorf("v = %+v", v)
	}
	want, _ := jsonschema.FromTypeJSON(answer{})
	if got := readSchema(t, dir); got != string(want) {
		t.Errorf("--json-schema =\n%s\nwant\n%s", got, want)
	}

	req.JSONSchema = `{"type": "object"}`
	if _, _, err := RunStructured[answer](req); err != nil {
		t.Fatal(err)
	}
	if got := readSchema(t, dir); got != req.JSONSchema {
		t.Errorf("--json-schema = %q, want %q", got, req.JSONSchema)
	}
}

func TestSchemaDialect(t *testing.T) {
	if SchemaDialect(Claude) != jsonschema.DialectClaude {
		t.Error("Claude: want DialectClaude")
	}
	if SchemaDialect(Codex) != jsonschema.DialectOpenAIStrict {
		t.Error("Codex: want DialectOpenAIStrict")
	}
}
