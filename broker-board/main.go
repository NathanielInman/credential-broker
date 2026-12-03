// Command broker-board is Signal Box's panel window: the view that springs
// out of broker's lamp in the bar.
//
// "broker board serve" runs it and speaks JSON lines with it, the same way
// broker speaks with broker-dialog: what to show arrives on stdin and goes
// to the page as it is; what the human does comes back on stdout. The page
// (ui.html) holds all the presentation and none of the decisions: it never
// sees a secret's value, and anything it asks for goes through broker.
//
// It is a separate program so broker itself stays pure Go. The window is a
// GTK 4 layer-shell surface with WebKitGTK 6 on linux (window_linux.c).
package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/NathanielInman/credential-broker/broker-board/outside"
)

//go:embed ui.html
var page string

// maxMessage bounds one line from broker; a snapshot of a large log can be
// a few hundred kilobytes.
const maxMessage = 8 << 20

var (
	// proto is where replies go: the real stdout, kept apart from fd 1 so
	// nothing a GUI library prints can corrupt the protocol.
	proto *os.File
	send  sync.Mutex

	ready     = make(chan struct{})
	readyOnce sync.Once

	// drawer closes the panel on a press outside it. Its name is the
	// window's layer-shell namespace.
	drawer = outside.New(layerWindow{}, "broker-board", onOutside)

	// opening is the number of the last show, which the page sends back, so
	// what an earlier opening's closing animation still says is ignored.
	opening atomic.Int64
)

func init() {
	// GUI toolkits must run on the main thread.
	runtime.LockOSThread()
}

func main() {
	var err error
	if proto, err = protocolOut(); err != nil {
		os.Exit(1)
	}
	platformInit()
	newWindow(page)
	go pump()
	go onSignal()
	runWindow()
	drawer.Shutdown()
	send.Lock()
	proto.Close()
	send.Unlock()
}

// onSignal leaves no binds in Hyprland when the process is told to stop.
func onSignal() {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	<-stop
	time.AfterFunc(2*time.Second, func() { os.Exit(1) })
	drawer.Shutdown()
	quitWindow()
}

// pump hands each message from broker to the page once it has loaded,
// mapping the window first for show, and quits when broker goes away.
func pump() {
	<-ready
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), maxMessage)
	for sc.Scan() {
		line := sc.Bytes()
		var m struct {
			Type    string `json:"type"`
			Bar     string `json:"bar"`
			Opening int64  `json:"opening"`
			Anchor  *struct {
				Monitor string `json:"monitor"`
			} `json:"anchor"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch m.Type {
		case "init":
			drawer.SetBar(m.Bar)
		case "show":
			monitor := ""
			if m.Anchor != nil {
				monitor = m.Anchor.Monitor
			}
			opening.Store(m.Opening)
			drawer.Opened()
			showWindow(monitor)
		case "hide":
			drawer.Closing()
		}
		// The line goes in as a JS string literal for the page to parse,
		// never as code. json.Marshal escapes everything that matters.
		lit, _ := json.Marshal(string(line))
		evalPage("board.receive(" + string(lit) + ")")
	}
	quitWindow()
}

func reply(line string) {
	send.Lock()
	defer send.Unlock()
	_, _ = proto.WriteString(line + "\n")
}

// onOutside handles a press outside the panel: the pointer and the keyboard
// are given up, and the page has yet to close.
func onOutside(bar bool) {
	id := opening.Load()
	replyClosing(id, "click outside", bar)
	evalPage(fmt.Sprintf("board.close(%d)", id))
}

// replyClosing tells broker the panel closes, ahead of the animation. With
// bar, a press on the bar closed it, and the toggle the bar may be about to
// run is that same press.
func replyClosing(id int64, why string, bar bool) {
	b, _ := json.Marshal(map[string]any{"type": "closing", "opening": id, "why": why, "bar": bar})
	reply(string(b))
}

// onMessage handles one message from the page, on the GUI thread.
func onMessage(line string) {
	var m struct {
		Type    string         `json:"type"`
		Opening int64          `json:"opening"`
		Why     string         `json:"why"`
		Rects   []outside.Rect `json:"rects"`
	}
	if json.Unmarshal([]byte(line), &m) != nil {
		return
	}
	switch m.Type {
	case "ready":
		readyOnce.Do(func() { close(ready) })
		reply(line)
	case "placed":
		if m.Opening == opening.Load() {
			drawer.Placed(m.Rects)
		}
	case "closing":
		if m.Opening == opening.Load() && drawer.Closing() {
			replyClosing(m.Opening, m.Why, false)
		}
	case "hidden":
		// A panel that has opened again since is not hidden.
		if m.Opening != opening.Load() {
			return
		}
		drawer.Closing()
		hideWindow()
		reply(line)
	default:
		reply(line)
	}
}

// onHidden handles the compositor closing the surface.
func onHidden() {
	drawer.Closing()
	reply(fmt.Sprintf(`{"type":"hidden","opening":%d}`, opening.Load()))
}
