// Package approval drives broker's request window: the desktop dialog in
// which a human approves an agent's grant request.
//
// The window is a separate program (broker-dialog) that speaks JSON lines:
// broker writes Messages to its stdin and reads Replies from its stdout.
// The window holds no logic beyond showing what it is told, so everything
// a human approves with is decided here, in broker. A request can also
// show on a Remote (the phone page), alongside the window or alone.
package approval

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"filippo.io/age/plugin"
)

var (
	// ErrDenied means the human pressed Deny or closed the window.
	ErrDenied = errors.New("the human denied the request")
	// ErrClosed means the window went away without an answer: it could not
	// start, or it crashed. Nobody said no.
	ErrClosed = errors.New("the request window closed unexpectedly")
	// ErrTimeout means nobody answered before the request's deadline.
	ErrTimeout = errors.New("nobody answered the request in time")
)

// Secret is one secret the request asks for.
type Secret struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Changed means the secret is still granted, but its value changed in
	// the vault since, so the grant holds the old one: the request is for
	// the new value.
	Changed bool `json:"changed,omitempty"`
	// Expires is set when the secret is still granted, until then, and the
	// request is to extend the grant.
	Expires *time.Time `json:"expires,omitempty"`
}

// Request is what the window shows. broker works out everything but
// Reason, which is the agent's own word and shown as such.
type Request struct {
	Secrets []Secret `json:"secrets"`
	// For is the grant duration asked for, and Choices the durations the
	// human may pick instead (For among them), both in seconds.
	For     int64   `json:"for"`
	Choices []int64 `json:"choices"`
	// Deadline is when the request gives up.
	Deadline time.Time `json:"deadline"`
	// Ancestry is the requesting process chain, nearest first, and Cwd its
	// working directory, both read from /proc.
	Ancestry []string `json:"ancestry"`
	Cwd      string   `json:"cwd,omitempty"`
	// Home lets the window shorten paths to ~.
	Home string `json:"home,omitempty"`
	// Command is what exec --request runs once granted.
	Command []string `json:"command,omitempty"`
	// Zone is the vault's unlock zone. Approve is what approving takes:
	// "touch" (hardware is tried first), "passphrase", or "click" (a plain
	// vault, which unlocks with no human at all).
	Zone    string `json:"zone"`
	Approve string `json:"approve"`
	// Device is the age plugin a touch goes to: "yubikey", "se" (Touch ID).
	Device string `json:"device,omitempty"`
	Reason string `json:"reason,omitempty"`
	// All is set when Secrets is every private secret in the vault.
	All bool `json:"all,omitempty"`
}

// Message is one line from broker to the window.
type Message struct {
	// Type is "request", "prompt", "status", or "done".
	Type    string   `json:"type"`
	Request *Request `json:"request,omitempty"`
	Prompt  *Prompt  `json:"prompt,omitempty"`
	// Text is a status line, or done's outcome.
	Text string `json:"text,omitempty"`
	// Error marks a status or done Text as a failure.
	Error bool `json:"error,omitempty"`
	// Retry, on an error status, asks the human to press Approve to try
	// unlocking again.
	Retry bool `json:"retry,omitempty"`
}

// Prompt asks the human for a value (a passphrase or PIN) or, with Yes
// set, to choose between Yes and No.
type Prompt struct {
	ID     int    `json:"id"`
	Text   string `json:"text"`
	Secret bool   `json:"secret,omitempty"`
	Yes    string `json:"yes,omitempty"`
	No     string `json:"no,omitempty"`
}

// Reply is one line from the window to broker.
type Reply struct {
	// Type is "approve", "deny", "value" (an answer to Prompt ID), or
	// "for" (the human picked another duration).
	Type  string `json:"type"`
	ID    int    `json:"id,omitempty"`
	Value string `json:"value,omitempty"`
	Yes   bool   `json:"yes,omitempty"`
	For   int64  `json:"for,omitempty"`
}

// maxReply bounds one line from the window.
const maxReply = 64 << 10

// Remote is another place a request shows besides the window, such as
// the phone page. It gets every message the window gets, one JSON line
// per Write, and its replies count as the window's. A remote may go away
// and come back: a phone may close its page and open it again.
type Remote interface {
	io.Writer
	Replies() <-chan Reply
}

// Session is one open request, in a window, on remotes, or both.
type Session struct {
	req     Request
	cmd     *exec.Cmd
	in      io.WriteCloser
	send    sync.Mutex
	remotes []Remote

	approve chan struct{}
	values  chan Reply
	done    chan struct{}
	once    sync.Once
	err     error

	// lost is closed when the window went away without an answer, and
	// output is the end of what it printed on stderr.
	lost     chan struct{}
	lostOnce sync.Once
	output   *tail

	mu       sync.Mutex
	forSecs  int64
	promptID int
}

// Start runs the window program cmd and shows req in it, and on remotes,
// until req's deadline. A nil cmd shows it on the remotes alone.
func Start(cmd *exec.Cmd, req Request, remotes ...Remote) (*Session, error) {
	if cmd == nil {
		return New(nil, nil, req, remotes...)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	output := &tail{}
	cmd.Stderr = output
	// Processes the window started may hold its stderr past its exit.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		if len(remotes) == 0 {
			return nil, fmt.Errorf("start request window: %w", err)
		}
		s, nerr := New(nil, nil, req, remotes...)
		if nerr == nil {
			fmt.Fprintf(output, "start request window: %v", err)
			s.output = output
			s.windowLost()
		}
		return s, nerr
	}
	s, err := New(out, in, req, remotes...)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if text := output.String(); text != "" {
			err = fmt.Errorf("%w: %s", err, text)
		}
		return nil, err
	}
	s.cmd, s.output = cmd, output
	return s, nil
}

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 2 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-tailSize:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// New runs a session over a window already connected to r and w, and on
// remotes. With r and w nil there is no window, only the remotes.
func New(r io.Reader, w io.WriteCloser, req Request, remotes ...Remote) (*Session, error) {
	if r == nil && len(remotes) == 0 {
		return nil, errors.New("a request needs a window or a remote to show in")
	}
	s := &Session{
		req:     req,
		in:      w,
		remotes: remotes,
		approve: make(chan struct{}, 1),
		values:  make(chan Reply, 1),
		done:    make(chan struct{}),
		lost:    make(chan struct{}),
		forSecs: req.For,
	}
	if err := s.write(Message{Type: "request", Request: &req}); err != nil {
		if len(remotes) == 0 {
			return nil, fmt.Errorf("%w: %w", ErrClosed, err)
		}
		s.windowLost()
	}
	if r != nil {
		go s.read(r)
	}
	for _, rm := range remotes {
		go s.readRemote(rm)
	}
	go func() {
		t := time.NewTimer(time.Until(req.Deadline))
		defer t.Stop()
		select {
		case <-t.C:
			s.end(ErrTimeout)
		case <-s.done:
		}
	}()
	return s, nil
}

// write sends m to the window and every remote. Only the window's error
// counts: a remote that cannot take a message catches up when it asks
// again.
func (s *Session) write(m Message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	s.send.Lock()
	defer s.send.Unlock()
	for _, rm := range s.remotes {
		_, _ = rm.Write(line)
	}
	if s.in == nil || s.isLost() {
		return nil
	}
	_, err = s.in.Write(line)
	return err
}

// windowLost notes that the window went away without an answer. Where it
// was the only place to answer, that ends the request; a remote may still
// answer otherwise.
func (s *Session) windowLost() {
	s.lostOnce.Do(func() { close(s.lost) })
	if len(s.remotes) == 0 {
		s.end(ErrClosed)
	}
}

// Lost is closed once the window has gone away without an answer. From
// then on nothing on the desktop shows the request, so nothing there may
// approve it.
func (s *Session) Lost() <-chan struct{} { return s.lost }

func (s *Session) isLost() bool {
	select {
	case <-s.lost:
		return true
	default:
		return false
	}
}

// Trouble is what went wrong with the window, for after Finish: "" unless
// it went away without an answer.
func (s *Session) Trouble() string {
	if !s.isLost() {
		return ""
	}
	text := ErrClosed.Error()
	if s.output != nil {
		if out := s.output.String(); out != "" {
			text += ": " + out
		}
	}
	return text
}

// read routes the window's replies until it ends. The window says deny
// itself when the human closes it, so one that ends without that did not
// get an answer.
func (s *Session) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), maxReply)
	for sc.Scan() {
		var rep Reply
		if json.Unmarshal(sc.Bytes(), &rep) != nil {
			continue
		}
		if !s.handle(rep) {
			return
		}
	}
	s.windowLost()
}

// readRemote routes rm's replies until the request ends.
func (s *Session) readRemote(rm Remote) {
	for {
		select {
		case rep := <-rm.Replies():
			if !s.handle(rep) {
				return
			}
		case <-s.done:
			return
		}
	}
}

// handle acts on one reply, and reports whether the request goes on.
func (s *Session) handle(rep Reply) bool {
	switch rep.Type {
	case "approve":
		select {
		case s.approve <- struct{}{}:
		default:
		}
	case "deny":
		s.end(ErrDenied)
		return false
	case "value":
		// Only an answer to the prompt now showing is queued, so a
		// stale one can never crowd it out of the one-slot channel.
		s.mu.Lock()
		current := rep.ID == s.promptID
		s.mu.Unlock()
		if current {
			select {
			case s.values <- rep:
			default:
			}
		}
	case "for":
		s.Pick(rep.For)
	}
	return true
}

// Pick sets the grant duration to secs if it is one of the choices.
func (s *Session) Pick(secs int64) {
	for _, c := range s.req.Choices {
		if c == secs {
			s.mu.Lock()
			s.forSecs = secs
			s.mu.Unlock()
			return
		}
	}
}

func (s *Session) end(err error) {
	s.once.Do(func() {
		s.err = err
		close(s.done)
	})
}

// Done is closed once the request is over without an approval: denied,
// the window gone with nowhere else to answer, or the deadline passed. Err
// says which.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err is why Done closed.
func (s *Session) Err() error {
	<-s.done
	return s.err
}

// For is the grant duration the human settled on.
func (s *Session) For() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Duration(s.forSecs) * time.Second
}

// Approved delivers each press of Approve (at most one waiting).
func (s *Session) Approved() <-chan struct{} { return s.approve }

// WaitApprove blocks until the human presses Approve, or the request ends.
func (s *Session) WaitApprove() error {
	select {
	case <-s.approve:
		return nil
	case <-s.done:
		return s.err
	}
}

// Status shows text under the request. With retry, it is an error and the
// window offers Approve again; WaitApprove then waits for that press.
func (s *Session) Status(text string, isErr, retry bool) {
	_ = s.write(Message{Type: "status", Text: text, Error: isErr, Retry: retry})
}

// Finish shows the outcome, waits briefly for the window to close itself,
// and ends the session.
func (s *Session) Finish(text string, isErr bool) {
	_ = s.write(Message{Type: "done", Text: text, Error: isErr})
	s.end(nil)
	if s.in == nil {
		return
	}
	// A window that ends now was told to.
	s.lostOnce.Do(func() {})
	if s.cmd == nil {
		_ = s.in.Close()
		return
	}
	exited := make(chan struct{})
	go func() {
		_ = s.cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-exited
	}
	_ = s.in.Close()
}

// UI is the ClientUI unlocking runs with: passphrase and PIN prompts, and
// plugin messages ("touch your YubiKey"), all go to the window.
func (s *Session) UI() *plugin.ClientUI {
	return &plugin.ClientUI{
		DisplayMessage: func(name, message string) error {
			s.Status(message, false, false)
			return nil
		},
		RequestValue: func(name, prompt string, secret bool) (string, error) {
			rep, err := s.ask(Prompt{Text: prompt, Secret: secret})
			return rep.Value, err
		},
		Confirm: func(name, prompt, yes, no string) (bool, error) {
			rep, err := s.ask(Prompt{Text: prompt, Yes: yes, No: no})
			return rep.Yes, err
		},
		WaitTimer: func(name string) {
			s.Status("waiting on the "+name+" plugin", false, false)
		},
	}
}

// ask shows p and waits for its answer, or the end of the request.
func (s *Session) ask(p Prompt) (Reply, error) {
	s.mu.Lock()
	s.promptID++
	p.ID = s.promptID
	s.mu.Unlock()
	if err := s.write(Message{Type: "prompt", Prompt: &p}); err != nil {
		return Reply{}, err
	}
	for {
		select {
		case rep := <-s.values:
			if rep.ID == p.ID {
				return rep, nil
			}
		case <-s.done:
			if s.err == nil {
				return Reply{}, ErrDenied
			}
			return Reply{}, s.err
		}
	}
}
