package cmd

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestDrawerOpenedHidesTheOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the drawers are Linux layer-shell panels; Windows reports a refused socket differently")
	}
	// Unix socket paths have a short limit; t.TempDir() can be too long.
	dir, err := os.MkdirTemp("", "drawers")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	hidden := make(chan string, 4)
	for _, name := range []string{"broker-board", "tannoy", "roundhouse"} {
		name := name
		stop, err := listenDrawers(dir, name, func() { hidden <- name })
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}
	// A socket left by a process that is gone.
	dead := filepath.Join(dir, "tablet.sock")
	ln, err := net.Listen("unix", dead)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()

	at := markDrawer(dir, "broker-board")
	if got := tellDrawers(dir, "broker-board", at); got != 2 {
		t.Fatalf("told %d drawers, want 2", got)
	}
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case n := <-hidden:
			seen[n] = true
		case <-time.After(time.Second):
			t.Fatalf("only %v hid", seen)
		}
	}
	if seen["broker-board"] {
		t.Fatal("Signal Box hid itself")
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatal("the dead socket was not removed")
	}
	if _, err := listenDrawers(dir, "tannoy", func() {}); err == nil {
		t.Fatal("a second tannoy listener was allowed")
	}
}

func TestDrawerStartingIsLeftAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the drawers are Linux layer-shell panels")
	}
	dir, err := os.MkdirTemp("", "drawers")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "tablet.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	lock, err := lockDrawer(filepath.Join(dir, "tablet.lock"))
	if err != nil || lock == nil {
		t.Fatalf("no lock: %v", err)
	}
	tellDrawers(dir, "broker-board", 1)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("a drawer that holds its lock lost its socket")
	}
	if _, err := listenDrawers(dir, "tablet", func() {}); err == nil {
		t.Fatal("a second tablet listener was allowed")
	}
	lock.Close()
	stop, err := listenDrawers(dir, "tablet", func() {})
	if err != nil {
		t.Fatal(err)
	}
	stop()
}

func TestDrawerOpenedLastStays(t *testing.T) {
	const own = int64(1_000_000_000_000)
	for _, c := range []struct {
		lines []string
		own   int64
		want  bool
	}{
		{[]string{"hide", ""}, own, true},
		{[]string{"hide", "opened 1000000000001"}, own, true},
		{[]string{"hide", "opened 999999999999"}, own, false},
		{[]string{"hide", "opened 999999999999"}, 0, true},
		{[]string{"hide", "opened 1"}, own, true},
		{[]string{"hide", "opened soon"}, own, true},
		{[]string{"show", ""}, 0, false},
		{[]string{"", ""}, 0, false},
	} {
		if got := drawerHides(c.lines, c.own); got != c.want {
			t.Errorf("%q at %d: %v", c.lines, c.own, got)
		}
	}
}

func TestDrawersDirForDevelopment(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1")
	t.Setenv("BAR_ANCHOR_RUNTIME_DIR", "")
	if got, want := drawersDir(), filepath.Join("/run/user/1", "bar-anchor", "drawers"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
	t.Setenv("BAR_ANCHOR_RUNTIME_DIR", "/tmp/dev")
	if got, want := drawersDir(), filepath.Join("/tmp/dev", "drawers"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
