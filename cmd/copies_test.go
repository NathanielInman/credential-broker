package cmd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lamproom/credential-broker/internal/audit"
)

// copiesOf returns each secret's recorded copy destinations, as ls --json
// lists them.
func copiesOf(t *testing.T) map[string][]string {
	t.Helper()
	out, stderr := mustRun(t, "ls", "--json")
	if stderr != "" {
		t.Fatalf("ls stderr %q", stderr)
	}
	var entries []struct {
		Name   string       `json:"name"`
		Copies []audit.Copy `json:"copies"`
	}
	if err := json.Unmarshal([]byte(out), &entries); err != nil {
		t.Fatalf("ls --json %q: %v", out, err)
	}
	got := map[string][]string{}
	for _, e := range entries {
		for _, cp := range e.Copies {
			if time.Since(cp.At) > time.Minute {
				t.Errorf("%s copy at %s: %v", e.Name, cp.Dest, cp.At)
			}
			got[e.Name] = append(got[e.Name], cp.Dest)
		}
	}
	return got
}

func TestExecCopyTo(t *testing.T) {
	home := initVault(t)
	for name, value := range map[string]string{"CF_TOKEN": "token-value-1", "CF_ACCOUNT": "account-value-2"} {
		if _, stderr, code := runStdin(t, value, "set", name, "--stdin", "--public"); code != 0 {
			t.Fatal(stderr)
		}
	}
	mustRun(t, "exec", "--copy-to", "rime:/s.env", "--copy-to", "hoarfrost:/s.env", "--reason", "seed the peers",
		"CF_TOKEN", "CF_ACCOUNT", "--", "sh", "-c", "exit 0")
	// A failed command still counts: broker cannot tell whether it copied.
	if _, _, code := runStdin(t, "", "exec", "--copy-to", "rime:/s.env", "CF_TOKEN", "--", "sh", "-c", "exit 3"); code != 3 {
		t.Fatalf("exec exit %d, want 3", code)
	}
	// One that never handed out its secrets does not.
	if _, stderr, _ := runStdin(t, "", "exec", "--copy-to", "elsewhere:/x", "CF_TOKEN", "NOPE", "--", "true"); errorCode(t, stderr) != "unknown_secret" {
		t.Fatalf("exec unknown: %s", stderr)
	}
	if _, stderr, _ := runStdin(t, "", "exec", "--copy-to", " ", "CF_TOKEN", "--", "true"); errorCode(t, stderr) != "usage" {
		t.Fatalf("exec --copy-to blank: %s", stderr)
	}

	want := map[string][]string{
		"CF_ACCOUNT": {"hoarfrost:/s.env", "rime:/s.env"},
		"CF_TOKEN":   {"hoarfrost:/s.env", "rime:/s.env"},
	}
	if got := copiesOf(t); !mapsEqual(got, want) {
		t.Fatalf("copies %v, want %v", got, want)
	}
	if out, _ := mustRun(t, "ls"); !strings.Contains(out, "COPIED TO") || !strings.Contains(out, "rime:/s.env") {
		t.Errorf("ls:\n%s", out)
	}

	// The destination is a field of the exec's line, not of its exit.
	var execs int
	for _, e := range auditLog(t, "--name", "CF_TOKEN") {
		switch e.Action {
		case audit.Exec:
			if e.OK && len(e.CopyTo) == 0 {
				t.Errorf("exec without copy_to: %+v", e)
			}
			execs++
		case audit.Exit:
			if len(e.CopyTo) > 0 || e.Reason != "" {
				t.Errorf("exit with copy_to or reason: %+v", e)
			}
		}
	}
	if execs != 3 {
		t.Errorf("%d exec lines, want 3", execs)
	}
	if out, _ := mustRun(t, "log", "--name", "CF_ACCOUNT"); !strings.Contains(out, "sh copy to rime:/s.env, hoarfrost:/s.env") {
		t.Errorf("log table:\n%s", out)
	}

	// Changing a value names its copies.
	out, _, code := runStdin(t, "token-value-3", "set", "CF_TOKEN", "--stdin")
	if code != 0 || !strings.Contains(out, "CF_TOKEN was also copied to rime:/s.env on "+time.Now().Format(time.DateOnly)+"; update it there") ||
		!strings.Contains(out, "CF_TOKEN was also copied to hoarfrost:/s.env") || strings.Contains(out, "CF_ACCOUNT") {
		t.Errorf("set exit %d:\n%s", code, out)
	}
	env := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(env, []byte("CF_ACCOUNT=account-value-4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := mustRun(t, "import", env, "--overwrite"); !strings.Contains(out, "CF_ACCOUNT was also copied to rime:/s.env") {
		t.Errorf("import:\n%s", out)
	}

	// Forgetting a copy is the human's.
	if _, stderr, code := runStdin(t, "", "forget-copy", "hoarfrost:/s.env"); errorCode(t, stderr) != "needs_human" || code != 75 {
		t.Fatalf("forget-copy without TTY: exit %d %s", code, stderr)
	}
	requireTTY = func(io.Reader, string) error { return nil }
	t.Cleanup(func() { requireTTY = defaultRequireTTY })
	if out, _ := mustRun(t, "forget-copy", "hoarfrost:/s.env", "CF_TOKEN"); out != "forgot the copy at hoarfrost:/s.env of CF_TOKEN\n" {
		t.Errorf("forget-copy: %q", out)
	}
	want["CF_TOKEN"] = []string{"rime:/s.env"}
	if got := copiesOf(t); !mapsEqual(got, want) {
		t.Fatalf("copies %v, want %v", got, want)
	}
	mustRun(t, "forget-copy", "hoarfrost:/s.env")
	if _, stderr, _ := runStdin(t, "", "forget-copy", "hoarfrost:/s.env"); errorCode(t, stderr) != "usage" {
		t.Errorf("forget-copy of nothing: %s", stderr)
	}
	want["CF_ACCOUNT"] = []string{"rime:/s.env"}
	if got := copiesOf(t); !mapsEqual(got, want) {
		t.Fatalf("copies %v, want %v", got, want)
	}
	assertNoValues(t, home, "token-value-1", "account-value-2", "token-value-3", "account-value-4")
}

func mapsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}
