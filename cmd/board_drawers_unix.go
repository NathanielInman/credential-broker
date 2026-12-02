//go:build !windows

package cmd

import (
	"errors"
	"os"
	"syscall"
)

// lockDrawer takes the lock file of a drawer's socket; nil when another
// process has it. The file stays: removing it would let two processes lock
// two files of that name.
func lockDrawer(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return f, nil
	}
	f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	}
	return nil, err
}
