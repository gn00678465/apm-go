package main

import (
	"os"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalUninstallCmd(d globalDeps) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:          "uninstall <skill>",
		Short:        "Remove a skill from every target and from config.yaml",
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseGlobalSkillID(args[0])
			if err != nil {
				return err
			}
			return runGlobalUninstall(d, []globalskill.SkillID{id}, force)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "also remove an entry at the skill's path that apm-go cannot prove it made")
	return cmd
}

func runGlobalUninstall(d globalDeps, ids []globalskill.SkillID, force bool) error {
	svc, err := d.service()
	if err != nil {
		return err
	}
	failed := 0
	for _, id := range ids {
		res, err := svc.Uninstall(id, force)
		warnGC(res.GC)
		if err != nil {
			return err
		}
		ux.Success(os.Stdout, "Uninstalled %s", res.ID)
		failed += printReconcile(res.Reconcile)
		for _, o := range res.GC.Deleted {
			ux.InfoAt(os.Stdout, "  ", "removed revision %s from the store", shortRev(o.Rev))
		}
		printGlobalWarnings(res.Warnings)
	}
	if failed > 0 {
		return targetsNotUpdated(failed)
	}
	return nil
}
