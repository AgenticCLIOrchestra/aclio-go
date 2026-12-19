package codex

// Model identifies the model passed to the codex CLI via --model. The
// constants are a convenience, not a whitelist: any value passing the
// package's shape check (letters, digits, '.', '_' and '-', starting with a
// letter or digit) is accepted, so models Codex adds later work before this
// list catches up.
type Model string

// Codex models, current as of 2026-12 (codex debug models, codex-cli
// 0.179.0): every model Codex's picker lists (visibility "list"),
// including those that have an upgrade target; the internal models are left
// out. Codex fetches its
// catalog per account, so the models an account offers can differ and change
// over time.
const (
	// Default leaves --model off, so Codex runs on its configured (or
	// built-in) default model.
	Default    Model = ""
	GPT63Astra Model = "gpt-6.3-astra"
	GPT62Sol   Model = "gpt-6.2-sol"
	GPT62Astra Model = "gpt-6.2-astra"
	GPT61Terra Model = "gpt-6.1-terra"
	GPT61Sol   Model = "gpt-6.1-sol"
	GPT6Astra  Model = "gpt-6-astra"
	GPT6Sol    Model = "gpt-6-sol"
	GPT6Luna   Model = "gpt-6-luna"
	GPT56Sol   Model = "gpt-5.6-sol"
	GPT56Terra Model = "gpt-5.6-terra"
	GPT56Luna  Model = "gpt-5.6-luna"
	GPT55      Model = "gpt-5.5"
)

// Models returns the model constants (not Default) in the order of Codex's
// picker, first first. The slice is new on every call.
func Models() []Model {
	return []Model{
		GPT63Astra,
		GPT62Sol,
		GPT62Astra,
		GPT61Terra,
		GPT61Sol,
		GPT6Astra,
		GPT6Sol,
		GPT6Luna,
		GPT56Sol,
		GPT56Terra,
		GPT56Luna,
		GPT55,
	}
}
