package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAppendRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "log.jsonl")
	if err := Append(file, Entry{Action: Get, Names: []string{"API_TOKEN"}, Tier: "private", OK: true}); err != nil {
		t.Fatal(err)
	}
	if err := Append(file, Entry{Action: Exec, Names: []string{"X"}, Error: "no_grant", Cmd: "curl"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700} {
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", name, fi.Mode().Perm(), want)
		}
	}

	lines, bad, err := Read(file, nil)
	if err != nil || bad != 0 || len(lines) != 2 {
		t.Fatalf("Read = %d lines, %d bad, %v", len(lines), bad, err)
	}
	e := lines[0].Entry
	cwd, _ := os.Getwd()
	if e.Action != Get || !e.OK || e.Tier != "private" || e.PID != os.Getpid() || e.Cwd != cwd ||
		time.Since(e.TS) > time.Minute || e.TS.Location() != time.UTC {
		t.Errorf("entry = %+v", e)
	}
	if e := lines[1].Entry; e.OK || e.Error != "no_grant" || e.Cmd != "curl" {
		t.Errorf("entry = %+v", e)
	}
	// Raw is the line as written, for log --json.
	var raw map[string]any
	if err := json.Unmarshal(lines[1].Raw, &raw); err != nil || raw["error"] != "no_grant" {
		t.Errorf("raw %s: %v", lines[1].Raw, err)
	}
	// Optional fields stay out of the line when empty.
	if _, ok := raw["for"]; ok {
		t.Errorf("raw has empty for: %s", lines[1].Raw)
	}

	only, _, _ := Read(file, func(e Entry) bool { return e.Action == Exec })
	if len(only) != 1 || only[0].Action != Exec {
		t.Errorf("filtered = %+v", only)
	}
}

func TestReadMissingAndMalformed(t *testing.T) {
	lines, bad, err := Read(filepath.Join(t.TempDir(), "nope"), nil)
	if lines != nil || bad != 0 || err != nil {
		t.Fatalf("missing file: %v %d %v", lines, bad, err)
	}
	in := `{"action":"get","ok":true}` + "\n\n" + `{"action":"se` + "\n" + `{"ok":true}` + "\n" + `{"action":"rm"}`
	lines, bad, err = read(strings.NewReader(in), nil, nil)
	if err != nil || bad != 2 || len(lines) != 2 || lines[1].Action != Rm {
		t.Fatalf("read = %+v, %d bad, %v", lines, bad, err)
	}
}

func TestAppendTightensMode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log.jsonl")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Append(file, Entry{Action: Rm, OK: true}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(file); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
}

const envAppender = "AUDIT_TEST_APPENDER"

// TestConcurrentAppend appends long lines from several processes at once,
// each with several goroutines, and checks that every line comes back
// whole.
func TestConcurrentAppend(t *testing.T) {
	const procs, goroutines, perGoroutine = 6, 4, 25
	if file := os.Getenv(envAppender); file != "" {
		appendMany(t, file, goroutines, perGoroutine)
		return
	}
	file := filepath.Join(t.TempDir(), "log.jsonl")
	var cmds []*exec.Cmd
	for i := 0; i < procs; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestConcurrentAppend$")
		c.Env = append(os.Environ(), envAppender+"="+file)
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if t.Failed() {
				t.Log(out.String())
			}
		})
		cmds = append(cmds, c)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("appender: %v", err)
		}
	}

	lines, bad, err := Read(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := procs * goroutines * perGoroutine; bad != 0 || len(lines) != want {
		t.Fatalf("%d lines, %d malformed, want %d whole", len(lines), bad, want)
	}
	for _, l := range lines {
		if len(l.Names) != 400 {
			t.Fatalf("line has %d names, want 400", len(l.Names))
		}
	}
}

func appendMany(t *testing.T, file string, goroutines, n int) {
	// Lines several pages long, so a torn write would show.
	names := make([]string, 400)
	for i := range names {
		names[i] = fmt.Sprintf("NAME_%03d_%s", i, strings.Repeat("X", 20))
	}
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				if err := Append(file, Entry{Action: Exec, Names: names, OK: true}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestAncestry(t *testing.T) {
	if chain := Ancestry(os.Getpid()); len(chain) < 2 {
		t.Fatalf("ancestry %q", chain)
	}
}

// No entry, however wild, makes a line too long to read back, and a line
// that is (written by hand, say) does not hide the rest of the log.
func TestHugeEntries(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log.jsonl")
	huge := strings.Repeat("\x01", 2<<20)
	names := make([]string, 1000)
	for i := range names {
		names[i] = huge[:100000]
	}
	if err := Append(file, Entry{Action: Exec, Names: names, Cmd: huge, Reason: huge, Cwd: huge, Ancestry: names}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "{\"action\":\"exec\",\"cmd\":%q}\n", strings.Repeat("x", maxLine))
	f.Close()
	if err := Append(file, Entry{Action: Get, Names: []string{"AFTER"}}); err != nil {
		t.Fatal(err)
	}
	lines, bad, err := Read(file, nil)
	if err != nil || bad != 1 || len(lines) != 2 || lines[1].Names[0] != "AFTER" {
		t.Fatalf("Read = %d lines, %d bad, %v", len(lines), bad, err)
	}
	e := lines[0].Entry
	if len(e.Names) != maxNames+1 || len(e.Names[0]) > maxName+3 || len(e.Cmd) > maxCmd+3 || len(lines[0].Raw) > maxLine {
		t.Fatalf("%d names of %d bytes, cmd %d, line %d", len(e.Names), len(e.Names[0]), len(e.Cmd), len(lines[0].Raw))
	}
	if len(names[0]) != 100000 {
		t.Fatal("Append changed the caller's names")
	}
	if got := cut("日本語", 4); got != "日…" {
		t.Fatalf("cut = %q", got)
	}
}

func TestCopies(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log.jsonl")
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC) }
	for _, e := range []Entry{
		{TS: day(1), Action: Exec, Names: []string{"A", "B"}, OK: true, CopyTo: []string{"rime:/a.env"}},
		{TS: day(2), Action: Exec, Names: []string{"A"}, OK: true, CopyTo: []string{"rime:/a.env", "hoarfrost:/a.env"}},
		// Refused execs handed nothing out; exit lines carry no copy_to.
		{TS: day(3), Action: Exec, Names: []string{"C"}, Error: "no_grant", CopyTo: []string{"rime:/c.env"}},
		{TS: day(3), Action: Exec, Names: []string{"C"}, OK: true},
		{TS: day(4), Action: ForgetCopy, Names: []string{"B"}, OK: true, CopyTo: []string{"rime:/a.env"}},
		{TS: day(5), Action: Exec, Names: []string{"D"}, OK: true, CopyTo: []string{"rime:/d.env"}},
		{TS: day(6), Action: ForgetCopy, Names: []string{"D"}, OK: true, CopyTo: []string{"rime:/d.env"}},
		{TS: day(7), Action: Exec, Names: []string{"D"}, OK: true, CopyTo: []string{"rime:/d.env"}},
	} {
		if err := Append(file, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Copies(file)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Copy{
		"A": {{"hoarfrost:/a.env", day(2)}, {"rime:/a.env", day(2)}},
		"D": {{"rime:/d.env", day(7)}},
	}
	if len(got) != len(want) {
		t.Fatalf("Copies = %+v, want %+v", got, want)
	}
	for name, w := range want {
		if !slices.EqualFunc(got[name], w, func(a, b Copy) bool { return a.Dest == b.Dest && a.At.Equal(b.At) }) {
			t.Errorf("%s: %+v, want %+v", name, got[name], w)
		}
	}
	if got, err := Copies(filepath.Join(t.TempDir(), "nope")); err != nil || len(got) != 0 {
		t.Errorf("missing log: %v %v", got, err)
	}
}
