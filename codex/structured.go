package codex

import (
	"encoding/json"
	"fmt"

	"github.com/agenticcliorchestra/aclio-go/jsonschema"
)

// ParseStructured decodes a Codex final-message string (the JSON document
// produced under an output schema) into T.
func ParseStructured[T any](finalText string) (T, error) {
	var v T
	if err := json.Unmarshal([]byte(finalText), &v); err != nil {
		return v, fmt.Errorf("decoding codex structured output: %w", err)
	}
	return v, nil
}

// RunStructured runs `codex exec` requiring structured output of type T. When
// opts.OutputSchema is empty, the schema is generated from T's json tags via
// jsonschema.FromTypeJSONFor in jsonschema.DialectOpenAIStrict, the form
// OpenAI's strict structured outputs behind --output-schema require: Codex
// writes null for an optional field, which decodes as the zero value. Set it
// explicitly when the schema can't be derived from the type (e.g.
// discriminated unions behind interface fields); it is then sent as given
// (jsonschema.CheckStrict can check it first). Returns the decoded output
// alongside the RunResult (thread id, usage, cost; see Run). On a failed run
// or a parse error, the RunResult is filled in as far as the run got, beside
// the error.
func RunStructured[T any](absDir string, opts RunOpts) (T, *RunResult, error) {
	var zero T

	if opts.OutputSchema == "" {
		schema, err := jsonschema.FromTypeJSONFor(jsonschema.DialectOpenAIStrict, zero)
		if err != nil {
			return zero, nil, fmt.Errorf("generating schema for %T: %w", zero, err)
		}
		opts.OutputSchema = string(schema)
	}

	finalText, result, err := Run(absDir, opts)
	if err != nil {
		return zero, result, err
	}

	v, err := ParseStructured[T](finalText)
	if err != nil {
		return zero, result, err
	}
	return v, result, nil
}
