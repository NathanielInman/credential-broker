package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/NathanielInman/credential-broker/internal/board"
	"github.com/NathanielInman/credential-broker/internal/paths"
)

func newBoardServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "serve",
		Short:  "Run the Signal Box panel (started by broker board)",
		Hidden: true,
		Args:   usageArgs(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := paths.Resolve()
			if err != nil {
				return err
			}
			s := &boardServer{p: p, stderr: c.ErrOrStderr()}
			return s.serve()
		},
	}
}

// boardServer owns the panel: it listens on the board socket for
// toggles, keeps the panel's window program (broker-board) fed with
// snapshots while it shows, and carries out what the human does in it by
// running broker's own commands.
type boardServer struct {
	p      paths.Paths
	stderr io.Writer

	mu       sync.Mutex
	child    *exec.Cmd
	childIn  io.WriteCloser
	ready    chan struct{}
	visible  bool
	anchor   *board.Anchor
	hiddenAt time.Time
	lastSent []byte
	// opening counts shows; the window sends back the one it speaks of.
	opening int64
	// barPress is when a press on the bar closed the panel, and toldAt when
	// another drawer last told it to hide.
	barPress, toldAt time.Time
}

// sameClick is how soon after a press on the bar a toggle is that same press.
const sameClick = 600 * time.Millisecond

// swallowToggle says whether a toggle of the closed panel is the second half
// of a click on the bar that has already closed it: the press closed the
// panel, and the bar then runs its command for the same click. A press that
// opened another drawer was not for this one. Each press counts once.
func (s *boardServer) swallowToggle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.barPress
	s.barPress = time.Time{}
	return !at.IsZero() && time.Since(at) < sameClick && s.toldAt.Before(at)
}

// closing notes that the panel began to close by itself, ahead of its
// animation.
func (s *boardServer) closing(m boardAction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The panel was shown again, or a toggle closed it first.
	if m.Opening != s.opening || !s.visible {
		return
	}
	s.visible, s.hiddenAt = false, time.Now()
	s.barPress = time.Time{}
	if m.Bar {
		s.barPress = s.hiddenAt
	}
}

// told hides the panel because another app's drawer opened.
func (s *boardServer) told() {
	s.mu.Lock()
	s.toldAt = time.Now()
	s.mu.Unlock()
	s.hide()
}

func (s *boardServer) serve() error {
	sock := s.p.BoardSocket()
	if _, err := boardCall(sock, boardRequest{Cmd: "ping"}); err == nil {
		return errors.New("the Signal Box panel is already running")
	}
	if err := paths.MkdirAll(s.p.Run); err != nil {
		return err
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	defer ln.Close()
	_ = os.Chmod(sock, paths.FileMode)
	// Another app's drawer opening closes this panel.
	if stop, err := listenDrawers(drawersDir(), drawerName, s.told); err != nil {
		fmt.Fprintf(s.stderr, "board: %v\n", err)
	} else {
		defer stop()
	}
	go s.tick()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

func (s *boardServer) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, 1<<20)).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req boardRequest
	reply := map[string]any{"ok": true}
	if err := json.Unmarshal(line, &req); err != nil {
		reply = map[string]any{"ok": false, "error": "bad request"}
	} else {
		switch req.Cmd {
		case "ping":
		case "snapshot":
			snap, _, err := boardSnapshot(s.p)
			if err != nil {
				reply = map[string]any{"ok": false, "error": err.Error()}
				break
			}
			reply["lamp"] = snap.Lamp
			reply["live"] = snap.Lamp.Count
			reply["asks"] = len(snap.Asks)
			reply["missed"] = len(snap.Missed)
		case "toggle":
			s.mu.Lock()
			vis := s.visible
			s.mu.Unlock()
			if vis {
				s.hide()
			} else if s.swallowToggle() {
				// The press that closed it was this click's.
			} else if err := s.show(req.Anchor, req.Tab); err != nil {
				reply = map[string]any{"ok": false, "error": err.Error()}
			}
		case "show":
			if err := s.show(req.Anchor, req.Tab); err != nil {
				reply = map[string]any{"ok": false, "error": err.Error()}
			}
		case "hide":
			fmt.Fprintln(s.stderr, "board: hide asked on the socket")
			s.hide()
		case "board_visible":
			s.mu.Lock()
			reply["visible"] = s.visible
			s.mu.Unlock()
		default:
			reply = map[string]any{"ok": false, "error": "unknown cmd " + strconv.Quote(req.Cmd)}
		}
	}
	b, _ := json.Marshal(reply)
	_, _ = conn.Write(append(b, '\n'))
}

// send writes one message to the panel's window, if it is running.
func (s *boardServer) send(msg any) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.childIn == nil {
		return
	}
	if _, err := s.childIn.Write(append(b, '\n')); err != nil {
		fmt.Fprintf(s.stderr, "board: write to window: %v\n", err)
	}
}

// ensureWindow starts broker-board if it is not running, and waits for
// its page to load.
func (s *boardServer) ensureWindow() error {
	s.mu.Lock()
	if s.child != nil {
		ready := s.ready
		s.mu.Unlock()
		<-ready
		return nil
	}
	path, err := boardWindowPath()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	cmd := exec.Command(path)
	in, err := cmd.StdinPipe()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	cmd.Stderr = s.stderr
	if err := cmd.Start(); err != nil {
		s.mu.Unlock()
		return err
	}
	ready := make(chan struct{})
	// A new window has not been hidden yet: without this, a hiddenAt left
	// from the last window (which lingered out long ago) let tick retire
	// this one while its page loaded, and the click that opened it showed
	// nothing.
	s.child, s.childIn, s.ready, s.lastSent, s.hiddenAt = cmd, in, ready, nil, time.Time{}
	s.mu.Unlock()
	go s.readWindow(cmd, out, ready)

	cfg, _ := board.LoadConfig(s.p.BoardConfig())
	if cfg == nil {
		cfg = &board.Config{}
		cfg.Defaults()
	}
	home, _ := os.UserHomeDir()
	select {
	case <-ready:
	case <-time.After(8 * time.Second):
		s.mu.Lock()
		s.hiddenAt = time.Now()
		s.mu.Unlock()
		return errors.New("the Signal Box window did not load")
	}
	s.send(map[string]any{"type": "init", "theme": board.LoadTheme(board.DrawersCSS(home), s.p.BoardCSS()), "bar": cfg.Board.Namespace})
	return nil
}

// readWindow handles what the panel's page says until the window exits.
func (s *boardServer) readWindow(cmd *exec.Cmd, out io.Reader, ready chan struct{}) {
	readyOnce := sync.Once{}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 4096), 1<<20)
	for sc.Scan() {
		var m boardAction
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m.Type {
		case "ready":
			readyOnce.Do(func() { close(ready) })
		case "hidden":
			fmt.Fprintf(s.stderr, "board: %s\n", sc.Bytes())
			s.mu.Lock()
			if m.Opening == s.opening {
				s.visible, s.hiddenAt = false, time.Now()
			}
			s.mu.Unlock()
		case "closing":
			s.closing(m)
		case "action":
			go s.act(m)
		case "log":
			fmt.Fprintf(s.stderr, "board: %s\n", sc.Bytes())
		}
	}
	err := cmd.Wait()
	s.mu.Lock()
	if s.child == cmd {
		s.child, s.childIn, s.visible = nil, nil, false
		if err != nil {
			fmt.Fprintf(s.stderr, "board: window exited: %v\n", err)
		}
	}
	s.mu.Unlock()
	// After the state is cleared, so a show waiting on ready sees the
	// window is gone.
	readyOnce.Do(func() { close(ready) })
}

func (s *boardServer) show(a *board.Anchor, tab string) error {
	// A window that quits while it loads gets one more try; never mark
	// the panel visible with no window behind it, or the next click is
	// taken as a close.
	for try := 0; ; try++ {
		if err := s.ensureWindow(); err != nil {
			return err
		}
		s.mu.Lock()
		alive := s.childIn != nil
		s.mu.Unlock()
		if alive {
			break
		}
		if try == 1 {
			return errors.New("the Signal Box window quit as it opened; see board.log")
		}
	}
	s.mu.Lock()
	if a != nil {
		s.anchor = a
	}
	anchor := s.anchor
	s.visible = true
	s.lastSent = nil
	s.barPress = time.Time{}
	s.opening++
	opening := s.opening
	s.mu.Unlock()
	s.push()
	if b, err := json.Marshal(anchor); err == nil {
		fmt.Fprintf(s.stderr, "board: show anchor %s\n", b)
	}
	s.send(map[string]any{"type": "show", "anchor": anchor, "tab": tab, "opening": opening})
	// One drawer open at a time across the waybar apps: the others close.
	dir := drawersDir()
	go tellDrawers(dir, drawerName, markDrawer(dir, drawerName))
	return nil
}

func (s *boardServer) hide() {
	s.mu.Lock()
	s.visible, s.hiddenAt = false, time.Now()
	s.mu.Unlock()
	s.send(map[string]string{"type": "hide"})
}

// push sends a fresh snapshot to the page when it changed.
func (s *boardServer) push() {
	snap, _, err := boardSnapshot(s.p)
	if err != nil {
		s.send(map[string]any{"type": "error", "text": err.Error()})
		return
	}
	// Now and the lamp's fraction change every second, and the page counts
	// down on its own; compare without them, so the page only redraws when
	// something it shows changed.
	frac := snap.Lamp.Frac
	snap.Now, snap.Lamp.Frac = time.Time{}, 0
	b, _ := json.Marshal(snap)
	snap.Lamp.Frac = frac
	s.mu.Lock()
	same := bytes.Equal(b, s.lastSent)
	s.lastSent = b
	s.mu.Unlock()
	if same {
		return
	}
	snap.Now = time.Now()
	s.send(map[string]any{"type": "snapshot", "snapshot": snap})
}

// tick refreshes the open panel every second and lets the hidden one go
// once it has lingered.
func (s *boardServer) tick() {
	for range time.Tick(time.Second) {
		s.mu.Lock()
		vis, child, hiddenAt := s.visible, s.child, s.hiddenAt
		s.mu.Unlock()
		if vis {
			s.push()
			continue
		}
		if child == nil {
			continue
		}
		linger := 10 * time.Minute
		if cfg, err := board.LoadConfig(s.p.BoardConfig()); err == nil {
			linger = cfg.Board.Linger.D()
		}
		if !hiddenAt.IsZero() && time.Since(hiddenAt) > linger {
			s.retire(linger)
		}
	}
}

// retire lets the hidden window go once it has lingered: closing its
// stdin makes it quit. It checks again under the lock, since a click may
// have opened the panel or started a new window since tick looked.
func (s *boardServer) retire(linger time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.visible || s.child == nil || s.hiddenAt.IsZero() || time.Since(s.hiddenAt) <= linger {
		return
	}
	if s.childIn != nil {
		_ = s.childIn.Close()
		s.childIn = nil
	}
	s.child = nil
}

// boardAction is a message from the panel's page.
type boardAction struct {
	Type   string   `json:"type"`
	Action string   `json:"action"`
	ID     string   `json:"id"`
	Names  []string `json:"names"`
	For    int64    `json:"for"`
	Reason string   `json:"reason"`
	Keys   []string `json:"keys"`
	// Opening and Bar come with closing and hidden: which show the panel
	// speaks of, and whether a press on the bar closed it.
	Opening int64 `json:"opening"`
	Bar     bool  `json:"bar"`
}

// act carries out one thing the human did in the panel. Taking access
// away runs at once; anything that grants goes through broker request,
// so the request window (or the phone) asks for the touch as always.
func (s *boardServer) act(m boardAction) {
	result := func(ok bool, text string) {
		s.send(map[string]any{"type": "result", "id": m.ID, "ok": ok, "text": text})
		s.mu.Lock()
		s.lastSent = nil
		s.mu.Unlock()
		s.push()
	}
	for _, n := range m.Names {
		if err := validName(n); err != nil {
			result(false, err.Error())
			return
		}
	}
	switch m.Action {
	case "revoke":
		if len(m.Names) == 0 {
			return
		}
		out, err := runSelf(append([]string{"revoke"}, m.Names...)...)
		if err != nil {
			result(false, "Could not revoke: "+err.Error())
			return
		}
		result(true, summarize("Revoked", out, "revoked "))
	case "revoke_all":
		out, err := runSelf("revoke", "--all")
		if err != nil {
			result(false, "Could not revoke: "+err.Error())
			return
		}
		result(true, summarize("Revoked", out, "revoked "))
	case "request":
		if len(m.Names) == 0 || m.For <= 0 {
			return
		}
		dur := shortDuration(time.Duration(m.For) * time.Second)
		args := append([]string{"request"}, m.Names...)
		args = append(args, "--for", dur)
		if m.Reason != "" {
			args = append(args, "--reason", m.Reason)
		}
		_, err := runSelf(args...)
		if err != nil {
			result(false, "Not granted: "+err.Error())
			return
		}
		result(true, "Granted "+joinNames(m.Names)+" for "+dur)
	case "dismiss":
		if err := board.Dismiss(s.p.BoardDismissed(), m.Keys...); err != nil {
			result(false, err.Error())
			return
		}
		result(true, "Dismissed")
	}
}

func validName(n string) error {
	for _, r := range n {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return fmt.Errorf("invalid secret name %q", n)
		}
	}
	if n == "" || n[0] == '-' {
		return fmt.Errorf("invalid secret name %q", n)
	}
	return nil
}

// summarize turns "revoked A\nrevoked B" into "Revoked A, B".
func summarize(verb string, out []byte, prefix string) string {
	var names []string
	for _, l := range bytes.Split(out, []byte("\n")) {
		if n, ok := bytes.CutPrefix(l, []byte(prefix)); ok {
			names = append(names, string(bytes.TrimSpace(n)))
		}
	}
	if len(names) == 0 {
		return "Nothing was granted"
	}
	return verb + " " + joinNames(names)
}

func joinNames(names []string) string {
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", names[0], len(names)-1)
	}
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}
