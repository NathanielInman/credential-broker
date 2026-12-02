//go:build linux || darwin

package cmd

import (
	"time"

	"golang.org/x/sys/unix"
)

// pendingInput reports whether more was typed (or pasted) at the terminal
// fd after the line just read, and throws it away, so the rest of a paste
// with line breaks in it does not end up at the shell's prompt.
func pendingInput(fd int) bool {
	var set unix.FdSet
	set.Set(fd)
	// A terminal hands a long paste over in pieces.
	tv := unix.NsecToTimeval(int64(50 * time.Millisecond))
	n, err := unix.Select(fd+1, &set, nil, nil, &tv)
	if err != nil || n == 0 {
		return false
	}
	flushInput(fd)
	return true
}
