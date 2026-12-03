package outside

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// screen has the drawer (process 7) on the second of two monitors, its panel
// at 100,100 in the window, and a bar under each.
func screen() []layer {
	return []layer{
		{0, 0, 2000, 1000, "wallpaper", 1, "0"},
		{0, 960, 1000, 40, "waybar", 2, "1"},
		{1000, 960, 1000, 40, "waybar", 2, "1"},
		{1000, 0, 1000, 960, "drawer", 7, "3"},
		{1600, 20, 300, 80, "notifications", 3, "3"},
	}
}

func at(layers []layer, keepsMonitor bool, x, y float64) string {
	s := seen{
		layers: layers, name: "drawer", pid: 7, bar: "waybar", keepsMonitor: keepsMonitor,
		// The panel, and a menu that reaches past it.
		rects: []Rect{{100, 100, 200, 300}, {290, 100, 60, 50}},
	}
	switch inside, bar := s.verdict(Press{x, y}); {
	case inside:
		return "inside"
	case bar:
		return "bar"
	}
	return "out"
}

func TestVerdict(t *testing.T) {
	s := screen()
	noBar := append([]layer{s[0]}, s[3:]...)
	// A bar that reserves nothing, under the window.
	under := screen()
	under[2].Y = 900
	// A development panel has the same namespace.
	dev := append([]layer{{0, 0, 1000, 960, "drawer", 8, "3"}}, s...)
	// A sandboxed process has another id outside.
	sandboxed := screen()
	sandboxed[3].PID = 99
	for _, c := range []struct {
		what   string
		layers []layer
		keeps  bool
		x, y   float64
		want   string
	}{
		{"the panel", s, false, 1200, 200, "inside"},
		{"its menu", s, false, 1320, 120, "inside"},
		{"beside it", s, false, 1500, 500, "out"},
		{"the same spot on the other monitor", s, false, 200, 200, "out"},
		{"the bar", s, false, 1500, 980, "bar"},
		{"the other monitor's bar", s, false, 500, 980, "bar"},
		{"a notification", s, false, 1700, 50, "out"},
		{"a notification, no bar by that name", noBar, false, 1700, 50, "bar"},
		{"the wallpaper, no bar by that name", noBar, false, 500, 500, "out"},
		{"a press the window takes", under, true, 1500, 920, "out"},
		{"one it lets through", under, false, 1500, 920, "bar"},
		{"one on the other monitor", under, true, 500, 980, "bar"},
		{"beside a development panel", dev, false, 1200, 200, "inside"},
		{"on a development panel", dev, false, 200, 200, "out"},
		{"a sandboxed panel", sandboxed, false, 1200, 200, "inside"},
	} {
		if got := at(c.layers, c.keeps, c.x, c.y); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
	// Before the page has said where the panel is, it sees the click itself.
	unplaced := seen{layers: s, name: "drawer", pid: 7, bar: "waybar"}
	if inside, _ := unplaced.verdict(Press{1500, 500}); !inside {
		t.Error("a press on the whole window closes a panel that is not placed yet")
	}
	if inside, _ := unplaced.verdict(Press{500, 500}); inside {
		t.Error("a press on the other monitor does not")
	}
}

// A key meant for the panel must not reach an open request window.
func TestKeepKeyboard(t *testing.T) {
	win := func(class, title string, x, y, w, h float64) client {
		return client{Address: class, Mapped: true, Class: class, Title: title, At: [2]float64{x, y}, Size: [2]float64{w, h}}
	}
	chrome := win("google-chrome", "Chrome", 0, 0, 1000, 900)
	request := win("broker", "broker request", 300, 200, 470, 560)
	hidden := request
	hidden.Mapped = false
	renamed := request
	renamed.Class, renamed.InitialClass, renamed.Title = "x", "broker", "x"
	press := func(x, y float64) *Press { return &Press{x, y} }
	for _, c := range []struct {
		what    string
		clients []client
		active  client
		press   *Press
		want    bool
	}{
		{"no request window", []client{chrome}, chrome, nil, false},
		{"no request window, a press on the bar", []client{chrome}, chrome, press(500, 950), false},
		{"no windows", nil, client{}, nil, false},
		{"Escape with a request open", []client{chrome, request}, chrome, nil, true},
		{"Escape with the request window in front", []client{chrome, request}, request, nil, true},
		{"a press on the bar with a request open", []client{chrome, request}, chrome, press(500, 950), true},
		{"a press on an empty desktop", []client{request}, request, press(1500, 500), true},
		{"a press on Chrome with a request open", []client{chrome, request}, chrome, press(100, 100), false},
		{"a press on the request window", []client{chrome, request}, request, press(400, 300), false},
		{"a press that has focused nothing", []client{chrome, request}, client{}, press(100, 100), true},
		{"a request window that is gone", []client{chrome, hidden}, chrome, nil, false},
		{"a request window by its first class", []client{chrome, renamed}, chrome, nil, true},
	} {
		if got := keepKeyboard(c.clients, c.active, c.press); got != c.want {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// fakeWindow records what a Drawer does to it.
type fakeWindow struct {
	mu   sync.Mutex
	log  []string
	in   Input
	kb   Keyboard
	last []Rect
}

func (w *fakeWindow) SetInput(in Input, rects []Rect) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.in, w.last = in, rects
	w.log = append(w.log, fmt.Sprintf("input %d", in))
}

func (w *fakeWindow) SetKeyboard(k Keyboard) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kb = k
	w.log = append(w.log, fmt.Sprintf("keyboard %d", k))
}

func (w *fakeWindow) HasTouch() bool { return false }

func (w *fakeWindow) is(t *testing.T, in Input, kb Keyboard) {
	t.Helper()
	for end := time.Now().Add(wait); ; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		ok, log := w.in == in && w.kb == kb, strings.Join(w.log, ", ")
		w.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("want input %d, keyboard %d; got %s", in, kb, log)
		}
	}
}

func (w *fakeWindow) keyboard() Keyboard {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.kb
}

// rig is a Drawer on a fake window and a fake Hyprland.
type rig struct {
	*Drawer
	win  *fakeWindow
	f    *fake
	outs chan bool

	mu      sync.Mutex
	clients string
}

func newRig(t *testing.T, expects bool) *rig {
	t.Helper()
	r := &rig{win: &fakeWindow{}, outs: make(chan bool, 8), clients: `[]`}
	r.f = newFake(t, func(_ int, cmd string) string {
		r.mu.Lock()
		defer r.mu.Unlock()
		switch cmd {
		case "j/layers":
			return fmt.Sprintf(`{"DP-1":{"levels":{"2":[{"x":0,"y":960,"w":1000,"h":40,"namespace":"waybar","pid":2}],`+
				`"3":[{"x":0,"y":0,"w":1000,"h":960,"namespace":"drawer","pid":%d}]}}}`, os.Getpid())
		case "j/clients":
			return r.clients
		case "j/activewindow":
			return `{}`
		}
		return "ok"
	})
	r.Drawer = New(r.win, "drawer", func(bar bool) { r.outs <- bar })
	r.expects = func() bool { return expects }
	r.watch = func(name string, f func(event)) *presses { return watchAt(r.f.sock, name, f) }
	r.Drawer.query = func(request string) ([]byte, error) { return query(r.f.sock, request) }
	return r
}

func (r *rig) setClients(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clients = s
}

const requestUp = `[{"address":"0x1","mapped":true,"class":"broker","title":"broker request","at":[300,200],"size":[470,560]}]`

func TestOpenPressClose(t *testing.T) {
	r := newRig(t, true)
	r.Opened()
	r.win.is(t, Everywhere, Exclusive)
	ev := r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)

	fmt.Fprint(ev, "custom>>bar-anchor-press drawer 150 150\n")
	fmt.Fprint(ev, "custom>>bar-anchor-press drawer 500 500\n")
	if bar := <-r.outs; bar {
		t.Error("a press on the desktop is not the bar's")
	}
	r.win.is(t, Nowhere, NoKeyboard)
	if r.Closing() {
		t.Error("it was already closed")
	}
	r.Opened()
	r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)
	if !r.Closing() {
		t.Error("it was open")
	}
	r.win.is(t, Nowhere, NoKeyboard)
}

func TestAPressOnTheBarSaysSo(t *testing.T) {
	r := newRig(t, true)
	r.Opened()
	ev := r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	fmt.Fprint(ev, "custom>>bar-anchor-press drawer 500 980\n")
	if bar := <-r.outs; !bar {
		t.Error("not the bar's")
	}
}

func TestAnOpenRequestWindowKeepsTheKeyboardBack(t *testing.T) {
	r := newRig(t, true)
	r.setClients(requestUp)
	r.Opened()
	ev := r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)
	fmt.Fprint(ev, "custom>>bar-anchor-press drawer 500 980\n")
	<-r.outs
	r.win.is(t, Nowhere, Exclusive)

	r.Opened()
	r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)
	r.Closing()
	time.Sleep(100 * time.Millisecond)
	if r.win.keyboard() != Exclusive {
		t.Error("the keyboard went to the request window")
	}
}

func TestWithoutPressesTheWindowKeepsTheMonitor(t *testing.T) {
	r := newRig(t, false)
	r.watch = func(string, func(event)) *presses { return nil }
	r.Drawer.query = func(string) ([]byte, error) { return nil, errors.New("no Hyprland") }
	r.Opened()
	r.win.is(t, Everywhere, OnDemand)
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Everywhere, OnDemand)
	r.Closing()
	r.win.is(t, Nowhere, OnDemand)
}

func TestLosingThePressesFallsBack(t *testing.T) {
	r := newRig(t, true)
	r.Opened()
	ev := r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)
	ev.Close()
	r.win.is(t, Everywhere, OnDemand)
}

func TestClosedWhileTheBindsAreMade(t *testing.T) {
	r := newRig(t, true)
	inner, hold := r.watch, make(chan struct{})
	r.watch = func(name string, f func(event)) *presses { <-hold; return inner(name, f) }
	r.Opened()
	r.Closing()
	close(hold)
	for end := time.Now().Add(wait); ; time.Sleep(5 * time.Millisecond) {
		c := r.binds()
		if len(c) == 2 && c[1] == "un"+c[0] {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("binds %q", c)
		}
	}
	r.win.is(t, Nowhere, NoKeyboard)
}

func TestShutdownWaitsForTheBinds(t *testing.T) {
	r := newRig(t, true)
	r.Opened()
	r.f.conn()
	r.Placed([]Rect{{100, 100, 200, 300}})
	r.win.is(t, Panel, Exclusive)
	r.Shutdown()
	if c := r.binds(); len(c) != 2 || c[1] != "un"+c[0] {
		t.Fatalf("binds %q", c)
	}
}

// binds are the changes to the binds, without the other requests.
func (r *rig) binds() []string {
	var out []string
	for _, c := range r.f.changes() {
		if c != "unbind " {
			out = append(out, c)
		}
	}
	return out
}
