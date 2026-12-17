package main

import (
	"errors"
	"os"

	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalEnableCmd(d globalDeps) *cobra.Command {
	var targetCSV string
	var force bool
	cmd := &cobra.Command{
		Use:          "enable <skill>",
		Short:        "Project an installed skill into more targets",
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
			res, err := svc.Enable(id, targets, force)
			if err != nil {
				return err
			}
			ux.Success(os.Stdout, "Enabled %s for %s", id, targetNames(targets))
			if failed := printReconcile(res.Reconcile); failed > 0 {
				return targetsNotUpdated(failed)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&targetCSV, "target", "t", "", "targets to enable the skill for, comma-separated (required)")
	cmd.Flags().BoolVar(&force, "force", false, "replace an entry apm-go did not make at the skill's path")
	return cmd
}
