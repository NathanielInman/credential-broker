package board

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/NathanielInman/credential-broker/internal/paths"
)

// Ask is a request open right now: the approver writes one while its
// window is up (or waiting behind another), and removes it when the
// request ends. It holds what the window shows and nothing else.
type Ask struct {
	Names    []string  `json:"names"`
	For      string    `json:"for"`
	Reason   string    `json:"reason,omitempty"`
	Cwd      string    `json:"cwd,omitempty"`
	Ancestry []string  `json:"ancestry,omitempty"`
	Cmd      string    `json:"cmd,omitempty"`
	Opened   time.Time `json:"opened"`
	Deadline time.Time `json:"deadline"`
	// Queued means another request's window is up and this one waits.
	Queued bool `json:"queued,omitempty"`
	// Extend marks a request to extend grants that end too soon.
	Extend bool `json:"extend,omitempty"`
	PID    int  `json:"pid"`
}

// AskFile is where the approver with pid keeps its open request.
func AskFile(dir string, pid int) string {
	return filepath.Join(dir, strconv.Itoa(pid)+".json")
}

// WriteAsk records a as open, replacing what was there for its pid.
func WriteAsk(dir string, a Ask) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	root, sub, err := openRun(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(sub, paths.DirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	name := filepath.Join(sub, strconv.Itoa(a.PID)+".json")
	tmp := filepath.Join(sub, "."+strconv.Itoa(a.PID)+".tmp")
	if err := root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, paths.FileMode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// openRun opens the runtime directory dir sits in, and returns dir's name
// in it. A sandbox may share the runtime directory, so nothing in it can be
// trusted to be what it was: going through the root, no link put in dir's
// place leads a write or a removal anywhere else.
func openRun(dir string) (*os.Root, string, error) {
	run, sub := filepath.Split(dir)
	if err := paths.MkdirAll(run); err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(run)
	return root, sub, err
}

// askName is the name of a request's file.
var askName = regexp.MustCompile(`^[0-9]+\.json$`)

// maxAsk bounds a request's file.
const maxAsk = 1 << 20

// RemoveAsk forgets pid's request.
func RemoveAsk(dir string, pid int) {
	root, sub, err := openRun(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(filepath.Join(sub, strconv.Itoa(pid)+".json"))
}

// ReadAsks returns the open requests, oldest first. A file whose request
// is long past its deadline, or whose approver is gone, was left behind by
// a killed approver: it is removed and skipped. Anything else there is left
// alone.
func ReadAsks(dir string, now time.Time, alive func(pid int) bool) []Ask {
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil
	}
	defer root.Close()
	d, err := root.Open(filepath.Base(dir))
	if err != nil {
		return nil
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return nil
	}
	var out []Ask
	for _, e := range entries {
		if !askName.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		file := filepath.Join(filepath.Base(dir), e.Name())
		a, ok := readAsk(root, file)
		if !ok {
			continue
		}
		if now.After(a.Deadline.Add(30*time.Second)) || (alive != nil && !alive(a.PID)) {
			_ = root.Remove(file)
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Opened.Before(out[j].Opened) })
	return out
}

func readAsk(root *os.Root, file string) (Ask, bool) {
	var a Ask
	f, err := root.Open(file)
	if err != nil {
		return a, false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return a, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxAsk))
	if err != nil || json.Unmarshal(b, &a) != nil || a.PID == 0 {
		return a, false
	}
	return a, true
}

// Dismissed is the set of missed requests (by their log timestamp) the
// human waved away, kept in the runtime directory so it ends with the
// session.
type Dismissed map[string]bool

func LoadDismissed(file string) Dismissed {
	d := Dismissed{}
	b, err := os.ReadFile(file)
	if err != nil {
		return d
	}
	var list []string
	if json.Unmarshal(b, &list) == nil {
		for _, k := range list {
			d[k] = true
		}
	}
	return d
}

// Dismiss adds keys to the file at file, keeping it to the newest 500.
func Dismiss(file string, keys ...string) error {
	d := LoadDismissed(file)
	for _, k := range keys {
		d[k] = true
	}
	list := make([]string, 0, len(d))
	for k := range d {
		list = append(list, k)
	}
	sort.Strings(list)
	if len(list) > 500 {
		list = list[len(list)-500:]
	}
	b, _ := json.Marshal(list)
	if err := paths.MkdirAll(filepath.Dir(file)); err != nil {
		return err
	}
	return paths.WriteFile(file, b)
}

// Locked is what the screen lock revoked, so the lamp can say so until
// the next grant.
type Locked struct {
	At    time.Time `json:"at"`
	Names []string  `json:"names"`
}

func LoadLocked(file string) (Locked, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return Locked{}, false
	}
	var l Locked
	if json.Unmarshal(b, &l) != nil {
		return Locked{}, false
	}
	return l, true
}

func SaveLocked(file string, l Locked) error {
	if err := paths.MkdirAll(filepath.Dir(file)); err != nil {
		return err
	}
	b, _ := json.Marshal(l)
	return paths.WriteFile(file, b)
}

func ClearLocked(file string) {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
}
