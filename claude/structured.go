package claude

import (
	"fmt"

	"github.com/agenticcliorchestra/aclio-go/jsonschema"
)

// ParseStructured decodes a claude CLI result blob into T alongside the full
// result (session id, usage, cost). It replaces the per-type parse helpers
// that call ParseResult and Structured by hand. As with ParseResult, the
// result's OwnTotals are the figures the CLI reports. A result without
// structured_output is an error wrapping ErrNoStructuredOutput, returned
// beside the parsed result.
func ParseStructured[T any](cliOutput string) (T, *RunResult, error) {
	var v T

	parsed, err := ParseResult(cliOutput)
	if err != nil {
		return v, nil, fmt.Errorf("parsing claude output: %w", err)
	}

	if err := decodeStructured(parsed, &v); err != nil {
		var zero T
		return zero, parsed, err
	}
	return v, parsed, nil
}

// RunStructured runs the claude CLI requiring structured output of type T.
// When opts.JsonSchema is empty, the schema is generated from T's json tags
// via jsonschema.FromType; set it explicitly when the schema can't be derived
// from the type (e.g. discriminated unions behind interface fields). Returns
// the decoded structured output alongside the full result blob (session ID,
// usage, cost), whose OwnTotals are the run's own when opts.ResumeTotals
// is given. A failed run that reported its result returns it beside the
// error (see Run), its totals worked out the same way. A result without
// structured_output is an error wrapping
// ErrNoStructuredOutput, returned beside the result.
func RunStructured[T any](absDir string, opts RunOpts) (T, *RunResult, error) {
	if opts.JsonSchema == "" {
		var zero T
		schema, err := jsonschema.FromTypeJSON(zero)
		if err != nil {
			return zero, nil, fmt.Errorf("generating schema for %T: %w", zero, err)
		}
		opts.JsonSchema = string(schema)
	}

	out, err := Run(absDir, opts)
	if err != nil {
		var zero T
		if out == "" {
			return zero, nil, err
		}
		parsed, perr := ParseResult(out)
		if perr != nil {
			return zero, nil, err
		}
		return zero, withTotals(parsed, resumeTotals(opts)), err
	}

	v, parsed, err := ParseStructured[T](out)
	if parsed != nil {
		withTotals(parsed, resumeTotals(opts))
	}
	return v, parsed, err
}
