package claude

import (
	"regexp"
	"strings"
)

// Model identifies the model passed to the claude CLI via --model. Aliases
// (opus, sonnet, ...) track the latest model of a tier; full claude-* IDs pin
// a specific version.
//
// There is a constant for every model ID in Anthropic's model table back to
// Claude 2.0. Each pinned ID's comment gives the first Claude Code version
// that supports it and that version's npm release date. For models older
// than Claude Code, that is its first release (v0.2.6), a lower bound. The
// Mythos models have no version: Claude Code's changelog never names them
// as added. Deprecated and retired models are marked. A retired ID is kept
// for reference: the Claude API no longer serves it, so a run on it fails,
// and newer Claude Code moves some of these pins to a newer model itself.
type Model string

const (
	Default  Model = "default"
	Opus     Model = "opus"
	Sonnet   Model = "sonnet"
	Haiku    Model = "haiku"
	OpusPlan Model = "opusplan"

	Fable52 Model = "claude-fable-5-2" // v2.1.321+ (2026-11-09)
	Fable51 Model = "claude-fable-5-1" // v2.1.257+ (2026-09-01)
	Fable5  Model = "claude-fable-5"   // v2.1.170+ (2026-06-09)

	Mythos52      Model = "claude-mythos-5-2"
	Mythos51      Model = "claude-mythos-5-1"
	Mythos5       Model = "claude-mythos-5"
	MythosPreview Model = "claude-mythos-preview" // deprecated

	Opus55 Model = "claude-opus-5-5"          // v2.1.280+ (2026-09-22)
	Opus5  Model = "claude-opus-5"            // v2.1.219+ (2026-07-24)
	Opus48 Model = "claude-opus-4-8"          // v2.1.154+ (2026-05-28)
	Opus47 Model = "claude-opus-4-7"          // v2.1.111+ (2026-04-16)
	Opus46 Model = "claude-opus-4-6"          // v2.1.32+ (2026-02-05)
	Opus45 Model = "claude-opus-4-5-20251101" // v2.0.51+ (2025-11-24), deprecated, retires 2027-01-22
	Opus41 Model = "claude-opus-4-1-20250805" // v1.0.69+ (2025-08-05), retired 2026-08-05
	Opus4  Model = "claude-opus-4-20250514"   // v1.0.0+ (2025-05-22), retired 2026-06-15
	Opus3  Model = "claude-3-opus-20240229"   // v0.2.6+ (2025-02-24), retired 2026-01-05

	Sonnet55     Model = "claude-sonnet-5-5"          // v2.1.284+ (2026-09-28)
	Sonnet5      Model = "claude-sonnet-5"            // v2.1.197+ (2026-06-30)
	Sonnet46     Model = "claude-sonnet-4-6"          // v2.1.45+ (2026-02-17)
	Sonnet45     Model = "claude-sonnet-4-5-20250929" // v2.0.0+ (2025-09-29), retired 2026-11-30
	Sonnet4      Model = "claude-sonnet-4-20250514"   // v1.0.0+ (2025-05-22), retired 2026-06-15
	Sonnet37     Model = "claude-3-7-sonnet-20250219" // v0.2.6+ (2025-02-24), retired 2026-02-19
	Sonnet35     Model = "claude-3-5-sonnet-20241022" // v0.2.6+ (2025-02-24), retired 2025-10-28
	Sonnet35June Model = "claude-3-5-sonnet-20240620" // v0.2.6+ (2025-02-24), retired 2025-10-28
	Sonnet3      Model = "claude-3-sonnet-20240229"   // v0.2.6+ (2025-02-24), retired 2025-07-21

	Haiku55 Model = "claude-haiku-5-5"          // v2.1.293+ (2026-10-07)
	Haiku45 Model = "claude-haiku-4-5-20251001" // v2.0.17+ (2025-10-15)
	Haiku35 Model = "claude-3-5-haiku-20241022" // v0.2.6+ (2025-02-24), retired 2026-02-19
	Haiku3  Model = "claude-3-haiku-20240307"   // v0.2.6+ (2025-02-24), retired 2026-04-20

	Claude21 Model = "claude-2.1" // v0.2.6+ (2025-02-24), retired 2025-07-21
	Claude20 Model = "claude-2.0" // v0.2.6+ (2025-02-24), retired 2025-07-21
)

var modelAliases = map[Model]bool{
	Default:  true,
	Opus:     true,
	Sonnet:   true,
	Haiku:    true,
	OpusPlan: true,
}

// modelIDRegex matches claude-* model IDs without pinning a version list, so
// the library doesn't go stale when new models ship. The character set is
// tight enough that the value can't smuggle extra CLI flags.
var modelIDRegex = regexp.MustCompile(`^claude-[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// IsValidModel reports whether m is an accepted --model value: a known alias
// or a claude-* model ID, optionally carrying the [1m] context suffix.
func IsValidModel(m Model) bool {
	id := strings.TrimSuffix(string(m), "[1m]")
	if modelAliases[Model(id)] {
		return true
	}
	return modelIDRegex.MatchString(id)
}
