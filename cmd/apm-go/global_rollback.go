package main

import (
	"os"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalRollbackCmd(d globalDeps) *cobra.Command {
	var rev string
	cmd := &cobra.Command{
		Use:          "rollback <skill>",
		Short:        "Project an earlier revision of a skill again, from the store",
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseGlobalSkillID(args[0])
			if err != nil {
				return err
			}
			var to projector.Digest
			if cmd.Flags().Changed("rev") {
				if to, err = projector.ParseDigest(rev); err != nil {
					return withUsageError(err)
				}
			}
			return runGlobalRollback(d, id, to)
		},
	}
	cmd.Flags().StringVar(&rev, "rev", "", "the revision to go back to (sha256-...); default: the one before the active revision")
	return cmd
}

func runGlobalRollback(d globalDeps, id globalskill.SkillID, to projector.Digest) error {
	svc, err := d.service()
	if err != nil {
		return err
	}
	res, err := svc.Rollback(id, to)
	if err != nil {
		return err
	}
	ux.Success(os.Stdout, "%s: %s -> %s", res.ID, shortRev(res.From), shortRev(res.To))
	if failed := printReconcile(res.Reconcile); failed > 0 {
		return targetsNotUpdated(failed)
	}
	return nil
}
