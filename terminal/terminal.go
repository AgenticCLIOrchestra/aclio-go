// Package terminal reads console input with claude-code-like ergonomics:
// enter sends, shift+enter inserts a newline (on terminals that can report
// it), pasted text is inserted verbatim, and ctrl+c interrupts the read
// (returning ErrInterrupted) instead of killing the process — also when the
// terminal reports ctrl+c and ctrl+d as kitty keyboard protocol or xterm
// modifyOtherKeys sequences rather than as control bytes.
package terminal

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrInterrupted is returned when the user presses ctrl+c mid-input.
var ErrInterrupted = errors.New("input interrupted")

// stdin is shared across reads so type-ahead buffered during one call isn't
// lost before the next.
var stdin = bufio.NewReader(os.Stdin)

// Terminal extensions enabled around each raw-mode read, in order: bracketed
// paste (pasted text arrives fenced, so its newlines insert instead of send),
// xterm modifyOtherKeys=2 and the kitty keyboard protocol's disambiguate flag
// (both make shift+enter a distinct escape sequence; terminals ignore the one
// they don't speak). Disabled again in reverse order after the read. In both
// modes ctrl+c, ctrl+d and other chords arrive as escape sequences, which
// decodeLine maps back to their keys.
const (
	enableExtensions  = "\x1b[?2004h" + "\x1b[>4;2m" + "\x1b[>1u"
	disableExtensions = "\x1b[<u" + "\x1b[>4;0m" + "\x1b[?2004l"
)

// pasteEnd terminates a bracketed paste (everything between CSI 200~ and this
// is pasted content, taken verbatim).
const pasteEnd = "\x1b[201~"

// escTimeout is how long an ESC with nothing after it yet waits for the rest
// of an escape sequence before it counts as a lone ESC press. A sequence can
// arrive split across reads (over ssh, under load). A lone ESC does nothing
// here, so the wait only risks treating a key typed right after ESC as an
// alt chord; readline's own keyseq-timeout is 500 ms.
const escTimeout = 200 * time.Millisecond

// ReadLine prints prompt and collects one submission from the console with
// claude-code-like behavior: enter alone sends; shift+enter inserts a newline
// (on terminals that can report it — kitty protocol or modifyOtherKeys);
// pasted text is inserted verbatim, its newlines never send. Backspace edits
// the current line; other control sequences (arrows, function keys, alt and
// ctrl chords, ...) are ignored.
//
// It returns the submission without a trailing newline. io.EOF means the input
// is exhausted (ctrl+d on an empty line, or a closed stdin); ErrInterrupted
// means ctrl+c. Both keys are recognised as control bytes and as the kitty
// keyboard protocol (CSI 99;5u) and xterm modifyOtherKeys (CSI 27;5;99~)
// sequences ReadLine's terminal modes make them. When stdin is not a terminal
// it degrades to a plain buffered line read.
func ReadLine(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return readLinePlain(stdin, os.Stdout, prompt)
	}
	return readLineRaw(fd, stdin, os.Stdout, prompt)
}

// readLinePlain is the non-TTY fallback: one buffered line, enter sends.
func readLinePlain(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	line, err := in.ReadString('\n')
	if err != nil {
		if err == io.EOF && line != "" {
			return strings.TrimRight(line, "\r\n"), nil
		}
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// readLineRaw runs the terminal fd in raw mode for the duration of one
// submission, decoding keys from in (and echoing to out, since raw mode turns
// echo off) itself.
func readLineRaw(fd int, in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	old, err := term.MakeRaw(fd)
	if err != nil {
		return readLinePlain(in, out, prompt)
	}
	defer term.Restore(fd, old)

	io.WriteString(out, enableExtensions)
	defer io.WriteString(out, disableExtensions)

	// Raw mode disables output post-processing, so a bare \n no longer implies
	// a carriage return — convert when printing.
	io.WriteString(out, strings.ReplaceAll(prompt, "\n", "\r\n"))

	return decodeLine(in, out, func(d time.Duration) bool { return waitReadable(fd, d) })
}

// decodeLine reads keys from in until a submission ends, echoing to out. wait
// reports whether more input becomes readable within the given time; it is
// asked only when in has nothing buffered after an ESC.
func decodeLine(in *bufio.Reader, out io.Writer, wait func(time.Duration) bool) (string, error) {
	// buf accumulates the submission; lineStart indexes where the current
	// display line begins, so backspace never eats past a newline (or the
	// prompt).
	var buf []byte
	lineStart := 0

	for {
		b, err := in.ReadByte()
		if err != nil {
			return "", err
		}

		switch {
		case b == 0x03: // ctrl+c
			io.WriteString(out, "^C\r\n")
			return "", ErrInterrupted

		case b == 0x04: // ctrl+d: EOF on an empty submission, ignored otherwise
			if len(buf) == 0 {
				io.WriteString(out, "\r\n")
				return "", io.EOF
			}

		case b == '\r' || b == '\n': // enter alone: send
			io.WriteString(out, "\r\n")
			return string(buf), nil

		case b == 0x7f || b == 0x08: // backspace, within the current line only
			if len(buf) > lineStart {
				_, size := utf8.DecodeLastRune(buf)
				buf = buf[:len(buf)-size]
				io.WriteString(out, "\b \b")
			}

		case b == 0x1b:
			params, final, ok := readEscape(in, wait)
			if !ok {
				continue // lone ESC, SS3 or alt+key sequence: ignored
			}
			if final == '~' && params == "200" { // bracketed paste begins
				pasted, err := readPaste(in)
				if err != nil {
					return "", err
				}
				buf = appendEcho(buf, out, pasted)
				lineStart = bytes.LastIndexByte(buf, '\n') + 1
				continue
			}
			k, ok := decodeKey(params, final)
			if !ok {
				continue // arrows, function keys, ...: ignored
			}
			switch {
			case k.mods&^modShift == modCtrl && unicode.ToLower(k.code) == 'c':
				io.WriteString(out, "^C\r\n")
				return "", ErrInterrupted
			case k.mods&^modShift == modCtrl && unicode.ToLower(k.code) == 'd':
				if len(buf) == 0 {
					io.WriteString(out, "\r\n")
					return "", io.EOF
				}
			case k.mods == modShift && k.code == '\r': // shift+enter
				buf = append(buf, '\n')
				lineStart = len(buf)
				io.WriteString(out, "\r\n")
			case k.mods&^modShift == 0 && printable(k.code): // a character reported as a key
				var r [utf8.UTFMax]byte
				n := utf8.EncodeRune(r[:], k.code)
				buf = append(buf, r[:n]...)
				out.Write(r[:n])
			}
			// Every other chord (alt+key, ctrl+key, ...) is ignored.

		case b >= 0x20: // printable (and UTF-8 continuation) bytes
			buf = append(buf, b)
			out.Write([]byte{b})
		}
	}
}

// readEscape consumes the remainder of an escape sequence after its ESC. For a
// CSI sequence it returns the parameter (and intermediate) bytes and the final
// byte with ok true. ok is false for a lone ESC press, an SS3 sequence (ESC O
// and its final byte, e.g. F1–F4 or application-mode arrows) and an alt+key
// (ESC and one byte), all of which are consumed whole.
//
// When in has nothing buffered after the ESC, wait decides between a lone ESC
// and a sequence split across reads.
func readEscape(in *bufio.Reader, wait func(time.Duration) bool) (params string, final byte, ok bool) {
	if in.Buffered() == 0 && !wait(escTimeout) {
		return "", 0, false // lone ESC keypress
	}
	b, err := in.ReadByte()
	if err != nil {
		return "", 0, false
	}
	switch b {
	case '[': // CSI
	case 'O': // SS3; ESC O alone is alt+shift+o
		if in.Buffered() == 0 && !wait(escTimeout) {
			return "", 0, false
		}
		for {
			b, err := in.ReadByte()
			if err != nil {
				return "", 0, false
			}
			if (b < '0' || b > '9') && b != ';' {
				if b < 0x20 || b > 0x7e { // not a final byte: leave it for the key loop
					in.UnreadByte()
				}
				return "", 0, false
			}
		}
	case 0x1b: // ESC ESC: the second ESC starts its own sequence
		in.UnreadByte()
		return "", 0, false
	default: // alt+key: swallowed
		return "", 0, false
	}

	var p []byte
	for {
		b, err := in.ReadByte()
		if err != nil {
			return "", 0, false
		}
		switch {
		case b >= 0x40 && b <= 0x7e: // the final byte of a CSI sequence
			return string(p), b, true
		case b >= 0x20 && b <= 0x3f: // parameter and intermediate bytes
			p = append(p, b)
		default: // malformed: drop the sequence, leave the byte for the key loop
			in.UnreadByte()
			return "", 0, false
		}
	}
}

// Modifier bits of a key, as the kitty keyboard protocol and xterm encode them
// (the reported modifier field is 1 + these bits).
const (
	modShift = 1
	modCtrl  = 4
	// modLocks are caps lock and num lock, which kitty reports as modifiers too.
	modLocks = 64 | 128
)

// key is a key press decoded from an escape sequence: its Unicode code point
// and its modifier bits, lock keys masked off.
type key struct {
	code rune
	mods int
}

// decodeKey decodes a key press from a CSI sequence's parameters and final
// byte: the kitty keyboard protocol's (and xterm formatOtherKeys=1's)
// CSI code[:alternates] [; mods[:event] [; text]] u, and xterm
// modifyOtherKeys' CSI 27 ; mods ; code ~. ok is false for any other sequence
// and for a key release.
func decodeKey(params string, final byte) (key, bool) {
	fields := strings.Split(params, ";")
	var codeField, modField string
	switch {
	case final == 'u':
		codeField = fields[0]
		if len(fields) > 1 {
			modField = fields[1]
		}
	case final == '~' && len(fields) == 3 && fields[0] == "27":
		modField, codeField = fields[1], fields[2]
	default:
		return key{}, false
	}

	code, err := strconv.Atoi(firstSub(codeField))
	if err != nil || code < 0 || code > utf8.MaxRune {
		return key{}, false
	}
	mods := 1
	if modField != "" {
		subs := strings.Split(modField, ":")
		if subs[0] != "" {
			if mods, err = strconv.Atoi(subs[0]); err != nil || mods < 1 {
				return key{}, false
			}
		}
		if len(subs) > 1 && subs[1] == "3" { // release event
			return key{}, false
		}
	}
	return key{code: rune(code), mods: (mods - 1) &^ modLocks}, true
}

// firstSub returns a field's first colon-separated sub-field.
func firstSub(field string) string {
	if i := strings.IndexByte(field, ':'); i >= 0 {
		return field[:i]
	}
	return field
}

// printable reports whether a key's code point is a character to insert: not a
// control character, and not one of the private-use code points kitty assigns
// to functional keys (keypad, media, modifier keys, ...).
func printable(r rune) bool {
	return r >= 0x20 && r != 0x7f && !(r >= 0x80 && r < 0xa0) &&
		!(r >= 0xe000 && r <= 0xf8ff) && utf8.ValidRune(r)
}

// readPaste consumes a bracketed paste up to its terminator and returns the
// pasted content verbatim.
func readPaste(in *bufio.Reader) (string, error) {
	var content []byte
	for {
		b, err := in.ReadByte()
		if err != nil {
			return "", err
		}
		content = append(content, b)
		if bytes.HasSuffix(content, []byte(pasteEnd)) {
			return string(content[:len(content)-len(pasteEnd)]), nil
		}
	}
}

// appendEcho appends pasted text to the buffer with line endings normalised to
// \n, echoing it to out as it will be kept.
func appendEcho(buf []byte, out io.Writer, text string) []byte {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	buf = append(buf, text...)
	io.WriteString(out, strings.ReplaceAll(text, "\n", "\r\n"))
	return buf
}
