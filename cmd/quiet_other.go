//go:build !linux

package cmd

// notificationsPaused reports whether the desktop's notifications are
// paused. broker reads that only from Linux notification daemons.
var notificationsPaused = func() bool { return false }
