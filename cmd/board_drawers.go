package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// One drawer open at a time across the waybar apps, the protocol of
// bar-anchor's drawers module (github.com/NathanielInman/bar-anchor): each
// drawer listens on <name>.sock in $XDG_RUNTIME_DIR/bar-anchor/drawers, and
// a drawer that opens writes "hide\n" to every other socket there, then
// "opened <ns>\n" with the time it opened: of two that open at the same
// moment, the one that opened last ignores the other. There is no list of
// apps. A listener holds <name>.lock; a socket nobody listens on is removed
// by whoever can take its lock.

const drawerName = "broker-board"

var drawerTimeout = 300 * time.Millisecond

// How long after "hide" the line with the time may come.
const drawerSecondLine = 50 * time.Millisecond

// Two drawers this close opened at the same moment. Further apart, a "hide"
// from an older opening means the clock was set, and it counts.
const drawerSameMoment = 2 * time.Second

// drawerOpenedAt has when each drawer of this process last opened.
var drawerOpenedAt sync.Map

// drawersDir is the shared folder; BAR_ANCHOR_RUNTIME_DIR moves it, for a
// development build that must leave the installed drawers alone.
func drawersDir() string {
	if rt := os.Getenv("BAR_ANCHOR_RUNTIME_DIR"); rt != "" {
		return filepath.Join(rt, "drawers")
	}
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		return ""
	}
	return filepath.Join(rt, "bar-anchor", "drawers")
}

// listenDrawers calls onHide each time another app's drawer opens, until
// the returned func stops it.
func listenDrawers(dir, name string, onHide func()) (func(), error) {
	if dir == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name+".sock")
	taken := fmt.Errorf("another %s drawer is listening on %s", name, path)
	live := func() bool {
		c, err := net.DialTimeout("unix", path, drawerTimeout)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	if live() {
		return nil, taken
	}
	// A drawer cleaning up this socket holds the lock for a moment.
	var lock *os.File
	for until := time.Now().Add(drawerTimeout); lock == nil; {
		var err error
		if lock, err = lockDrawer(filepath.Join(dir, name+".lock")); err != nil {
			return nil, err
		}
		if lock == nil {
			if time.Now().After(until) {
				return nil, taken
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	// A listener without the lock (an older build).
	if live() {
		lock.Close()
		return nil, taken
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if drawerHides(readDrawerMessage(conn), openedAt(path)) {
					onHide()
				}
			}()
		}
	}()
	return func() {
		_ = ln.Close()
		lock.Close()
	}, nil
}

// readDrawerMessage reads at most two short lines, whatever the peer sends.
func readDrawerMessage(conn net.Conn) []string {
	_ = conn.SetReadDeadline(time.Now().Add(drawerTimeout))
	r := bufio.NewReader(io.LimitReader(conn, 64))
	first, _ := r.ReadString('\n')
	_ = conn.SetReadDeadline(time.Now().Add(drawerSecondLine))
	second, _ := r.ReadString('\n')
	return []string{strings.TrimSpace(first), strings.TrimSpace(second)}
}

// drawerHides says whether a message closes a drawer that itself opened at
// own (0 for never).
func drawerHides(lines []string, own int64) bool {
	if lines[0] != "hide" {
		return false
	}
	text, ok := strings.CutPrefix(lines[1], "opened ")
	theirs, err := strconv.ParseInt(text, 10, 64)
	if !ok || err != nil || own == 0 {
		return true
	}
	return own <= theirs || own-theirs >= int64(drawerSameMoment)
}

func openedAt(path string) int64 {
	if at, ok := drawerOpenedAt.Load(path); ok {
		return at.(int64)
	}
	return 0
}

// markDrawer notes that name opens now.
func markDrawer(dir, name string) int64 {
	at := time.Now().UnixNano()
	drawerOpenedAt.Store(filepath.Join(dir, name+".sock"), at)
	return at
}

// tellDrawers tells every other drawer in dir to close, for a drawer that
// opened at at, and returns how many took it.
func tellDrawers(dir, name string, at int64) int {
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	told := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sock") || e.Name() == name+".sock" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		conn, err := net.DialTimeout("unix", path, drawerTimeout)
		if err != nil {
			if errors.Is(err, syscall.ECONNREFUSED) {
				removeDeadDrawer(path)
			}
			continue
		}
		_ = conn.SetWriteDeadline(time.Now().Add(drawerTimeout))
		if _, err := fmt.Fprintf(conn, "hide\nopened %d\n", at); err == nil {
			told++
		}
		conn.Close()
	}
	return told
}

// removeDeadDrawer removes a socket that refused a connection, unless its
// drawer is alive after all: one that is only starting refuses too.
func removeDeadDrawer(path string) {
	lock, err := lockDrawer(strings.TrimSuffix(path, ".sock") + ".lock")
	if err != nil || lock == nil {
		return
	}
	defer lock.Close()
	conn, err := net.DialTimeout("unix", path, drawerTimeout)
	if err == nil {
		conn.Close()
	} else if errors.Is(err, syscall.ECONNREFUSED) {
		_ = os.Remove(path)
	}
}
