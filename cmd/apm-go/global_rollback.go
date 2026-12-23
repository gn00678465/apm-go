package main

import (
	"errors"
	"fmt"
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
	var damaged *globalskill.ObjectError
	if errors.As(err, &damaged) {
		way := fmt.Sprintf("name another revision with --rev, or run '%s' for the newest content of its source", upgradeHint([]globalskill.SkillID{id}))
		if damaged.Fault == globalskill.ObjectUnreadable {
			way = objectRepair(id, damaged.Fault)
		}
		return fmt.Errorf("%w; nothing was changed; %s", err, way)
	}
	if err != nil {
		return err
	}
	ux.Success(os.Stdout, "%s: %s -> %s", res.ID, shortRev(res.From), shortRev(res.To))
	if failed := printReconcile(res.Reconcile); failed > 0 {
		return targetsNotUpdated(failed)
	}
	return nil
}
