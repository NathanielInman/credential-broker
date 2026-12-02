package keyring

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NathanielInman/credential-broker/internal/keyring/keyringtest"
	"github.com/NathanielInman/credential-broker/internal/paths"
)

// testStore is an isolated kernel keyring with a fresh grant agent beside
// it.
func testStore(t *testing.T) (*Keyring, *kernel, *Client) {
	t.Helper()
	kern := testKeyring(t)
	c, _ := agent(t, time.Minute)
	return &Keyring{kernel: kern, agent: c}, kern, c
}

func TestStoreAddGoesToBoth(t *testing.T) {
	k, kern, c := testStore(t)
	expires, err := k.Add("API_TOKEN", []byte("token-value"), "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := kern.Read("API_TOKEN"); err != nil || string(v) != "token-value" {
		t.Fatalf("kernel Read = %q, %v", v, err)
	}
	g, err := c.Lookup("API_TOKEN")
	if err != nil {
		t.Fatalf("agent Lookup: %v", err)
	}
	if d := g.Expires.Sub(expires); d < 0 || d > time.Second {
		t.Fatalf("agent expires %s, kernel %s", g.Expires, expires)
	}

	live, err := k.Revoke("API_TOKEN")
	if err != nil || !live {
		t.Fatalf("Revoke = %v, %v", live, err)
	}
	if _, err := kern.Read("API_TOKEN"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("kernel Read after revoke: %v", err)
	}
	if _, err := c.Read("API_TOKEN"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("agent Read after revoke: %v", err)
	}
}

// A grant made in another user namespace reaches this one only through
// the agent.
func TestStoreFallsBackToAgent(t *testing.T) {
	k, _, c := testStore(t)
	if _, err := c.Add("FROM_HOST", []byte("host-value"), "", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("LOCAL", []byte("local-value"), "", time.Hour); err != nil {
		t.Fatal(err)
	}
	if v, err := k.Read("FROM_HOST"); err != nil || string(v) != "host-value" {
		t.Fatalf("Read = %q, %v", v, err)
	}
	if g, err := k.Lookup("FROM_HOST"); err != nil || g.Expires.IsZero() {
		t.Fatalf("Lookup = %+v, %v", g, err)
	}
	gs, err := k.List()
	if err != nil || len(gs) != 2 || gs[0].Name != "FROM_HOST" || gs[1].Name != "LOCAL" {
		t.Fatalf("List = %+v, %v", gs, err)
	}
	if _, err := k.Read("NEVER"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("Read of an ungranted name: %v", err)
	}
	if live, err := k.Revoke("FROM_HOST"); err != nil || !live {
		t.Fatalf("Revoke = %v, %v", live, err)
	}
	if _, err := k.Read("FROM_HOST"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("Read after revoke: %v", err)
	}
}

// On the host the kernel keyring has every grant, and what a sandbox put
// in the agent is never read, only revoked.
func TestStoreHostIgnoresAgent(t *testing.T) {
	k, _, c := testStore(t)
	k.host = true
	if _, err := c.Add("PLANTED", []byte("evil"), "v", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Read("PLANTED"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("Read: %v", err)
	}
	if _, err := k.Lookup("PLANTED"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("Lookup: %v", err)
	}
	if gs, err := k.List(); err != nil || len(gs) != 0 {
		t.Fatalf("List = %+v, %v", gs, err)
	}
	if gs, err := k.Held(); err != nil || len(gs) != 1 || gs[0].Name != "PLANTED" {
		t.Fatalf("Held = %+v, %v", gs, err)
	}
	if live, err := k.Revoke("PLANTED"); err != nil || !live {
		t.Fatalf("Revoke = %v, %v", live, err)
	}
}

// An agent that does not answer keeps no kernel grant alive.
func TestStoreRevokeWithDeadAgent(t *testing.T) {
	kern := testKeyring(t)
	sock := filepath.Join(t.TempDir(), "g.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	k := &Keyring{kernel: kern, agent: &Client{Socket: sock}}
	if _, err := kern.Add("API_TOKEN", []byte("v"), "v1", time.Hour); err != nil {
		t.Fatal(err)
	}
	gs, err := k.Held()
	if err == nil || len(gs) != 1 {
		t.Fatalf("Held = %+v, %v; want the kernel's grant and an error", gs, err)
	}
	if live, err := k.Revoke("API_TOKEN"); err == nil || !live {
		t.Fatalf("Revoke = %v, %v; want live and an error", live, err)
	}
	if _, err := kern.Read("API_TOKEN"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("kernel kept the grant: %v", err)
	}
}

func TestServiceArgs(t *testing.T) {
	for _, k := range serviceEnv {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("GITHUB_TOKEN", "secret")
	got := strings.Join(serviceArgs([]string{"/usr/bin/broker", "grantd"}), " ")
	if want := "--user --quiet --collect --setenv=XDG_RUNTIME_DIR=/run/user/1000 -- /usr/bin/broker grantd"; got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestStoreExpiresInBoth(t *testing.T) {
	k, _, _ := testStore(t)
	if _, err := k.Add("SHORT", []byte("v"), "", time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := k.Read("SHORT"); !noGrant(err) {
		t.Fatalf("Read after expiry: %v", err)
	}
}

// A sandbox with no agent to reach still grants in its own keyring.
func TestStoreSandboxWithoutAgent(t *testing.T) {
	kern := testKeyring(t)
	k := &Keyring{kernel: kern, agent: &Client{Socket: filepath.Join(t.TempDir(), "none.sock")}}
	if _, err := k.Add("API_TOKEN", []byte("token-value"), "", time.Hour); err != nil {
		t.Fatal(err)
	}
	if v, err := k.Read("API_TOKEN"); err != nil || string(v) != "token-value" {
		t.Fatalf("Read = %q, %v", v, err)
	}
}

// Outside a sandbox an agent that will not start fails the grant, and the
// kernel keeps nothing a sandbox could not see.
func TestStoreAgentFailureUndoesGrant(t *testing.T) {
	kern := testKeyring(t)
	k := &Keyring{kernel: kern, agent: &Client{
		Socket: filepath.Join(t.TempDir(), "none.sock"),
		Start:  func() error { return errors.New("no agent today") },
	}}
	if _, err := k.Add("API_TOKEN", []byte("token-value"), "", time.Hour); err == nil {
		t.Fatal("Add succeeded without an agent")
	}
	if _, err := kern.Read("API_TOKEN"); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("kernel kept the grant: %v", err)
	}
}

// Where keyctl is blocked the agent alone holds grants.
func TestStoreAgentOnly(t *testing.T) {
	c, _ := agent(t, time.Minute)
	k := &Keyring{agent: c}
	if _, err := k.Add("API_TOKEN", []byte("token-value"), "", time.Hour); err != nil {
		t.Fatal(err)
	}
	if v, err := k.Read("API_TOKEN"); err != nil || string(v) != "token-value" {
		t.Fatalf("Read = %q, %v", v, err)
	}
}

func TestSandboxed(t *testing.T) {
	keyringtest.Require(t)
	if !sandboxed() {
		t.Fatal("tests run in their own user namespace but sandboxed() is false")
	}
}

func TestNamespace(t *testing.T) {
	t.Setenv("BROKER_HOME", "")
	p, err := paths.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if ns := namespace(p); ns != "" {
		t.Fatalf("default vault namespace %q, want none", ns)
	}
	t.Setenv("BROKER_HOME", "/tmp/broker-a")
	a, _ := paths.Resolve()
	t.Setenv("BROKER_HOME", "/tmp/broker-b")
	b, _ := paths.Resolve()
	if namespace(a) == "" || namespace(a) == namespace(b) {
		t.Fatalf("BROKER_HOME namespaces %q and %q, want two different ones", namespace(a), namespace(b))
	}
}
