package cmd

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lamproom/credential-broker/internal/audit"
	"github.com/Lamproom/credential-broker/internal/plain"
	"github.com/Lamproom/credential-broker/internal/vault"
)

// lsEntry is one secret in ls output. Never values.
type lsEntry struct {
	vault.Secret
	Granted bool       `json:"granted"`
	Expires *time.Time `json:"expires"`
	// Changed means a grant is still in place, but its value changed in
	// the vault since: exec refuses it, and a new grant is needed.
	Changed bool `json:"changed,omitempty"`
	// Copies are where exec --copy-to recorded copies of the secret, so
	// a new value can go there too. Places only, never values.
	Copies []audit.Copy `json:"copies,omitempty"`
}

func newLsCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:     "ls",
		Short:   "List secrets, tiers, descriptions, grants, and copies (never values)",
		GroupID: groupAgent,
		Args:    usageArgs(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			v, err := openVault()
			if err != nil {
				return err
			}
			secrets, err := v.List()
			if err != nil {
				return err
			}
			// Without the keyring (a sandbox that blocks keyctl, say) ls
			// still lists secrets, reporting nothing as granted.
			kr, krErr := userKeyring()
			if krErr != nil {
				fmt.Fprintf(c.ErrOrStderr(), "grants not shown: %v\n", krErr)
			}
			copies, cpErr := recordedCopies()
			if cpErr != nil {
				fmt.Fprintf(c.ErrOrStderr(), "copies not shown: %v\n", cpErr)
			}
			entries := make([]lsEntry, 0, len(secrets))
			for _, s := range secrets {
				if s.BadMeta {
					fmt.Fprintf(c.ErrOrStderr(), "broker: %s's metadata file does not parse; set it again with --desc to repair it\n", s.Name)
				}
				var st grantState
				if krErr == nil {
					if st, err = lookupGrant(kr, v, s.Name); err != nil {
						return err
					}
				}
				e := lsEntry{Secret: s, Granted: st.Live, Changed: st.Changed, Copies: copies[s.Name]}
				if st.Live {
					e.Expires = st.Expires
				}
				entries = append(entries, e)
			}

			out := c.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetEscapeHTML(false)
				return enc.Encode(entries)
			}
			if len(entries) == 0 {
				// On stderr, so stdout stays empty for scripts.
				fmt.Fprintln(c.ErrOrStderr(), "no secrets yet; add one with broker set NAME, or broker import FILE")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tTIER\tGRANT\tDESCRIPTION")
			for _, e := range entries {
				grant := "-"
				switch {
				case e.Granted && e.Expires != nil:
					grant = shortDuration(time.Until(*e.Expires).Round(time.Second))
				case e.Granted:
					grant = "granted"
				case e.Changed:
					grant = "changed"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Name, e.Tier, grant, plain.Line(e.Description))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			header := "\nNAME\tCOPIED TO\tON\n"
			for _, e := range entries {
				for _, cp := range e.Copies {
					fmt.Fprintf(tw, "%s%s\t%s\t%s\n", header, e.Name, plain.Line(cp.Dest), cp.At.Local().Format(time.DateOnly))
					header = ""
				}
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return c
}
