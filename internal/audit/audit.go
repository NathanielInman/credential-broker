// Package audit appends one JSON line per broker action to the audit log,
// recording which process tree asked. It never sees secret values: an
// Entry has no field that could hold one.
package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lamproom/credential-broker/internal/paths"
	"github.com/Lamproom/credential-broker/internal/procinfo"
)

type Action string

const (
	Init    Action = "init"
	Set     Action = "set"
	Rm      Action = "rm"
	Grant   Action = "grant"
	Revoke  Action = "revoke"
	Get     Action = "get"
	Exec    Action = "exec"
	Import  Action = "import"
	Backup  Action = "backup"
	Restore Action = "restore"
	Request Action = "request"
	// PhoneEnroll and PhoneRm add and remove a phone's unlock, and PhoneFCM
	// sets the Firebase project the app's notifications go through.
	PhoneEnroll Action = "phone-enroll"
	PhoneRm     Action = "phone-rm"
	PhoneFCM    Action = "phone-fcm"
	// ForgetCopy drops copies exec --copy-to recorded, once they are gone.
	ForgetCopy Action = "forget-copy"
	// Exit follows an exec whose child started: the child's status and how
	// long it ran, under the same pid. An exec with no exit had broker
	// killed before its child finished, or is still running.
	Exit Action = "exit"
)

// Entry is one line of the log.
type Entry struct {
	TS     time.Time `json:"ts"`
	Action Action    `json:"action"`
	Names  []string  `json:"names,omitempty"`
	// Tier is the names' tier, "mixed" when they span both, or empty when
	// none of them is known.
	Tier string `json:"tier,omitempty"`
	// For is a grant's duration.
	For string `json:"for,omitempty"`
	OK  bool   `json:"ok"`
	// Error is the agenterr code of a failure.
	Error string `json:"error,omitempty"`
	Cwd   string `json:"cwd"`
	// Cmd is exec's child argv[0], never its arguments.
	Cmd string `json:"cmd,omitempty"`
	// Status is an exit's child status as a shell reports it: its exit
	// code, or 128+N when signal N killed it. Absent when it never ran.
	Status *int `json:"status,omitempty"`
	// Took is how long an exit's child ran.
	Took string `json:"took,omitempty"`
	// Reason is the agent's stated reason for a request.
	Reason string `json:"reason,omitempty"`
	// CopyTo is where an exec's command copies its secrets (exec
	// --copy-to), or the copy a forget-copy drops. A record only: broker
	// does not make the copy.
	CopyTo []string `json:"copy_to,omitempty"`
	// Via is where an approved request was approved: "desktop" for the
	// request window, or "phone NAME" for an enrolled phone.
	Via      string   `json:"via,omitempty"`
	PID      int      `json:"pid"`
	Ancestry []string `json:"ancestry"`
}

// lockWait bounds how long Append waits for another process to finish its
// line. A stuck holder (a stopped broker, say) must not stall every other
// command, and an O_APPEND write of one buffer does not interleave on local
// filesystems anyway; the lock covers the ones where it might.
const lockWait = time.Second

// Bounds on what one entry takes from the command line and the processes
// that asked, well past anything real, so no line comes near maxLine.
const (
	maxNames    = 512
	maxName     = 128
	maxCmd      = 1024
	maxReason   = 4096
	maxPath     = 4096
	maxCopies   = 64
	maxAncestry = 128
)

// maxLine bounds a line read back. Longer ones are skipped as malformed.
const maxLine = 4 << 20

// bound cuts e's fields to the bounds above.
func (e *Entry) bound() {
	list := func(ss []string, n int) []string {
		if len(ss) > n {
			ss = append(slices.Clone(ss[:n]), "…")
		}
		for i, s := range ss {
			if len(s) > maxName {
				ss = slices.Clone(ss)
				ss[i] = cut(s, maxName)
			}
		}
		return ss
	}
	e.Names, e.Ancestry = list(e.Names, maxNames), list(e.Ancestry, maxAncestry)
	if len(e.CopyTo) > maxCopies {
		e.CopyTo = append(slices.Clone(e.CopyTo[:maxCopies]), "…")
	}
	for i, d := range e.CopyTo {
		if len(d) > maxPath {
			e.CopyTo = slices.Clone(e.CopyTo)
			e.CopyTo[i] = cut(d, maxPath)
		}
	}
	e.Cmd, e.Reason, e.Cwd = cut(e.Cmd, maxCmd), cut(e.Reason, maxReason), cut(e.Cwd, maxPath)
}

// cut is s cut to at most max bytes, at a character boundary.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max] + "…"
}

// Append writes e as one line to file, creating it and its directory as
// needed. It fills in TS, Cwd, PID, and Ancestry when they are unset. The
// line goes out in a single O_APPEND write under an exclusive flock, so
// concurrent brokers never interleave lines.
func Append(file string, e Entry) error {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	if e.Cwd == "" {
		e.Cwd, _ = os.Getwd()
	}
	if e.PID == 0 {
		e.PID = os.Getpid()
	}
	if e.Ancestry == nil {
		e.Ancestry = Ancestry(e.PID)
	}
	e.bound()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil { // Encode adds the newline
		return err
	}

	if err := paths.MkdirAll(filepath.Dir(file)); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_RDWR|os.O_APPEND|os.O_CREATE, paths.FileMode)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Mode().Perm() != paths.FileMode {
		if err := f.Chmod(paths.FileMode); err != nil {
			return err
		}
	}
	// Closing f releases the lock.
	lock(f)
	line := buf.Bytes()
	// A line cut short (a full disk) must not swallow this one too.
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		return err
	}
	return f.Close()
}

// Line is an entry read back from the log, with its raw JSON.
type Line struct {
	Entry
	Raw []byte
}

// Read returns the entries in file, oldest first, for which keep returns
// true (all of them when keep is nil), and the number of lines it skipped
// as malformed (a line cut short by a full disk, say). A missing file is
// an empty log.
func Read(file string, keep func(Entry) bool) ([]Line, int, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	return read(f, nil, keep)
}

// read is Read on r. With match set, lines without it are passed over
// undecoded, which is what keeps Copies quick on a long log.
func read(r io.Reader, match []byte, keep func(Entry) bool) ([]Line, int, error) {
	var out []Line
	var bad int
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, long, err := readLine(br)
		if err != nil && err != io.EOF {
			return out, bad, err
		}
		raw = bytes.TrimSpace(raw)
		switch {
		case long:
			bad++
		case len(raw) == 0, match != nil && !bytes.Contains(raw, match):
		default:
			var e Entry
			if json.Unmarshal(raw, &e) != nil || e.Action == "" {
				bad++
			} else if keep == nil || keep(e) {
				out = append(out, Line{Entry: e, Raw: raw})
			}
		}
		if err == io.EOF {
			return out, bad, nil
		}
	}
}

// Copy is a place a secret was copied to, as exec --copy-to recorded it.
type Copy struct {
	Dest string    `json:"dest"`
	At   time.Time `json:"at"`
}

// Copies returns, for each secret name, the copies recorded in file: the
// destinations of every exec --copy-to that handed it out (ok), one per
// destination with the latest time, less those a later forget-copy
// dropped. Each name's copies are sorted by destination. A failed command
// still counts, since broker cannot tell whether its copy landed.
func Copies(file string) (map[string][]Copy, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]Copy{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	lines, _, err := read(f, []byte(`"copy_to":`), func(e Entry) bool {
		return e.OK && (e.Action == Exec || e.Action == ForgetCopy)
	})
	if err != nil {
		return nil, err
	}
	at := map[string]map[string]time.Time{}
	for _, l := range lines {
		for _, name := range l.Names {
			for _, dest := range l.CopyTo {
				switch {
				case l.Action == ForgetCopy:
					delete(at[name], dest)
				case at[name] == nil:
					at[name] = map[string]time.Time{dest: l.TS}
				case l.TS.After(at[name][dest]):
					at[name][dest] = l.TS
				}
			}
		}
	}
	out := map[string][]Copy{}
	for name, dests := range at {
		for dest, ts := range dests {
			out[name] = append(out[name], Copy{Dest: dest, At: ts})
		}
		slices.SortFunc(out[name], func(a, b Copy) int { return strings.Compare(a.Dest, b.Dest) })
	}
	return out, nil
}

// readLine reads one line into memory of its own. One over maxLine is read
// past, and reported as long.
func readLine(br *bufio.Reader) (line []byte, long bool, err error) {
	for {
		part, err := br.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			long, line = true, nil
		}
		if !long {
			line = append(line, part...)
		}
		if err != bufio.ErrBufferFull {
			return line, long, err
		}
	}
}

// Ancestry returns the command names of pid and each of its ancestors up
// to pid 1: ["broker","bash","claude",...]. See procinfo.Ancestry.
func Ancestry(pid int) []string { return procinfo.Ancestry(pid) }
