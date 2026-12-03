package outside

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Mouse presses anywhere on screen, without taking them: bar-anchor's press
// module (github.com/NathanielInman/bar-anchor, v0.3.2) in Go, with the same
// names in Hyprland. While the panel is open the mouse buttons are bound to
// a non-consuming event, which comes back on Hyprland's event socket. sway
// and niri have no such event.

// Press is one press, in Hyprland's layout coordinates.
type Press struct{ X, Y float64 }

// event is a press, or, with lost, that no more will be reported: the event
// socket closed, or the binds could not be made again after a reload.
type event struct {
	press Press
	lost  bool
}

// presses is one opening's watch. Closing it removes the binds.
type presses struct {
	binds  *binds
	events net.Conn
}

// close starts removing the binds, without waiting: the compositor may be
// busy, and closing the panel must not wait for it. settle does.
func (p *presses) close() {
	p.binds.closed.Store(true)
	p.events.Close()
	done := busy()
	go func() {
		defer done()
		p.binds.remove()
	}()
}

// lost says whether the reports have stopped on their own.
func (p *presses) lost() bool { return p.binds.lost.Load() }

// working counts bind work under way in this process, so that an exit can
// wait for it.
var working struct {
	sync.Mutex
	n    int
	idle chan struct{}
}

// busy counts as work under way until the returned func is called.
func busy() func() {
	working.Lock()
	defer working.Unlock()
	if working.n == 0 {
		working.idle = make(chan struct{})
	}
	working.n++
	return func() {
		working.Lock()
		defer working.Unlock()
		if working.n--; working.n == 0 {
			close(working.idle)
		}
	}
}

// settle waits until no bind work is under way; false when limit came first.
func settle(limit time.Duration) bool {
	working.Lock()
	n, idle := working.n, working.idle
	working.Unlock()
	if n == 0 {
		return true
	}
	select {
	case <-idle:
		return true
	case <-time.After(limit):
		return false
	}
}

// binds are one opening's binds in Hyprland.
type binds struct {
	socket, name, id string
	// closed: the panel is done with them, and they are not to be made
	// again.
	closed, lost atomic.Bool
}

// oneAtATime is held around each change to the binds, so a late rebind can
// neither undo an unbind nor replace the binds of a newer opening.
var oneAtATime sync.Mutex

// make makes them, replacing any of this name.
func (b *binds) make() bool {
	oneAtATime.Lock()
	defer oneAtATime.Unlock()
	if b.closed.Load() {
		return false
	}
	// Hyprland before submap_universal may refuse it.
	for _, submaps := range []bool{true, false} {
		reply, err := query(b.socket, "eval "+bindCode(b.name, b.id, submaps))
		if err != nil {
			// It may still get to it.
			break
		}
		if strings.TrimSpace(string(reply)) == "ok" {
			return true
		}
		// Hyprland before the Lua config (0.55) has no eval.
	}
	b.unbind()
	return false
}

func (b *binds) remove() {
	oneAtATime.Lock()
	defer oneAtATime.Unlock()
	b.unbind()
}

func (b *binds) unbind() {
	_, _ = query(b.socket, "eval "+unbindCode(b.name, b.id))
}

// watch starts reporting every mouse press to onEvent, on one goroutine,
// until the result is closed. nil when the compositor can't report presses.
func watch(name string, onEvent func(event)) *presses {
	if compositor() != hyprland {
		return nil
	}
	return watchAt(hyprSocket(), scoped(name, os.Getenv("BAR_ANCHOR_RUNTIME_DIR")), onEvent)
}

// bindCount is in every id: a panel that closes and opens again can have
// its old binds removed after its new ones are made, and the id keeps that
// from taking both.
var bindCount atomic.Uint64

func watchAt(socket, name string, onEvent func(event)) *presses {
	if socket == "" {
		return nil
	}
	conn, err := net.DialTimeout("unix", filepath.Join(filepath.Dir(socket), ".socket2.sock"), timeout)
	if err != nil {
		return nil
	}
	b := &binds{socket: socket, name: name, id: fmt.Sprintf("%d-%d", os.Getpid(), bindCount.Add(1))}
	if !b.make() {
		conn.Close()
		return nil
	}
	go func() {
		sc := bufio.NewScanner(conn)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() && !b.closed.Load() {
			line := sc.Text()
			if p, ok := parsePress(line, name); ok {
				onEvent(event{press: p})
			} else if strings.HasPrefix(line, "configreloaded>>") && !b.make() {
				// A reload drops every bind made at run time.
				break
			}
		}
		if !b.closed.Load() {
			b.lost.Store(true)
			onEvent(event{lost: true})
		}
	}()
	return &presses{binds: b, events: conn}
}

// scoped is the name binds and press events go by: the panel's, safe to put
// in Lua, plus a hash of BAR_ANCHOR_RUNTIME_DIR when that is set, so a
// development panel neither clears the installed one's binds nor hears its
// presses.
func scoped(name, runtime string) string {
	name = strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, name)
	if runtime == "" {
		return name
	}
	h := uint32(0x811c9dc5)
	for i := 0; i < len(runtime); i++ {
		h = (h ^ uint32(runtime[i])) * 0x01000193
	}
	return fmt.Sprintf("%s-%08x", name, h)
}

// table is where Hyprland's Lua state holds one drawer's binds.
func table(name string) string { return `_G["__bar_anchor_` + name + `"]` }

// unbindCode removes one opening's binds, and only those: hl.unbind goes by
// key and would take the user's own mouse binds with it.
func unbindCode(name, id string) string {
	t := table(name)
	return fmt.Sprintf("if %s and %s.id==\"%s\" then %s end", t, t, id, clearCode(t))
}

func clearCode(t string) string {
	return fmt.Sprintf("for _,b in ipairs(%s) do pcall(function() b:remove() end) end %s=nil", t, t)
}

// bindCode binds the mouse buttons, replacing any a crashed panel left
// behind. The bind reads the cursor itself, so a panel that is slow to look
// still learns where the press was. With submaps it also works while a
// submap is active.
func bindCode(name, id string, submaps bool) string {
	t, universal := table(name), ""
	if submaps {
		universal = "submap_universal=true, "
	}
	return fmt.Sprintf("if %s then %s end %s={id=\"%s\"} for _,k in ipairs({272,273,274}) do "+
		"table.insert(%s, hl.bind(\"mouse:\"..k, function() "+
		"local c=hl.get_cursor_pos() "+
		"if c then hl.dispatch(hl.dsp.event(\"bar-anchor-press %s \"..c.x..\" \"..c.y)) end end, "+
		"{non_consuming=true, ignore_mods=true, transparent=true, %sdescription=\"bar-anchor: a press outside closes %s\"})) end",
		t, clearCode(t), t, id, t, name, universal, name)
}

// parsePress reads a press out of one line of the event socket.
func parsePress(line, name string) (Press, bool) {
	rest, ok := strings.CutPrefix(line, "custom>>bar-anchor-press ")
	if !ok {
		return Press{}, false
	}
	w := strings.Fields(rest)
	if len(w) < 3 || w[0] != name {
		return Press{}, false
	}
	x, errX := strconv.ParseFloat(w[1], 64)
	y, errY := strconv.ParseFloat(w[2], 64)
	return Press{x, y}, errX == nil && errY == nil
}
