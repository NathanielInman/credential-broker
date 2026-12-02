//go:build !linux && !darwin

package cmd

// maxTyped is the most a console takes on one line; 0 means it has no
// limit short of vault.MaxValue.
const maxTyped = 0

func pendingInput(int) bool { return false }
