package keyring

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/NathanielInman/credential-broker/internal/paths"
)

// Keyring is where Linux grants live: the kernel user keyring first, and
// the grant agent beside it. User keyrings are per user namespace, so a
// sandbox (bubblewrap, flatpak) sees an empty one; the agent's socket in
// broker's runtime directory reaches across, wherever the sandbox binds
// that directory. Every grant goes to both, with the same duration.
type Keyring struct {
	// kernel is nil where keyctl is unavailable (seccomp).
	kernel *kernel
	agent  *Client
	// host is set outside a sandbox, where every grant a human made is in
	// the kernel keyring. Grants there are read from it alone: a sandbox
	// can reach the agent's socket, and what it put there must never end
	// up in the environment of something run on the host.
	host bool
}

// agentReadable reports whether grants may be read from the agent.
func (k *Keyring) agentReadable() bool { return k.kernel == nil || !k.host }

// User returns the kernel user keyring together with this user's grant
// agent. It fails only when neither can be used.
func User() (*Keyring, error) {
	p, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	k := &Keyring{agent: &Client{Socket: p.GrantSocket(), Start: StartAgent}}
	// An agent started inside a sandbox dies with it and leaves the host
	// none the wiser, so a sandbox only uses one already running.
	if sandboxed() {
		k.agent.Start = nil
	}
	kern, err := openKernel(namespace(p))
	if err != nil {
		if k.agent.Start != nil {
			return nil, err
		}
		kern = nil
	}
	k.kernel = kern
	k.host = !sandboxed()
	return k, nil
}

// namespace names a vault's grants in the kernel keyring, which every
// vault of the uid shares: nothing for the default vault, so its grant
// names never change, and a hash of the data directory for one under
// BROKER_HOME (a test vault, say), so it never sees or revokes the
// default vault's grants. The grant agent needs none: its socket is in
// the vault's own runtime directory.
func namespace(p paths.Paths) string {
	if os.Getenv("BROKER_HOME") == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(p.Data))
	return hex.EncodeToString(sum[:6])
}

// sandboxed reports whether this process runs in a user namespace other
// than the initial one, whose uid_map covers every uid from 0. Tests
// replace it.
var sandboxed = func() bool {
	b, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return false
	}
	return strings.Join(strings.Fields(string(b)), " ") != "0 0 4294967295"
}

// noGrant reports an error that means no live grant.
func noGrant(err error) bool {
	return errors.Is(err, ErrNotGranted) || errors.Is(err, ErrExpired)
}

// Add grants name for ttl in the kernel keyring and the agent, remembering
// version (the vault's Version of the value), and returns when the
// kernel's grant expires. If the agent cannot take it, the kernel
// grant is revoked again, so sandboxes never miss a grant the host sees.
// A sandbox with no agent to reach grants in its own keyring only.
func (k *Keyring) Add(name string, value []byte, version string, ttl time.Duration) (time.Time, error) {
	if k.kernel == nil {
		return k.agent.Add(name, value, version, ttl)
	}
	expires, err := k.kernel.Add(name, value, version, ttl)
	if err != nil {
		return time.Time{}, err
	}
	if _, err := k.agent.Add(name, value, version, ttl); err != nil {
		if k.agent.Start == nil && errors.Is(err, errNoAgent) {
			return expires, nil
		}
		_, _ = k.kernel.Revoke(name)
		return time.Time{}, err
	}
	return expires, nil
}

// Read returns name's granted value, ErrNotGranted, or ErrExpired.
func (k *Keyring) Read(name string) ([]byte, error) {
	var kerr error = ErrNotGranted
	if k.kernel != nil {
		v, err := k.kernel.Read(name)
		if !noGrant(err) || !k.agentReadable() {
			return v, err
		}
		kerr = err
	}
	v, err := k.agent.Read(name)
	if errors.Is(err, ErrNotGranted) {
		return nil, kerr
	}
	return v, err
}

// Lookup returns name's live grant, ErrNotGranted, or ErrExpired.
func (k *Keyring) Lookup(name string) (Grant, error) {
	var kerr error = ErrNotGranted
	if k.kernel != nil {
		g, err := k.kernel.Lookup(name)
		if !noGrant(err) || !k.agentReadable() {
			return g, err
		}
		kerr = err
	}
	g, err := k.agent.Lookup(name)
	if errors.Is(err, ErrNotGranted) {
		return Grant{}, kerr
	}
	return g, err
}

// List returns every live grant this process can use, sorted by name, with
// the kernel's expiry where both stores hold one.
func (k *Keyring) List() ([]Grant, error) { return k.list(k.agentReadable()) }

// Held returns every live grant in either store, usable here or not, for
// revoking. A store that fails does not hide the other's grants: they come
// back along with the error.
func (k *Keyring) Held() ([]Grant, error) { return k.list(true) }

func (k *Keyring) list(fromAgent bool) ([]Grant, error) {
	var errs []error
	byName := map[string]Grant{}
	if k.kernel != nil {
		gs, err := k.kernel.List()
		errs = append(errs, err)
		for _, g := range gs {
			byName[g.Name] = g
		}
	}
	if fromAgent {
		gs, err := k.agent.List()
		errs = append(errs, err)
		for _, g := range gs {
			if _, ok := byName[g.Name]; !ok {
				byName[g.Name] = g
			}
		}
	}
	out := make([]Grant, 0, len(byName))
	for _, g := range byName {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, errors.Join(errs...)
}

// Revoke drops name's grant from both stores, even when one of them fails,
// and reports whether either held a live one.
func (k *Keyring) Revoke(name string) (bool, error) {
	var live bool
	var kerr error
	if k.kernel != nil {
		live, kerr = k.kernel.Revoke(name)
	}
	l, aerr := k.agent.Revoke(name)
	if err := errors.Join(kerr, aerr); err != nil {
		return live || l, fmt.Errorf("revoke %s: %w", name, err)
	}
	return live || l, nil
}
