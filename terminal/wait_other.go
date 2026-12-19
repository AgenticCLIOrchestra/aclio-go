//go:build !unix

package terminal

import "time"

// waitReadable can't wait on a console handle here without risking a read
// that blocks on a non-key event, so an ESC with nothing buffered after it
// counts as a lone ESC press, as it always did.
func waitReadable(fd int, d time.Duration) bool {
	return false
}
