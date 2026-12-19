package terminal

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// noWait is a wait hook for input that is all there: an ESC with nothing
// buffered after it is a lone ESC.
func noWait(time.Duration) bool { return false }

// read is one decodeLine result.
type read struct {
	line string
	err  error
}

func TestDecodeLine(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []read // successive decodeLine calls on the same reader
	}{
		{"enter sends", "ab\r", []read{{"ab", nil}}},
		{"ctrl+c byte", "ab\x03", []read{{"", ErrInterrupted}}},
		{"ctrl+d byte on empty line", "\x04", []read{{"", io.EOF}}},
		{"ctrl+d byte mid-line ignored", "a\x04b\r", []read{{"ab", nil}}},
		{"backspace", "abc\x7f\r", []read{{"ab", nil}}},

		{"kitty ctrl+c", "ab\x1b[99;5u\r", []read{{"", ErrInterrupted}, {"", nil}}},
		{"kitty ctrl+c with caps lock", "ab\x1b[99;69u\r", []read{{"", ErrInterrupted}, {"", nil}}},
		{"kitty ctrl+c press event", "ab\x1b[99;5:1u\r", []read{{"", ErrInterrupted}, {"", nil}}},
		{"kitty ctrl+c release ignored", "ab\x1b[99;5:3u\r", []read{{"ab", nil}}},
		{"xterm ctrl+c", "ab\x1b[27;5;99~\r", []read{{"", ErrInterrupted}, {"", nil}}},
		{"kitty ctrl+d on empty line", "\x1b[100;5u\r", []read{{"", io.EOF}, {"", nil}}},
		{"xterm ctrl+d on empty line", "\x1b[27;5;100~\r", []read{{"", io.EOF}, {"", nil}}},
		{"kitty ctrl+d mid-line ignored", "a\x1b[100;5ub\r", []read{{"ab", nil}}},
		{"alt+c ignored", "a\x1b[99;3ub\r", []read{{"ab", nil}}},
		{"ctrl+alt+c ignored", "a\x1b[99;7ub\r", []read{{"ab", nil}}},
		{"kitty ctrl+shift+c", "ab\x1b[99;6u", []read{{"", ErrInterrupted}}},
		{"xterm ctrl+shift+c", "ab\x1b[27;6;67~", []read{{"", ErrInterrupted}}},
		{"xterm ctrl+shift+d on empty line", "\x1b[27;6;68~", []read{{"", io.EOF}}},
		{"other ctrl chord ignored", "a\x1b[97;5ub\r", []read{{"ab", nil}}},
		{"kitty esc ignored", "a\x1b[27ub\r", []read{{"ab", nil}}},
		{"kitty keypad key ignored", "a\x1b[57399ub\r", []read{{"ab", nil}}},

		{"kitty shift+enter", "a\x1b[13;2ub\r", []read{{"a\nb", nil}}},
		{"kitty shift+enter with num lock", "a\x1b[13;130ub\r", []read{{"a\nb", nil}}},
		{"xterm shift+enter", "a\x1b[27;2;13~b\r", []read{{"a\nb", nil}}},
		{"no false shift+enter", "a\x1b[13;20ub\r", []read{{"ab", nil}}},
		{"character as CSI u", "a\x1b[98ub\x1b[233u\r", []read{{"abbé", nil}}},
		{"shifted character as CSI u", "a\x1b[66;2u\r", []read{{"aB", nil}}},

		{"SS3 F1", "ab\x1bOPcd\r", []read{{"abcd", nil}}},
		{"SS3 arrows", "a\x1bOA\x1bOB\x1bOC\x1bODb\r", []read{{"ab", nil}}},
		{"SS3 modified", "a\x1bO5Pb\r", []read{{"ab", nil}}},
		{"CSI arrows", "a\x1b[A\x1b[1;5Cb\r", []read{{"ab", nil}}},
		{"alt+key swallowed", "a\x1bxb\r", []read{{"ab", nil}}},
		{"ESC ESC sequence", "a\x1b\x1b[Ab\r", []read{{"ab", nil}}},
		{"lone ESC", "a\x1b", []read{{"", io.EOF}}},

		{"paste", "\x1b[200~line1\nline2\x1b[201~\r", []read{{"line1\nline2", nil}}},
		{"next read keeps type-ahead", "one\rtwo\r", []read{{"one", nil}, {"two", nil}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := bufio.NewReader(strings.NewReader(tt.input))
			for i, want := range tt.want {
				line, err := decodeLine(in, io.Discard, noWait)
				if line != want.line || !errors.Is(err, want.err) {
					t.Fatalf("read %d = %q, %v; want %q, %v", i, line, err, want.line, want.err)
				}
			}
			if in.Buffered() != 0 {
				rest, _ := in.Peek(in.Buffered())
				t.Fatalf("left %q unread", rest)
			}
		})
	}
}

// chunks feeds each string to a pipe as its own write, so a reader sees each
// arrive separately.
func chunks(t *testing.T, parts ...string) *bufio.Reader {
	t.Helper()
	r, w := io.Pipe()
	go func() {
		for _, p := range parts {
			w.Write([]byte(p))
		}
		w.Close()
	}()
	t.Cleanup(func() { r.Close() })
	return bufio.NewReader(r)
}

func TestDecodeLineSplitEscape(t *testing.T) {
	var waited []time.Duration
	readable := func(d time.Duration) bool { waited = append(waited, d); return true }

	in := chunks(t, "\x1b", "[200~line1\nline2\x1b[201~\r", "next\r")
	line, err := decodeLine(in, io.Discard, readable)
	if line != "line1\nline2" || err != nil {
		t.Fatalf("got %q, %v; want the paste", line, err)
	}
	if len(waited) != 1 || waited[0] != escTimeout {
		t.Fatalf("waited %v, want once for %v", waited, escTimeout)
	}
	if line, err := decodeLine(in, io.Discard, readable); line != "next" || err != nil {
		t.Fatalf("next read = %q, %v; want %q", line, err, "next")
	}

	// A split SS3 sequence is consumed whole too.
	in = chunks(t, "a\x1b", "O", "Pb\r")
	if line, err := decodeLine(in, io.Discard, readable); line != "ab" || err != nil {
		t.Fatalf("split SS3: got %q, %v; want %q", line, err, "ab")
	}
}

func TestDecodeLineLoneEscape(t *testing.T) {
	// The wait times out: ESC was a key of its own, and what follows is typed.
	in := chunks(t, "a\x1b", "b\r")
	if line, err := decodeLine(in, io.Discard, noWait); line != "ab" || err != nil {
		t.Fatalf("got %q, %v; want %q", line, err, "ab")
	}
	// alt+shift+o: ESC O with nothing after it.
	in = chunks(t, "a\x1bO", "b\r")
	if line, err := decodeLine(in, io.Discard, noWait); line != "ab" || err != nil {
		t.Fatalf("alt+O: got %q, %v; want %q", line, err, "ab")
	}
}

func TestDecodeLineEcho(t *testing.T) {
	var out strings.Builder
	in := bufio.NewReader(strings.NewReader("ab\x1b[99;5u"))
	if _, err := decodeLine(in, &out, noWait); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("err = %v, want ErrInterrupted", err)
	}
	if out.String() != "ab^C\r\n" {
		t.Fatalf("echo = %q", out.String())
	}
}

func TestDecodeKey(t *testing.T) {
	tests := []struct {
		params string
		final  byte
		want   key
		ok     bool
	}{
		{"99;5", 'u', key{'c', modCtrl}, true},
		{"99", 'u', key{'c', 0}, true},
		{"99:67;6", 'u', key{'c', modCtrl | modShift}, true},
		{"99;5;99", 'u', key{'c', modCtrl}, true},
		{"99;197", 'u', key{'c', modCtrl}, true}, // caps and num lock masked
		{"99;5:2", 'u', key{'c', modCtrl}, true}, // repeat
		{"99;5:3", 'u', key{}, false},            // release
		{"27;5;99", '~', key{'c', modCtrl}, true},
		{"200", '~', key{}, false},
		{"1;5", 'A', key{}, false},
		{"x;5", 'u', key{}, false},
		{"99;0", 'u', key{}, false},
		{"?1", 'u', key{}, false},
	}
	for _, tt := range tests {
		got, ok := decodeKey(tt.params, tt.final)
		if got != tt.want || ok != tt.ok {
			t.Errorf("decodeKey(%q, %q) = %v, %v; want %v, %v", tt.params, tt.final, got, ok, tt.want, tt.ok)
		}
	}
}
