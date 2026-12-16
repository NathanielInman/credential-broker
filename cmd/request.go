package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/plugin"
	"github.com/spf13/cobra"

	"github.com/Lamproom/credential-broker/internal/agenterr"
	"github.com/Lamproom/credential-broker/internal/approval"
	"github.com/Lamproom/credential-broker/internal/audit"
	"github.com/Lamproom/credential-broker/internal/board"
	"github.com/Lamproom/credential-broker/internal/config"
	"github.com/Lamproom/credential-broker/internal/paths"
	"github.com/Lamproom/credential-broker/internal/phone"
	"github.com/Lamproom/credential-broker/internal/plain"
	"github.com/Lamproom/credential-broker/internal/procinfo"
	"github.com/Lamproom/credential-broker/internal/vault"
)

// requestTimeout is how long a request waits for the human by default.
const requestTimeout = 2 * time.Minute

// requestGrace is how long past its deadline request waits for the
// approver to report back before giving up on it.
const requestGrace = 15 * time.Second

// unlockAttempts bounds how often the window offers to retry a failed
// unlock (a mistyped passphrase, an unplugged key).
const unlockAttempts = 3

// maxReason is how much of an agent's reason is shown, in characters.
const maxReason = 1000


// approverEnv is the environment the approver gets: enough to find the
// vault, the desktop, and age plugins, and nothing else of the agent's.
var approverEnv = []string{
	"HOME", "PATH", "LANG", "LC_ALL", "USER", "TMPDIR",
	// Windows: a process without SystemRoot cannot start Winsock, and
	// WebView2 keeps its data under LOCALAPPDATA.
	"SYSTEMROOT", "WINDIR", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP",
	"PATHEXT", "COMSPEC", "USERNAME", "USERDOMAIN", "HOMEDRIVE", "HOMEPATH", "PROGRAMDATA",
	"BROKER_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "GDK_BACKEND",
}

// requestFile is what request hands the approver on stdin.
type requestFile struct {
	Names    []string  `json:"names"`
	For      int64     `json:"for"`
	Reason   string    `json:"reason,omitempty"`
	Command  []string  `json:"command,omitempty"`
	PID      int       `json:"pid"`
	Deadline time.Time `json:"deadline"`
	// Extend asks again for live grants that end too soon for For (see
	// extendUntil), not only for missing ones.
	Extend bool `json:"extend,omitempty"`
}

// requestResult is the approver's answer on stdout.
type requestResult struct {
	// Error is an agenterr code; empty means granted.
	Error   string          `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`
	Granted []grantedSecret `json:"granted,omitempty"`
}

type grantedSecret struct {
	Name    string    `json:"name"`
	For     string    `json:"for"`
	Expires time.Time `json:"expires"`
}

func newRequestCmd() *cobra.Command {
	var dur, timeout time.Duration
	var reason string
	c := &cobra.Command{
		Use:   "request NAME... [--for DUR] [--reason TEXT]",
		Short: "Ask the human for a grant in a window on their desktop",
		Long: "request opens a window on the human's desktop asking them to grant the\n" +
			"private NAMEs, and waits (up to --timeout) for them to approve with a\n" +
			"touch, their passphrase, or a click, depending on the vault. --reason is\n" +
			"shown to them as your words. Names already granted need nothing, unless\n" +
			"--for asks for longer than their grant has left: then the window offers\n" +
			"to extend it.",
		GroupID: groupAgent,
		Args:    usageArgs(cobra.MinimumNArgs(1)),
		RunE: func(c *cobra.Command, names []string) error {
			v, err := openVault()
			if err != nil {
				record(c, audit.Entry{Action: audit.Request, Names: names}, err)
				return err
			}
			ttl, err := grantDuration(v.Config(), c.Flags().Changed("for"), dur, false)
			if err != nil {
				return err
			}
			extend := c.Flags().Changed("for")
			return requestGrants(c, v, names, ttl, extend, reason, nil, timeout, c.OutOrStdout())
		},
	}
	c.Flags().DurationVar(&dur, "for", 0, "grant duration to ask for (default from config, max 24h)")
	c.Flags().StringVar(&reason, "reason", "", "why you need them, shown to the human")
	c.Flags().DurationVar(&timeout, "timeout", requestTimeout, "how long to wait for the human")
	return c
}

// requestGrants asks the human, in the request window, to grant whichever
// private names have no live grant (with extend, or one that ends too soon
// for ttl), and reports each grant on out. When
// there is no window to ask in, it fails with the same no_grant error exec
// gives, so the agent can still hand the human a terminal command.
func requestGrants(c *cobra.Command, v *vault.Vault, names []string, ttl time.Duration, extend bool, reason string, argv []string, timeout time.Duration, out io.Writer) error {
	var until time.Time
	if extend {
		until = extendUntil(ttl)
	}
	missing, err := ungranted(v, names, until)
	if err != nil || len(missing) == 0 {
		return err
	}
	var missingNames, changed []string
	for _, s := range missing {
		missingNames = append(missingNames, s.Name)
		if s.Changed {
			changed = append(changed, s.Name)
		}
	}
	e := audit.Entry{Action: audit.Request, Names: missingNames, Tier: string(vault.Private), For: shortDuration(ttl), Reason: reason}
	if len(argv) > 0 {
		e.Cmd = argv[0]
	}
	noWindow := func(why error) error {
		err := &agenterr.Error{
			Code:     agenterr.NoGrant,
			Names:    missingNames,
			Changed:  changed,
			AskHuman: "broker grant " + strings.Join(missingNames, " ") + " --for " + shortDuration(ttl),
			Message:  "no request window: " + why.Error(),
		}
		record(c, e, err)
		return err
	}
	if timeout <= 0 {
		return agenterr.New(agenterr.Usage, "--timeout %s is not positive", timeout)
	}
	if err := requestWindow(v.Config()); err != nil {
		return noWindow(err)
	}

	req, err := json.Marshal(requestFile{
		Names:    missingNames,
		For:      int64(ttl / time.Second),
		Reason:   reason,
		Command:  argv,
		PID:      os.Getpid(),
		Deadline: time.Now().Add(timeout).UTC(),
		Extend:   extend,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+requestGrace)
	defer cancel()
	stdout, lerr := launchApprover(ctx, req, c.ErrOrStderr())
	var res requestResult
	if err := json.Unmarshal(lastLine(stdout), &res); err != nil {
		if ctx.Err() != nil {
			return requestTimedOut(missingNames, ttl)
		}
		if lerr == nil {
			lerr = err
		}
		return noWindow(fmt.Errorf("the approver failed: %w", lerr))
	}
	switch agenterr.Code(res.Error) {
	case "":
	case agenterr.NoGrant:
		// The approver logged it. A terminal is the way that is left.
		return &agenterr.Error{
			Code:     agenterr.NoGrant,
			Names:    missingNames,
			Changed:  changed,
			AskHuman: "broker grant " + strings.Join(missingNames, " ") + " --for " + shortDuration(ttl),
			Message:  res.Message,
		}
	case agenterr.RequestTimeout:
		return requestTimedOut(missingNames, ttl)
	default:
		return &agenterr.Error{Code: agenterr.Code(res.Error), Names: missingNames, Message: res.Message}
	}
	for _, g := range res.Granted {
		fmt.Fprintf(out, "granted %s for %s (until %s)\n", g.Name, g.For, g.Expires.Local().Format(time.DateTime))
	}
	return nil
}

func requestTimedOut(names []string, ttl time.Duration) error {
	return &agenterr.Error{
		Code:     agenterr.RequestTimeout,
		Names:    names,
		AskHuman: "broker grant " + strings.Join(names, " ") + " --for " + shortDuration(ttl),
		Message:  "nobody answered the request window in time",
	}
}

// lastLine is the last non-empty line of b, where the approver's result is.
func lastLine(b []byte) []byte {
	b = bytes.TrimRight(b, "\n")
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		return b[i+1:]
	}
	return b
}

// missingGrant is a private secret exec cannot use until it is granted.
type missingGrant struct {
	vault.Secret
	// Changed means it is still granted, but with a value the vault has
	// since replaced, so this asks again for the new one.
	Changed bool
	// Expires is set when the grant is live but ends before the duration
	// asked for, so this asks to extend it.
	Expires *time.Time
}

// extendUntil is how long a live grant must last for a request asking for
// ttl to leave it be: ttl from now, less a tenth of it (a minute at
// least), so asking twice in a row does not open a second window.
func extendUntil(ttl time.Duration) time.Time {
	return time.Now().Add(ttl - max(ttl/10, time.Minute))
}

// ungranted resolves names to the private secrets among them without a
// live grant, including those whose grant holds a value since changed,
// and, when until is set, those whose live grant ends before it. Unknown
// names fail, since no grant would fix them.
func ungranted(v *vault.Vault, names []string, until time.Time) ([]missingGrant, error) {
	var out []vault.Secret
	var unknown []string
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		s, err := v.Get(name)
		if err != nil {
			if agenterr.From(err).Code == agenterr.UnknownSecret {
				unknown = append(unknown, name)
				continue
			}
			return nil, err
		}
		if s.Tier == vault.Private {
			out = append(out, s)
		}
	}
	if len(unknown) > 0 {
		return nil, &agenterr.Error{Code: agenterr.UnknownSecret, Names: unknown}
	}
	if len(out) == 0 {
		return nil, nil
	}
	kr, err := userKeyring()
	if err != nil {
		return nil, err
	}
	var missing []missingGrant
	for _, s := range out {
		st, err := lookupGrant(kr, v, s.Name)
		if err != nil {
			return nil, err
		}
		switch {
		case !st.Live:
			missing = append(missing, missingGrant{Secret: s, Changed: st.Changed})
		case !until.IsZero() && st.Expires != nil && st.Expires.Before(until):
			missing = append(missing, missingGrant{Secret: s, Expires: st.Expires})
		}
	}
	return missing, nil
}

// requestWindow reports why a request cannot be shown anywhere, or nil:
// it needs the desktop window or an enrolled phone.
var requestWindow = func(cfg *config.Config) error {
	err := desktopWindow()
	if err != nil && cfg.Phone != nil && len(cfg.Phones()) > 0 {
		return nil
	}
	return err
}

// desktopWindow reports why no request window can open on the desktop,
// or nil. The approver asks too, since a request may go to a phone alone.
var desktopWindow = func() error {
	if err := desktopSession(); err != nil {
		return err
	}
	_, err := dialogPath()
	return err
}

// dialogPath finds broker-dialog beside the broker executable, else on
// PATH.
func dialogPath() (string, error) {
	if exe, err := os.Executable(); err == nil {
		// LookPath on a path adds .exe on Windows.
		if p, err := exec.LookPath(filepath.Join(filepath.Dir(exe), "broker-dialog")); err == nil {
			return p, nil
		}
	}
	p, err := exec.LookPath("broker-dialog")
	if err != nil {
		return "", errors.New("broker-dialog is not installed beside broker or on PATH")
	}
	return p, nil
}

// dialogCommand is the request window program. Tests replace it.
var dialogCommand = func() (*exec.Cmd, error) {
	p, err := dialogPath()
	if err != nil {
		return nil, err
	}
	return exec.Command(p), nil
}

// launchApprover runs "broker approve" with req on its stdin and returns
// its stdout. The approver unlocks the vault, so it must not be the
// agent's descendant: under ptrace_scope 1 a process may read its
// descendants' memory. systemd-run makes it a child of the user's service
// manager instead, which also keeps the window up if the agent's command
// is killed. Without systemd it runs in a session of its own. Tests
// replace this.
var launchApprover = func(ctx context.Context, req []byte, stderr io.Writer) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var env []string
	for _, k := range approverEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	var cmd *exec.Cmd
	if run, err := exec.LookPath("systemd-run"); err == nil {
		var deadline requestFile
		_ = json.Unmarshal(req, &deadline)
		max := int(time.Until(deadline.Deadline)/time.Second) + int(requestGrace/time.Second)
		args := []string{"--user", "--quiet", "--collect", "--wait", "--pipe",
			fmt.Sprintf("--property=RuntimeMaxSec=%d", max)}
		for _, kv := range env {
			args = append(args, "--setenv="+kv)
		}
		cmd = exec.CommandContext(ctx, run, append(args, "--", exe, "approve")...)
	} else {
		cmd = exec.CommandContext(ctx, exe, "approve")
		cmd.Env = env
		cmd.SysProcAttr = newSession()
	}
	cmd.Stdin = bytes.NewReader(req)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, stderr
	err = cmd.Run()
	return out.Bytes(), err
}

func newApproveCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "approve",
		Short:  "Show a request window and grant what the human approves (run by request)",
		Hidden: true,
		Args:   usageArgs(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			// Nothing running as this user may attach to the process that
			// holds the unwrapped private tier identity.
			if err := harden(); err != nil {
				return err
			}
			var req requestFile
			if err := json.NewDecoder(io.LimitReader(c.InOrStdin(), 1<<20)).Decode(&req); err != nil {
				return agenterr.New(agenterr.Usage, "approve reads a request on stdin: %v", err)
			}
			e := audit.Entry{Action: audit.Request, Names: req.Names, Tier: string(vault.Private), Reason: req.Reason, PID: req.PID}
			if len(req.Command) > 0 {
				e.Cmd = req.Command[0]
			}
			res, err := approve(&req, &e, c.ErrOrStderr())
			if err != nil {
				ae := agenterr.From(err)
				res = requestResult{Error: string(ae.Code), Message: ae.Message}
			}
			if e.PID != 0 {
				record(c, e, err)
			}
			enc := json.NewEncoder(c.OutOrStdout())
			enc.SetEscapeHTML(false)
			return enc.Encode(res)
		},
	}
}

// approve shows req in the request window, on enrolled phones, or both,
// and grants what the human approves. It fills in e for the audit log as
// it learns more.
func approve(req *requestFile, e *audit.Entry, stderr io.Writer) (requestResult, error) {
	var res requestResult
	ttl := time.Duration(req.For) * time.Second
	if ttl <= 0 || ttl > maxGrant {
		return res, agenterr.New(agenterr.Usage, "grant duration %s is not between 0 and %s", ttl, shortDuration(maxGrant))
	}
	e.For = shortDuration(ttl)
	cwd, ancestry, err := requester(req.PID)
	if err != nil {
		e.PID = 0 // not a requester worth logging as one
		return res, err
	}
	e.Cwd, e.Ancestry = cwd, ancestry

	p, err := paths.Resolve()
	if err != nil {
		return res, err
	}
	v, err := vault.Open(p)
	if err != nil {
		return res, err
	}
	// Signal Box shows the request while it is open, and as waiting
	// while another window holds the lock.
	ask := board.Ask{Names: req.Names, For: e.For, Reason: req.Reason, Cwd: cwd, Ancestry: ancestry,
		Cmd: strings.Join(req.Command, " "), Opened: time.Now().UTC(), Deadline: req.Deadline, Queued: true, Extend: req.Extend, PID: req.PID}
	_ = board.WriteAsk(p.AsksDir(), ask)
	defer board.RemoveAsk(p.AsksDir(), req.PID)

	// One window at a time. A request that waited behind another often
	// finds its names granted by then and needs no window at all.
	unlock, err := lockRequests(p, req.Deadline)
	if err != nil {
		return res, requestErr(err)
	}
	defer unlock()
	var until time.Time
	if req.Extend {
		until = extendUntil(ttl)
	}
	secrets, err := ungranted(v, req.Names, until)
	if err != nil || len(secrets) == 0 {
		return res, err
	}
	e.Names = nil
	for _, s := range secrets {
		e.Names = append(e.Names, s.Name)
	}
	ask.Names, ask.Queued = e.Names, false
	_ = board.WriteAsk(p.AsksDir(), ask)

	// The window needs the desktop; the phone page needs an enrolled
	// phone. Either will do, and with both, whichever approves first wins.
	var page *phone.Server
	id := requestID()
	if cfg := v.Config(); cfg.Phone != nil && len(cfg.Phones()) > 0 {
		if page, err = phone.StartRequest(*cfg.Phone, id, cfg.Unlock); err != nil {
			fmt.Fprintf(stderr, "broker: phone page: %v\n", err)
			page = nil
		} else {
			defer page.Close()
		}
	}
	var dialog *exec.Cmd
	werr := desktopWindow()
	// Do-not-disturb on the desktop keeps the window away when the phone
	// can ask instead. Without a phone the window shows anyway: hiding
	// it would only run the request out.
	if werr == nil && page != nil && notificationsPaused() {
		werr = errors.New("the desktop's notifications are paused")
		fmt.Fprintln(stderr, "broker: the desktop's notifications are paused, so only the phone is asked")
	}
	if werr == nil {
		if dialog, err = dialogCommand(); err != nil && page == nil {
			return res, err
		}
	} else if page == nil {
		return res, werr
	}
	home, _ := os.UserHomeDir()
	// What broker did not write itself is shown with nothing in it that
	// hides, reorders, or stands in for other text.
	shown := approval.Request{
		For:      req.For,
		Choices:  durationChoices(v.Config().GrantChoices, ttl),
		Deadline: req.Deadline,
		Ancestry: plain.Lines(ancestry),
		Cwd:      plain.Line(cwd),
		Home:     home,
		Command:  plain.Texts(req.Command),
		Zone:     string(v.Config().Zone()),
		Reason:   plain.Cut(plain.Text(req.Reason), maxReason),
	}
	shown.Approve, shown.Device = approveBy(v.Config())
	for _, s := range secrets {
		shown.Secrets = append(shown.Secrets, approval.Secret{Name: s.Name, Description: plain.Line(s.Description), Changed: s.Changed, Expires: s.Expires})
	}
	shown.All = len(secrets) > 1 && len(secrets) == countPrivate(v)
	var remotes []approval.Remote
	var phoneUnlocks <-chan phone.Unlock
	if page != nil {
		remotes, phoneUnlocks = append(remotes, page), page.Unlocks()
	}
	sess, err := approval.Start(dialog, shown, remotes...)
	if err != nil {
		return res, requestErr(err)
	}
	if page != nil {
		go notifyPhones(p, v.Config(), id, len(secrets), req.Deadline, stderr)
		// The app's notification would otherwise sit there until the
		// deadline after the request was answered somewhere else.
		defer clearPhones(p, v.Config(), id)
	}

	defer func() {
		if t := sess.Trouble(); t != "" {
			fmt.Fprintf(stderr, "broker: %s\n", t)
		}
	}()
	priv, via, err := unlockApproved(sess, v, shown.Approve, dialog != nil, phoneUnlocks)
	if err != nil {
		sess.Finish(finishText(err), true)
		return res, requestErr(err)
	}
	ttl = sess.For()
	e.For = shortDuration(ttl)
	kr, err := userKeyring()
	if err != nil {
		sess.Finish("Could not grant: "+err.Error(), true)
		return res, err
	}
	if res.Granted, err = grantSecrets(kr, v, e.Names, priv, ttl); err != nil {
		sess.Finish("Could not grant: "+err.Error(), true)
		return res, err
	}
	sess.Finish("Granted for "+shortDuration(ttl), false)
	e.Via = via
	return res, nil
}

// unlockApproved waits for what approving takes and returns the private
// tier identity, and where it was approved as audit.Entry.Via has it. In the window, with hardware the touch is the approval
// and unlocking starts at once, as it does with a passphrase, whose prompt
// appears in the window; a plain vault unlocks with no human at all, so
// it waits for Approve first. A failed unlock can be retried from the
// window. All along, a phone's key (fromPhone, already checked against
// its recipient) may answer instead; without a window it is the only way.
func unlockApproved(sess *approval.Session, v *vault.Vault, by string, window bool, fromPhone <-chan phone.Unlock) (age.Identity, string, error) {
	type unlocked struct {
		id  age.Identity
		err error
	}
	// local is the unlock running for the window, nil while none is.
	var local chan unlocked
	start := func() {
		ch := make(chan unlocked, 1)
		go func() {
			id, err := v.UnlockPrivate(sess.UI())
			ch <- unlocked{id, err}
		}()
		local = ch
	}
	waitApprove := window && by == "click"
	if window && !waitApprove {
		start()
	}
	for attempt := 0; ; {
		var approved <-chan struct{}
		if waitApprove {
			approved = sess.Approved()
		}
		// A desktop approval counts only while the window is there to show
		// what is approved.
		lost := sess.Lost()
		if !window {
			lost = nil
		}
		select {
		case <-lost:
			window, waitApprove, local = false, false, nil
		case u := <-local:
			select {
			case <-lost:
				window, local = false, nil
				continue
			default:
			}
			local = nil
			if u.err == nil {
				return u.id, "desktop", nil
			}
			if attempt++; attempt == unlockAttempts {
				return nil, "", u.err
			}
			// A mistyped passphrase is simply asked for again, with the
			// error under the field; anything else (an unplugged key)
			// waits for the human to fix it and press Try again.
			if wrongPassphrase(u.err) {
				sess.Status(unlockFailure(u.err), true, false)
				start()
				continue
			}
			sess.Status(unlockFailure(u.err)+" Approve to try again.", true, true)
			waitApprove = true
		case <-approved:
			waitApprove = false
			start()
		case pu := <-fromPhone:
			// The duration the phone showed is the one approved, whatever
			// order its replies arrived in.
			sess.Pick(pu.For)
			id, err := v.UnlockWith(pu.Identity)
			if err == nil {
				return id, "phone " + pu.Phone, nil
			}
			sess.Status("The key on phone "+pu.Phone+" did not unlock the vault: "+err.Error(), true, false)
		case <-sess.Done():
			// A plugin may still be waiting on a touch; the approver exits
			// right after, which ends it.
			return nil, "", sess.Err()
		}
	}
}

// presencePlugins are the age plugins whose unlock itself needs the human
// there: a touch or a fingerprint. Another hardware plugin may unlock with
// nobody present (a TPM without a PIN), so approving starts with a click.
var presencePlugins = map[string]bool{"yubikey": true, "se": true, "fido2-hmac": true}

// approveBy is what approving a request takes for cfg's vault, and the
// plugin that asks for it: a touch or fingerprint when such a plugin is
// tried first, else the passphrase, else a click, for a vault that would
// otherwise unlock with no human at all.
func approveBy(cfg *config.Config) (by, device string) {
	if cfg.Zone() == config.ZonePlain {
		return "click", ""
	}
	for _, u := range cfg.Unlock {
		// A phone's key only answers on the phone, never in the window.
		if u.Zone() != config.ZoneHardware || u.Phone != nil {
			continue
		}
		if !presencePlugins[u.Plugin()] {
			return "click", u.Plugin()
		}
		return "touch", u.Plugin()
	}
	return "passphrase", ""
}

// durationChoices is ttl and the configured durations (grant_choices, or
// config.DefaultGrantChoices), longer ones included: the human may grant
// for longer than the agent asked. Entries that don't parse, or that are
// over maxGrant, are left out rather than failing the request.
func durationChoices(configured []string, ttl time.Duration) []int64 {
	if len(configured) == 0 {
		configured = config.DefaultGrantChoices
	}
	out := []int64{int64(ttl / time.Second)}
	for _, c := range configured {
		d, err := time.ParseDuration(c)
		if err != nil || d < time.Second || d > maxGrant {
			continue
		}
		if s := int64(d / time.Second); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// countPrivate is how many private secrets the vault holds, or -1 when it
// can't be listed.
func countPrivate(v *vault.Vault) int {
	all, err := v.List()
	if err != nil {
		return -1
	}
	n := 0
	for _, s := range all {
		if s.Tier == vault.Private {
			n++
		}
	}
	return n
}

func wrongPassphrase(err error) bool { return strings.Contains(err.Error(), "wrong passphrase") }

// unlockFailure says why unlocking failed, in words for the human at the
// window or the phone page. Plugins report failures as bare strings, which
// reach here wrapped in file paths and plugin names; the agent still gets
// the whole error.
func unlockFailure(err error) string {
	msg := err.Error()
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(msg, s) {
				return true
			}
		}
		return false
	}
	var notFound *plugin.NotFoundError
	switch {
	case wrongPassphrase(err):
		return "Wrong passphrase."
	case errors.As(err, &notFound):
		return "Could not unlock: age-plugin-" + notFound.Name + " is not installed."
	// age-plugin-yubikey's only word for a touch that never registered
	// (too light, or too late) is that decrypting failed.
	case has("Failed to decrypt YubiKey stanza"):
		return "The YubiKey did not feel a touch in time. Hold your finger on it until it stops blinking."
	case has("Could not find YubiKey", "Could not open YubiKey", "to be inserted"):
		return "Could not reach the YubiKey. Check that it is plugged in."
	case has("pcscd is not running"):
		return "Could not reach the YubiKey: pcscd is not running."
	}
	return "Could not unlock: " + plainDetail(msg)
}

// unwrapPrefix and pluginPrefix are what wraps a plugin's own message:
// the vault file it was unwrapping and the plugin's name.
var (
	unwrapPrefix = regexp.MustCompile(`^(unwrap|unlock identity from) (?:[A-Za-z]:)?[^:]+: `)
	pluginPrefix = regexp.MustCompile(`^[\w.-]+ plugin: `)
)

// plainDetail is an unlock error with its paths and plugin names cut, one
// sentence per underlying error.
func plainDetail(msg string) string {
	var parts []string
	for _, line := range strings.Split(msg, "\n") {
		line = unwrapPrefix.ReplaceAllString(strings.TrimSpace(line), "")
		line = pluginPrefix.ReplaceAllString(line, "")
		line = strings.TrimRight(line, ". ")
		if line == "" {
			continue
		}
		if c := line[0]; 'a' <= c && c <= 'z' {
			line = string(c-'a'+'A') + line[1:]
		}
		if !slices.Contains(parts, line) {
			parts = append(parts, line)
		}
	}
	if len(parts) == 0 {
		return "unknown error."
	}
	return strings.Join(parts, ". ") + "."
}

func finishText(err error) string {
	switch {
	case errors.Is(err, approval.ErrDenied):
		return "Denied"
	case errors.Is(err, approval.ErrTimeout):
		return "Timed out"
	case errors.Is(err, approval.ErrClosed):
		return "The request window closed"
	}
	return unlockFailure(err)
}

// requestErr maps a session's end to the agent's error code.
func requestErr(err error) error {
	switch {
	case errors.Is(err, approval.ErrDenied):
		return agenterr.New(agenterr.Denied, "the human denied the request; do not ask again unless they say so")
	case errors.Is(err, approval.ErrTimeout):
		return agenterr.New(agenterr.RequestTimeout, "nobody answered the request window in time")
	case errors.Is(err, approval.ErrClosed):
		return agenterr.New(agenterr.NoGrant, "no request window: %v; nobody denied the request", err)
	}
	return err
}

var errLocked = errors.New("locked by another process")

// lockRequests takes the request lock, waiting until deadline for another
// window to close, and returns its release.
func lockRequests(p paths.Paths, deadline time.Time) (func(), error) {
	if err := paths.MkdirAll(p.Run); err != nil {
		return nil, err
	}
	release, err := lockFile(p.RequestLock(), deadline)
	if errors.Is(err, errLocked) {
		return nil, approval.ErrTimeout
	}
	return release, err
}

// requester checks that pid is a broker process and reads its working
// directory and process chain, so the window shows where the request
// really came from rather than what the request file claims.
func requester(pid int) (cwd string, ancestry []string, err error) {
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	exe, err := procinfo.Exe(pid)
	if err != nil || !sameFile(exe, self) {
		return "", nil, fmt.Errorf("requesting process %d is gone or is not broker", pid)
	}
	cwd, _ = procinfo.Cwd(pid)
	return cwd, audit.Ancestry(pid), nil
}

func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}
