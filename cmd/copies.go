package cmd

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lamproom/credential-broker/internal/agenterr"
	"github.com/Lamproom/credential-broker/internal/audit"
	"github.com/Lamproom/credential-broker/internal/paths"
	"github.com/Lamproom/credential-broker/internal/plain"
)

// recordedCopies is where exec --copy-to recorded copies of each secret,
// read from the audit log.
func recordedCopies() (map[string][]audit.Copy, error) {
	p, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	return audit.Copies(p.LogFile())
}

// noteCopies tells the human, after a value changed, which of names have
// copies outside the vault that still hold the old one. Best effort: the
// value is stored either way.
func noteCopies(c *cobra.Command, names []string) {
	copies, err := recordedCopies()
	if err != nil {
		fmt.Fprintf(c.ErrOrStderr(), "broker: copies not checked: %v\n", err)
		return
	}
	out := c.OutOrStdout()
	for _, name := range names {
		for _, cp := range copies[name] {
			fmt.Fprintf(out, "%s was also copied to %s on %s; update it there (broker forget-copy once it is gone)\n",
				name, plain.Line(cp.Dest), cp.At.Local().Format(time.DateOnly))
		}
	}
}

func newForgetCopyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "forget-copy DEST [NAME...]",
		Short: "Stop listing a copy that exec --copy-to recorded",
		Long: "forget-copy drops DEST from the copies broker ls lists, for each NAME or,\n" +
			"without names, for every secret copied there. Use it once the copy is\n" +
			"deleted. The audit log keeps the exec that made it.",
		GroupID: groupHuman,
		Args:    usageArgs(cobra.MinimumNArgs(1)),
		RunE: func(c *cobra.Command, args []string) (err error) {
			dest, names := args[0], args[1:]
			e := audit.Entry{Action: audit.ForgetCopy, CopyTo: []string{dest}}
			defer func() { record(c, e, err) }()
			// Like rm: an agent must not hide where a secret went.
			if err := requireTTY(c.InOrStdin(), "broker forget-copy "+strings.Join(args, " ")); err != nil {
				return err
			}
			copies, err := recordedCopies()
			if err != nil {
				return err
			}
			for name, cs := range copies {
				if len(names) > 0 && !slices.Contains(names, name) {
					continue
				}
				if slices.ContainsFunc(cs, func(cp audit.Copy) bool { return cp.Dest == dest }) {
					e.Names = append(e.Names, name)
				}
			}
			if len(e.Names) == 0 {
				return agenterr.New(agenterr.Usage, "no recorded copy at %s; broker ls lists them", dest)
			}
			slices.Sort(e.Names)
			fmt.Fprintf(c.OutOrStdout(), "forgot the copy at %s of %s\n", plain.Line(dest), strings.Join(e.Names, ", "))
			return nil
		},
	}
}
