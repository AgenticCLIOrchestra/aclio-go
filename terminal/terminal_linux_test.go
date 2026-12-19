package terminal

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPty opens a pseudo-terminal pair: the master, which plays the user's
// terminal, and the slave, which readLineRaw reads as its console.
func openPty(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlockpt: %v", err)
	}
	n, err := unix.IoctlGetUint32(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("ptsname: %v", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open slave: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	go io.Copy(io.Discard, m) // drain the echo
	return m, s
}

// TestReadLineRawPty drives readLineRaw through a real pty: raw mode, the
// poll-based wait for a split escape sequence, and the shared reader.
func TestReadLineRawPty(t *testing.T) {
	tests := []struct {
		name  string
		parts []string // written to the master in turn, 100 ms apart
		want  read
	}{
		{"ctrl+c byte", []string{"ab\x03"}, read{"", ErrInterrupted}},
		{"kitty ctrl+c", []string{"ab\x1b[99;5u", "\r"}, read{"", ErrInterrupted}},
		{"xterm ctrl+c", []string{"ab\x1b[27;5;99~", "\r"}, read{"", ErrInterrupted}},
		{"kitty ctrl+d", []string{"\x1b[100;5u", "\r"}, read{"", io.EOF}},
		{"SS3 F1", []string{"ab\x1bOPcd\r"}, read{"abcd", nil}},
		{"split paste", []string{"\x1b", "[200~line1\nline2\x1b[201~\r"}, read{"line1\nline2", nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			master, slave := openPty(t)
			in := bufio.NewReader(slave)
			go func() {
				waitRaw(slave)
				for i, p := range tt.parts {
					if i > 0 {
						time.Sleep(100 * time.Millisecond)
					}
					master.WriteString(p)
				}
				time.Sleep(100 * time.Millisecond)
				master.WriteString("after\r")
			}()

			line, err := readLineRaw(int(slave.Fd()), in, slave, "> ")
			if line != tt.want.line || !errors.Is(err, tt.want.err) {
				t.Fatalf("got %q, %v; want %q, %v", line, err, tt.want.line, tt.want.err)
			}
			// What the first read didn't consume (the trailing enter, if any)
			// submits an empty line; nothing else leaks into the next reads.
			want := "after"
			if len(tt.parts) > 1 && tt.parts[len(tt.parts)-1] == "\r" {
				line, err = readLineRaw(int(slave.Fd()), in, slave, "> ")
				if line != "" || err != nil {
					t.Fatalf("second read = %q, %v; want the trailing enter", line, err)
				}
			}
			line, err = readLineRaw(int(slave.Fd()), in, slave, "> ")
			if line != want || err != nil {
				t.Fatalf("next read = %q, %v; want %q", line, err, want)
			}
		})
	}
}

// waitRaw waits until the pty is in raw mode, so the line discipline passes
// the test's bytes through untouched (in cooked mode \x03 would be eaten).
func waitRaw(slave *os.File) {
	for range 200 {
		tio, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if err == nil && tio.Lflag&unix.ICANON == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
