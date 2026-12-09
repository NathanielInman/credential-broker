package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeTools puts shell scripts named after notification daemons' clients
// on PATH (alone, or ahead of the rest): each prints its output, or fails
// when it is "!".
func fakeTools(t *testing.T, alone bool, tools map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, out := range tools {
		body := "#!/bin/sh\nprintf '%s\\n' '" + out + "'\n"
		if out == "!" {
			body = "#!/bin/sh\nexit 1\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if alone {
		t.Setenv("PATH", dir)
	} else {
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
}

func TestNotificationsPaused(t *testing.T) {
	for _, c := range []struct {
		name  string
		tools map[string]string
		want  bool
	}{
		{"no daemon", nil, false},
		{"swaync on", map[string]string{"swaync-client": "true"}, true},
		{"swaync off", map[string]string{"swaync-client": "false"}, false},
		{"dunst on", map[string]string{"dunstctl": "true"}, true},
		{"mako dnd mode", map[string]string{"makoctl": "default\ndo-not-disturb"}, true},
		{"mako other mode", map[string]string{"makoctl": "default"}, false},
		// swaync installed but not running: the next daemon decides.
		{"first fails", map[string]string{"swaync-client": "!", "dunstctl": "true"}, true},
		{"first answers", map[string]string{"swaync-client": "false", "dunstctl": "true"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeTools(t, true, c.tools)
			if got := notificationsPaused(); got != c.want {
				t.Fatalf("notificationsPaused() = %v, want %v", got, c.want)
			}
		})
	}
}
