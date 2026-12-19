//go:build unix

package cliexec

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// swapInterruptChan makes the guard listen on ch instead of real OS signals,
// so tests inject interrupts deterministically. Returns a restore func.
func swapInterruptChan(ch <-chan os.Signal) (restore func()) {
	orig := interruptChan
	interruptChan = func() (<-chan os.Signal, func()) { return ch, func() {} }
	return func() { interruptChan = orig }
}

// setGrace shortens the SIGINT→SIGKILL window for tests. Returns a restore func.
func setGrace(d time.Duration) (restore func()) {
	orig := gracePeriod
	gracePeriod = d
	return func() { gracePeriod = orig }
}

// waitForReady blocks until the child creates its "ready" marker in dir — proof
// it is running and has installed any signal trap — so the test injects the
// interrupt at a deterministic point rather than after a hopeful fixed sleep.
// It touches only the filesystem, never cmd, so it stays race-free against the
// goroutine running Capture.
func waitForReady(t *testing.T, dir string) {
	t.Helper()
	marker := filepath.Join(dir, "ready")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("child did not signal readiness (marker %q) in time", marker)
}

// TestCommandStderr — the child's stderr goes to the writer given, and only
// there; its stdout is still captured separately. nil keeps os.Stderr.
func TestCommandStderr(t *testing.T) {
	var stderr strings.Builder
	cmd := Command(t.TempDir(), "sh", []string{"-c", "echo out; echo oops >&2"}, &stderr, nil)
	out, err := Capture(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "out" {
		t.Errorf("stdout = %q, want only \"out\"", out)
	}
	if strings.TrimSpace(stderr.String()) != "oops" {
		t.Errorf("stderr = %q, want \"oops\"", stderr.String())
	}

	if got := Command(t.TempDir(), "true", nil, nil, nil).Stderr; got != os.Stderr {
		t.Errorf("nil stderr: cmd.Stderr = %v, want os.Stderr", got)
	}
}

// TestCommandEnv — the env entries reach this child only, over the host's
// environment: they win over a host value for the same key, the rest of the
// host's environment still reaches the child, and the process environment is
// left alone. No entries keeps cmd.Env nil, so the child inherits as is.
func TestCommandEnv(t *testing.T) {
	t.Setenv("ACLIO_TEST_HOST", "host")
	t.Setenv("ACLIO_TEST_KEY", "host-key")

	run := func(key string) string {
		cmd := Command(t.TempDir(), "sh", []string{"-c", `printf '%s|%s' "$ACLIO_TEST_HOST" "$ACLIO_TEST_KEY"`}, nil,
			[]string{"ACLIO_TEST_KEY=" + key})
		out, err := Capture(cmd)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := run("call-a"); got != "host|call-a" {
		t.Errorf("child env = %q, want %q", got, "host|call-a")
	}
	if got := run("call-b"); got != "host|call-b" {
		t.Errorf("child env = %q, want %q", got, "host|call-b")
	}
	if got := os.Getenv("ACLIO_TEST_KEY"); got != "host-key" {
		t.Errorf("process env changed: ACLIO_TEST_KEY = %q, want %q", got, "host-key")
	}

	if got := Command(t.TempDir(), "true", nil, nil, nil).Env; got != nil {
		t.Errorf("no env: cmd.Env = %v, want nil", got)
	}
}

// TestEnvOverCopiesBase — layering never writes into base's backing array,
// so concurrent calls sharing one base can't see each other's entries.
func TestEnvOverCopiesBase(t *testing.T) {
	base := make([]string, 1, 4)
	base[0] = "A=1"
	x := EnvOver(base, []string{"K=x"})
	y := EnvOver(base, []string{"K=y"})
	if x[1] != "K=x" || y[1] != "K=y" {
		t.Errorf("EnvOver shared base storage: x=%v y=%v", x, y)
	}
}

// TestCommandDetachesSession — the child runs in its own session (D3.1).
func TestCommandDetachesSession(t *testing.T) {
	cmd := Command(t.TempDir(), "sleep", []string{"30"}, nil, nil)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		killDetached(cmd)
		_ = cmd.Wait()
	}()

	childSid, err := unix.Getsid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	mySid, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	if childSid == mySid {
		t.Errorf("child shares session %d with the test; want it detached", childSid)
	}
	if childSid != cmd.Process.Pid {
		t.Errorf("child session id %d != pid %d; child is not a session leader", childSid, cmd.Process.Pid)
	}
}

// TestGuardKillsProcessGroup — an interrupt reaps the child's whole group,
// through Capture, and Capture reports ErrInterrupted (D3.2, group side).
//
// The whole group ignores SIGINT — an ignored disposition is inherited by the
// backgrounded grandchild across fork+exec — so only the guard's escalation
// SIGKILL can reap it, which also gives cmd.Wait a clean happens-before edge
// (the group dies because of the guard, not out from under it). sh prints its
// own pid, which under Setsid is the session/group leader id.
func TestGuardKillsProcessGroup(t *testing.T) {
	defer setGrace(100 * time.Millisecond)()
	injected := make(chan os.Signal, 1)
	defer swapInterruptChan(injected)()

	dir := t.TempDir()
	// touch ready after the trap is set and the grandchild is backgrounded, so
	// readiness means "whole group up and ignoring SIGINT".
	cmd := Command(dir, "sh", []string{"-c", "trap '' INT; echo $$; sleep 60 & touch ready; sleep 60"}, nil, nil)
	var out string
	var capErr error
	done := make(chan struct{})
	go func() {
		out, capErr = Capture(cmd)
		close(done)
	}()

	waitForReady(t, dir)
	injected <- os.Interrupt

	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("Capture did not return after interrupt")
	}

	if !errors.Is(capErr, ErrInterrupted) {
		t.Errorf("Capture err = %v, want ErrInterrupted", capErr)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("could not parse group pid from child stdout %q: %v", out, err)
	}
	// SIGKILL reaped the leader and the backgrounded grandchild; group is gone.
	// Poll rather than probe once: the grandchild is reparented to PID 1 when
	// sh dies and lingers as a zombie — still a group member — until init
	// reaps it, which Capture's return does not happen-before.
	deadline := time.Now().Add(3 * time.Second)
	for {
		e := syscall.Kill(-pgid, 0)
		if errors.Is(e, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("process group %d still present after interrupt (kill probe: %v)", pgid, e)
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestCaptureReturnsErrInterrupted — an interrupt makes Capture return
// ErrInterrupted rather than exiting the process (D3.2, API side; D1).
func TestCaptureReturnsErrInterrupted(t *testing.T) {
	defer setGrace(50 * time.Millisecond)()
	injected := make(chan os.Signal, 1)
	defer swapInterruptChan(injected)()

	dir := t.TempDir()
	cmd := Command(dir, "sh", []string{"-c", "touch ready; sleep 60"}, nil, nil)
	done := make(chan error, 1)
	go func() {
		_, err := Capture(cmd)
		done <- err
	}()

	waitForReady(t, dir)
	injected <- os.Interrupt

	select {
	case err := <-done:
		if !errors.Is(err, ErrInterrupted) {
			t.Errorf("Capture err = %v, want ErrInterrupted", err)
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Capture did not return after interrupt")
	}
}

// TestGuardScopedToRun — after stop(), the guard goroutine is gone and a late
// signal is neither consumed nor acted on (D3.3).
func TestGuardScopedToRun(t *testing.T) {
	injected := make(chan os.Signal, 1)
	defer swapInterruptChan(injected)()

	cmd := Command(t.TempDir(), "true", nil, nil, nil)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	g := newInterruptGuard(cmd)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	g.stop() // deregisters and waits for the goroutine to exit

	// The goroutine has exited; this buffered send is never consumed, so no
	// kill is attempted and the flag stays false.
	injected <- os.Interrupt
	if g.wasInterrupted() {
		t.Error("guard fired after stop(); it must be scoped to the run")
	}
}

// TestGracefulInterruptNoSigkill — a child that handles SIGINT and exits within
// the grace window is not escalated to SIGKILL (D3.4, graceful path).
func TestGracefulInterruptNoSigkill(t *testing.T) {
	defer setGrace(1 * time.Second)()
	injected := make(chan os.Signal, 1)
	defer swapInterruptChan(injected)()

	dir := t.TempDir()
	// sleep runs in the background and sh waits on it: a trapped signal cuts a
	// `wait` short at once. With sleep in the foreground instead, a SIGINT
	// landing between its fork and exec is caught by the trap handler the
	// child inherited, then lost at exec, so sh sat waiting out the grace
	// window and got SIGKILLed — a flake, mostly under -race.
	cmd := Command(dir, "sh", []string{"-c", "sleep 60 & trap 'kill $! 2>/dev/null; exit 0' INT; touch ready; wait"}, nil, nil)
	done := make(chan error, 1)
	go func() {
		_, err := Capture(cmd)
		done <- err
	}()

	waitForReady(t, dir)
	injected <- os.Interrupt

	select {
	case err := <-done:
		if !errors.Is(err, ErrInterrupted) {
			t.Errorf("Capture err = %v, want ErrInterrupted", err)
		}
		// The child trapped SIGINT and exited 0, so the error must not be a
		// kill — proves the grace window worked and SIGKILL was skipped.
		if strings.Contains(err.Error(), "killed") {
			t.Errorf("child was SIGKILLed; graceful SIGINT should have sufficed: %v", err)
		}
	// Comfortably past the 1s grace: if the child failed to trap and was
	// SIGKILLed at ~1s, the "killed" assertion fires instead of a timeout.
	case <-time.After(5 * time.Second):
		t.Fatal("Capture did not return after a graceful interrupt")
	}
}

// TestStubbornChildSigkilled — a child that ignores SIGINT is SIGKILLed after
// the grace window (D3.4, escalation path).
func TestStubbornChildSigkilled(t *testing.T) {
	defer setGrace(150 * time.Millisecond)()
	injected := make(chan os.Signal, 1)
	defer swapInterruptChan(injected)()

	dir := t.TempDir()
	cmd := Command(dir, "sh", []string{"-c", "trap '' INT; touch ready; sleep 60"}, nil, nil)
	done := make(chan error, 1)
	go func() {
		_, err := Capture(cmd)
		done <- err
	}()

	waitForReady(t, dir)
	injected <- os.Interrupt

	select {
	case err := <-done:
		if !errors.Is(err, ErrInterrupted) {
			t.Errorf("Capture err = %v, want ErrInterrupted", err)
		}
		if !strings.Contains(err.Error(), "killed") {
			t.Errorf("child ignored SIGINT and should have been SIGKILLed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Capture did not return after escalation")
	}
}

// An interrupted run's error is ErrInterrupted and still wraps the child's
// *exec.ExitError, with the same message as before.
func TestInterruptedWrapsExitError(t *testing.T) {
	waitErr := exec.Command("sh", "-c", "exit 3").Run()
	err := Interrupted(waitErr)
	if !errors.Is(err, ErrInterrupted) {
		t.Errorf("errors.Is(%v, ErrInterrupted) = false", err)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Errorf("errors.As(%v, *exec.ExitError) = false", err)
	}
	if want := "interrupted by signal: exit status 3"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if err := Interrupted(nil); err != ErrInterrupted {
		t.Errorf("Interrupted(nil) = %v, want the bare sentinel", err)
	}
}
