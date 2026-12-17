package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Lamproom/credential-broker/internal/agenterr"
	"github.com/Lamproom/credential-broker/internal/audit"
	"github.com/Lamproom/credential-broker/internal/vault"
)

func newSetCmd() *cobra.Command {
	var public, private, fromStdin bool
	var desc string
	c := &cobra.Command{
		Use:     "set NAME",
		Short:   "Store a secret from a hidden prompt or stdin",
		GroupID: groupHuman,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, args []string) (err error) {
			name := args[0]
			e := audit.Entry{Action: audit.Set, Names: []string{name}}
			defer func() { record(c, e, err) }()
			if public && private {
				return agenterr.New(agenterr.Usage, "--public and --private are exclusive")
			}
			if err := vault.ValidateName(name); err != nil {
				return err
			}
			v, err := openVault()
			if err != nil {
				return err
			}
			value, err := readValue(c, name, fromStdin)
			if err != nil {
				return err
			}

			var opts vault.SetOptions
			switch {
			case public:
				opts.Tier = vault.Public
			case private:
				opts.Tier = vault.Private
			}
			if c.Flags().Changed("desc") {
				opts.Description = &desc
			}
			s, err := v.Set(name, value, opts)
			if err != nil {
				return err
			}
			e.Tier = string(s.Tier)
			fmt.Fprintf(c.OutOrStdout(), "stored %s in the %s tier\n", s.Name, s.Tier)
			// A grant made before holds the old value, which exec now
			// refuses, so agents ask again.
			if s.Tier == vault.Private {
				if kr, err := userKeyring(); err == nil {
					if st, err := lookupGrant(kr, v, name); err == nil && st.Changed {
						fmt.Fprintf(c.OutOrStdout(), "its grant still holds the old value; agents now ask for a new grant\n")
					}
				}
			}
			noteCopies(c, []string{name})
			return nil
		},
	}
	c.Flags().BoolVar(&public, "public", false, "store in the public tier (no touch, not redacted)")
	c.Flags().BoolVar(&private, "private", false, "move an existing public secret to the private tier")
	c.Flags().StringVar(&desc, "desc", "", "one-line description of what the secret is for")
	c.Flags().BoolVar(&fromStdin, "stdin", false, "read the value from stdin instead of a prompt")
	return c
}

// readValue reads the value from stdin (dropping one trailing newline) or
// from a hidden prompt on the terminal.
func readValue(c *cobra.Command, name string, fromStdin bool) ([]byte, error) {
	in := c.InOrStdin()
	if fromStdin {
		// Read a little past MaxValue so Set reports the overflow.
		value, err := io.ReadAll(io.LimitReader(in, vault.MaxValue+3))
		if err != nil {
			return nil, err
		}
		value = bytes.TrimSuffix(value, []byte("\n"))
		return bytes.TrimSuffix(value, []byte("\r")), nil
	}
	if err := agenterr.RequireTTY(in, "broker set "+name); err != nil {
		return nil, err
	}
	fmt.Fprintf(c.ErrOrStderr(), "value for %s: ", name)
	fd := int(in.(*os.File).Fd())
	value, err := term.ReadPassword(fd)
	fmt.Fprintln(c.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	if err := checkTyped(name, value, pendingInput(fd), maxTyped); err != nil {
		clear(value)
		return nil, err
	}
	return value, nil
}

// checkTyped refuses a value typed at the prompt that the terminal cannot
// have passed on whole: one with more lines after it, or one as long as a
// line can be (max, where there is such a limit), which was likely cut.
func checkTyped(name string, value []byte, more bool, max int) error {
	stdin := "; nothing was stored. Pass it on stdin: broker set " + name + " --stdin < FILE"
	switch {
	case more || bytes.HasPrefix(value, []byte("-----BEGIN ")):
		return agenterr.New(agenterr.Usage, "the value has more than one line, and the prompt reads only the first%s", stdin)
	case max > 0 && len(value) >= max:
		return agenterr.New(agenterr.Usage, "the value is too long for a terminal, which cuts a line off at %d bytes%s", max, stdin)
	}
	return nil
}

func newRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "rm NAME",
		Short:   "Delete a secret",
		GroupID: groupHuman,
		Args:    usageArgs(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, args []string) (err error) {
			e := audit.Entry{Action: audit.Rm, Names: args}
			defer func() { record(c, e, err) }()
			v, err := openVault()
			if err != nil {
				return err
			}
			e.Tier = tierOf(v, args)
			// Deleting is for the human, as every other change to the vault
			// is: --stdin is no way around it here, since there is no value.
			if err := requireTTY(c.InOrStdin(), "broker rm "+args[0]); err != nil {
				return err
			}
			if err := v.Remove(args[0]); err != nil {
				return err
			}
			// Drop any grant too, so exec cannot use a removed secret. Best
			// effort: a grant left behind still expires on its own.
			if kr, err := userKeyring(); err == nil {
				_, _ = kr.Revoke(args[0])
			}
			fmt.Fprintf(c.OutOrStdout(), "removed %s\n", args[0])
			return nil
		},
	}
}
