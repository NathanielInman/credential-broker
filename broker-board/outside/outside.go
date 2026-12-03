// Package outside closes the Signal Box panel on a press outside it, on any
// monitor, and lets that press land where it was aimed. It is bar-anchor's
// outside module (github.com/NathanielInman/bar-anchor, v0.3.2) in Go.
//
// The panel's window covers its monitor so the page can draw and animate the
// panel anywhere on it, and holds the keyboard while open, so keys work
// without a click. Left at that it is a modal: it eats the click that closes
// it and keeps the keyboard from every other window. A Drawer narrows it:
//
//   - the window takes pointer input on the panel only, so a click anywhere
//     else goes to whatever is there;
//   - Hyprland reports that click (press.go) and the panel closes;
//   - closing gives up the pointer and the keyboard at once, before the
//     close animation, so the clicked window has both right away.
//
// Where the compositor can't report presses (sway, niri, Hyprland before
// 0.55), or stops, the window keeps the monitor and the page closes on a
// click outside the panel: that click is spent, but the keyboard is on
// demand, so a click on another monitor takes it. With a touch screen
// attached the window keeps its monitor too, since Hyprland reports no taps.
//
// One thing is stricter than bar-anchor: a key meant for the panel must not
// reach broker's request window, which answers to keys. See keepKeyboard.
package outside

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
)

// Rect is a rectangle in the window's coordinates, logical pixels.
type Rect struct{ X, Y, W, H float64 }

func (r Rect) contains(x, y float64) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Input is where the window takes the pointer.
type Input int

const (
	// Nowhere: the window is only a picture.
	Nowhere Input = iota
	// Panel: on the given rectangles (everywhere with a touch screen).
	Panel
	// Everywhere: on the whole monitor.
	Everywhere
)

// Keyboard is the layer surface's keyboard mode.
type Keyboard int

const (
	NoKeyboard Keyboard = iota
	OnDemand
	Exclusive
)

// Window is what a Drawer does to the panel's window. The calls come from
// any goroutine and take effect in order.
type Window interface {
	SetInput(Input, []Rect)
	SetKeyboard(Keyboard)
	// HasTouch: a touch screen is attached.
	HasTouch() bool
}

// Drawer is the panel's window as far as presses go.
type Drawer struct {
	win Window
	// name is the window's layer-shell namespace.
	name string
	// onOutside closes the page after a press outside, which has already
	// given up the pointer and the keyboard. With bar the press was on the
	// bar, so a toggle may follow.
	onOutside func(bar bool)

	// Replaced by tests.
	watch   func(name string, onEvent func(event)) *presses
	query   func(request string) ([]byte, error)
	expects func() bool

	mu   sync.Mutex
	open bool
	// opening counts openings, so a late event from an earlier one is
	// ignored.
	opening uint64
	presses *presses
	rects   []Rect
	bar     string
}

// New makes the Drawer for a window whose layer-shell namespace is name.
func New(win Window, name string, onOutside func(bar bool)) *Drawer {
	return &Drawer{
		win: win, name: name, onOutside: onOutside, bar: "waybar",
		watch: watch, expects: expectsHyprland,
		query: func(request string) ([]byte, error) {
			// An outer Hyprland knows nothing of the windows here.
			if !expectsHyprland() {
				return nil, errors.New("not under Hyprland")
			}
			return query(hyprSocket(), request)
		},
	}
}

// SetBar names the bar's layer-shell namespace, when it is not "waybar".
func (d *Drawer) SetBar(namespace string) {
	if namespace == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.bar = namespace
}

// Opened is called first when the panel is to show, before the window is
// mapped.
func (d *Drawer) Opened() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open {
		return
	}
	d.open = true
	d.opening++
	d.rects = nil
	if d.expects() {
		d.win.SetKeyboard(Exclusive)
	} else {
		d.win.SetKeyboard(OnDemand)
	}
	d.apply()
	id, done := d.opening, busy()
	go func() {
		defer done()
		p := d.watch(d.name, func(e event) { d.event(id, e) })
		d.mu.Lock()
		defer d.mu.Unlock()
		switch {
		case !d.current(id):
			if p != nil {
				p.close()
			}
		case p == nil:
			d.fallBack()
		case p.lost():
			p.close()
			d.fallBack()
		default:
			d.presses = p
			d.apply()
		}
	}()
}

// Placed says what of the window takes clicks: the panel, and anything of
// the page's that reaches past it. Called each time that changes.
func (d *Drawer) Placed(rects []Rect) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.open {
		return
	}
	d.rects = rects
	d.apply()
}

// Closing is called first when the panel closes: from here it is only a
// picture. It says whether the panel was open.
func (d *Drawer) Closing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.open {
		return false
	}
	d.close()
	id := d.opening
	go func() {
		if d.keepsKeyboard(nil) {
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.open && d.opening == id {
			d.win.SetKeyboard(NoKeyboard)
		}
	}()
	return true
}

// Shutdown is called before the process exits, whether the panel is open,
// closing or closed: it removes the binds and waits for that, at most 800
// ms. A compositor that hangs for longer may keep the binds until the panel
// opens again.
func (d *Drawer) Shutdown() {
	d.mu.Lock()
	if d.open {
		d.close()
	}
	d.mu.Unlock()
	settle(timeout)
}

// close gives up the pointer and the reports. d.mu is held.
func (d *Drawer) close() {
	d.open = false
	if d.presses != nil {
		d.presses.close()
		d.presses = nil
	}
	d.apply()
}

// fallBack is for when presses aren't reported (any more): the window has
// to see outside clicks itself, and must let a click elsewhere take the
// keyboard. d.mu is held.
func (d *Drawer) fallBack() {
	if d.presses != nil {
		d.presses.close()
		d.presses = nil
	}
	d.win.SetKeyboard(OnDemand)
	d.apply()
}

// current says whether opening id is still the one on screen. d.mu is held.
func (d *Drawer) current(id uint64) bool { return d.open && d.opening == id }

// apply takes the pointer on the panel while open, nowhere while closing,
// and everywhere when only the window itself can see an outside click.
// d.mu is held.
func (d *Drawer) apply() {
	switch {
	case !d.open:
		d.win.SetInput(Nowhere, nil)
	case d.presses != nil && len(d.rects) > 0:
		d.win.SetInput(Panel, d.rects)
	default:
		d.win.SetInput(Everywhere, nil)
	}
}

// event handles what Hyprland reports, on the watch's goroutine.
func (d *Drawer) event(id uint64, e event) {
	if e.lost {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.current(id) {
			d.fallBack()
		}
		return
	}
	// Without the layers a press on the panel looks like one outside.
	b, err := d.query("j/layers")
	if err != nil {
		return
	}
	layers, err := parseLayers(b)
	if err != nil {
		return
	}
	d.mu.Lock()
	s := seen{layers: layers, name: d.name, pid: os.Getpid(), rects: d.rects, bar: d.bar, keepsMonitor: d.win.HasTouch()}
	ok := d.current(id)
	d.mu.Unlock()
	if !ok {
		return
	}
	inside, bar := s.verdict(e.press)
	if inside {
		return
	}
	keep := d.keepsKeyboard(&e.press)
	d.mu.Lock()
	if !d.current(id) {
		d.mu.Unlock()
		return
	}
	d.close()
	if !keep {
		d.win.SetKeyboard(NoKeyboard)
	}
	d.mu.Unlock()
	d.onOutside(bar)
}

// keepsKeyboard asks Hyprland whether to keep the keyboard until the window
// unmaps. When it can't tell (no Hyprland, no answer), it does.
func (d *Drawer) keepsKeyboard(p *Press) bool {
	b, err := d.query("j/clients")
	if err != nil {
		return true
	}
	var clients []client
	if json.Unmarshal(b, &clients) != nil {
		return true
	}
	var active client
	if p != nil {
		if b, err := d.query("j/activewindow"); err == nil {
			_ = json.Unmarshal(b, &active)
		}
	}
	return keepKeyboard(clients, active, p)
}

// keepKeyboard says whether a closing panel keeps the keyboard until its
// animation ends, as it always used to, with the page ignoring every key.
//
// A panel that lets go at once hands the keyboard to whatever window
// Hyprland picks, and the next key or two were typed at the panel. With a
// request window open that window may be the pick: Enter there approves
// what has the focus, and Escape denies. So while one is open the keyboard
// is only let go for a press that focused the window it landed on, which
// says where the human means to type.
func keepKeyboard(clients []client, active client, p *Press) bool {
	for _, c := range clients {
		if c.Mapped && c.request() {
			return p == nil || active.Address == "" || !active.contains(*p)
		}
	}
	return false
}

// seen is what was on screen at a press.
type seen struct {
	layers []layer
	// name and pid are the panel's namespace and process.
	name string
	pid  int
	// rects take clicks, in window coordinates.
	rects []Rect
	bar   string
	// keepsMonitor: the window takes every press on its monitor, not just
	// the panel's.
	keepsMonitor bool
}

// verdict says whether a press was on the panel, and if not, whether the
// bar got it, so a toggle may follow.
func (s seen) verdict(p Press) (inside, bar bool) {
	own, found := s.own()
	onOwn := found && own.contains(p.X, p.Y)
	if found {
		for _, r := range s.rects {
			if r.contains(p.X-own.X, p.Y-own.Y) {
				return true, false
			}
		}
		// Not placed yet: the window has the monitor and the page sees the
		// click.
		if len(s.rects) == 0 && onOwn {
			return true, false
		}
	}
	return false, !(s.keepsMonitor && onOwn) && s.onBar(p)
}

// own is the panel's surface. A development build has the same namespace,
// so the process decides; not when a sandbox gives it another id.
func (s seen) own() (layer, bool) {
	var first *layer
	for i, l := range s.layers {
		if l.Namespace != s.name {
			continue
		}
		if l.PID == s.pid {
			return l, true
		}
		if first == nil {
			first = &s.layers[i]
		}
	}
	if first == nil {
		return layer{}, false
	}
	return *first, true
}

func (s seen) onBar(p Press) bool {
	named := false
	for _, l := range s.layers {
		if l.Namespace == s.bar {
			named = true
			if l.contains(p.X, p.Y) {
				return true
			}
		}
	}
	if named {
		return false
	}
	// No bar by that name: anything that isn't wallpaper, which is levels
	// 2 (top) and 3 (overlay).
	for _, l := range s.layers {
		if l.Namespace != s.name && (l.level == "2" || l.level == "3") && l.contains(p.X, p.Y) {
			return true
		}
	}
	return false
}
