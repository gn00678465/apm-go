package main

import (
	"errors"
	"os"

	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalDisableCmd(d globalDeps) *cobra.Command {
	var targetCSV string
	cmd := &cobra.Command{
		Use:          "disable <skill>",
		Short:        "Take a skill out of some targets; the store keeps it",
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseGlobalSkillID(args[0])
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("target") {
				return withUsageError(errors.New("--target is required"))
			}
			targets, err := parseGlobalTargets(targetCSV)
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			res, err := svc.Disable(id, targets)
			if err != nil {
				return err
			}
			ux.Success(os.Stdout, "Disabled %s for %s", id, targetNames(targets))
			if failed := printReconcile(res.Reconcile); failed > 0 {
				return targetsNotUpdated(failed)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&targetCSV, "target", "t", "", "targets to disable the skill for, comma-separated (required)")
	return cmd
}
