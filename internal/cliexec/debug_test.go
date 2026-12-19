package cliexec

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDebugStampFormat — the stamp starts with the millisecond-precise time,
// which round-trips through its own layout so lexicographic order is
// chronological order, followed by the pid and a six-digit counter.
func TestDebugStampFormat(t *testing.T) {
	stamp := DebugStamp()
	const layout = "20060102-150405.000"
	if len(stamp) <= len(layout) {
		t.Fatalf("DebugStamp() = %q, too short", stamp)
	}
	if _, err := time.Parse(layout, stamp[:len(layout)]); err != nil {
		t.Errorf("DebugStamp() = %q, does not start with layout %s: %v", stamp, layout, err)
	}
	rest := strings.Split(stamp[len(layout):], "-")
	if len(rest) != 3 || rest[0] != "" || rest[1] != strconv.Itoa(os.Getpid()) || len(rest[2]) < 6 {
		t.Errorf("DebugStamp() = %q, want {time}-%d-{6-digit seq}", stamp, os.Getpid())
	}
	if _, err := strconv.ParseUint(rest[len(rest)-1], 10, 64); err != nil {
		t.Errorf("DebugStamp() = %q, seq not a number: %v", stamp, err)
	}
}

// TestDebugStampUnique — stamps taken concurrently, many in the same
// millisecond, never repeat, so same-name calls can't overwrite each other's
// dumps.
func TestDebugStampUnique(t *testing.T) {
	const n = 1000
	stamps := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stamps[i] = DebugStamp()
		}()
	}
	wg.Wait()
	seen := make(map[string]bool, n)
	for _, s := range stamps {
		if seen[s] {
			t.Fatalf("DebugStamp() repeated %q", s)
		}
		seen[s] = true
	}
}

// TestDebugName — call names are normalised for filenames, never used raw:
// lowercased, anything outside [a-z0-9_-] mapped to '-', empty → "unnamed".
func TestDebugName(t *testing.T) {
	cases := map[string]string{
		"":             "unnamed",
		"interaction":  "interaction",
		"My Op":        "my-op",
		"my op/name!":  "my-op-name-",
		"weird\tname":  "weird-name",
		"Mixed_OK-42":  "mixed_ok-42",
		"../../escape": "------escape",
	}
	for in, want := range cases {
		if got := DebugName(in); got != want {
			t.Errorf("DebugName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestWriteDebugFileCreatesDir — the debug dir is created lazily, so dumps
// into a not-yet-existing TempDir aren't silently dropped.
func TestWriteDebugFileCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "dbg")
	WriteDebugFile(dir, "x.txt", []byte("hi"))
	data, err := os.ReadFile(filepath.Join(dir, "x.txt"))
	if err != nil {
		t.Fatalf("dump not written into missing dir: %v", err)
	}
	if string(data) != "hi" {
		t.Errorf("dump content = %q, want %q", data, "hi")
	}
}

// TestWriteDebugFileEmptyDirNoop — an empty dir disables dumps entirely.
func TestWriteDebugFileEmptyDirNoop(t *testing.T) {
	WriteDebugFile("", "x.txt", []byte("hi")) // must not panic or write anywhere
}
