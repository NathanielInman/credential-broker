package cmd

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// pauseQueries ask the notification daemons broker knows whether
// do-not-disturb is on. The first that answers decides.
var pauseQueries = []struct {
	tool   string
	args   []string
	paused func(out string) bool
}{
	{"swaync-client", []string{"-D"}, func(out string) bool { return strings.TrimSpace(out) == "true" }},
	{"dunstctl", []string{"is-paused"}, func(out string) bool { return strings.TrimSpace(out) == "true" }},
	// mako has no do-not-disturb of its own; the usual setup is a mode
	// by that name that hides everything.
	{"makoctl", []string{"mode"}, func(out string) bool { return slices.Contains(strings.Fields(out), "do-not-disturb") }},
}

// notificationsPaused reports whether the desktop's notifications are
// paused (do-not-disturb in swaync, dunst or mako). A daemon that is not
// installed, not running or slower than a second to answer counts as not
// paused, so the window shows as it always has. Tests replace this.
var notificationsPaused = func() bool {
	for _, q := range pauseQueries {
		if _, err := exec.LookPath(q.tool); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		cmd := exec.CommandContext(ctx, q.tool, q.args...)
		cmd.WaitDelay = 100 * time.Millisecond
		out, err := cmd.Output()
		cancel()
		if err == nil {
			return q.paused(string(out))
		}
	}
	return false
}
