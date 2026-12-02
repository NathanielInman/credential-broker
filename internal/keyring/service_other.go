//go:build !linux

package keyring

import "os/exec"

// startService is for systemd, which only linux has.
func startService(*exec.Cmd) bool { return false }
