package main

import (
	"os"

	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalDisableCmd(d globalDeps) *cobra.Command {
	var targetCSV, group string
	cmd := &cobra.Command{
		Use:   "disable (<skill> | --group <group>)",
		Short: "Take a skill, or a group, out of some targets; the store keeps the skills",
		Long: `Take a skill, or a group, out of some targets; the store keeps the skills.

A skill that a group gives is excluded on the target, and stays away until
'apm-go global enable <skill>' names it. Disabling a group removes the skills
that no other group and no entry of the target's own gives.`,
		Args:         usageArgs(cobra.MaximumNArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := parseSkillOrGroup(cmd, args, group, targetCSV)
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			if s.group != "" {
				res, err := svc.DisableGroup(s.group, s.targets)
				if err != nil {
					return err
				}
				ux.Success(os.Stdout, "Disabled group %s for %s", s.group, targetNames(res.Targets))
				printKept(res.Kept)
				return globalRun{svc: svc, rep: res.Reconcile, held: res.Held}.finish()
			}
			res, err := svc.Disable(s.skill, s.targets)
			if err != nil {
				return err
			}
			ux.Success(os.Stdout, "Disabled %s for %s", s.skill, targetNames(s.targets))
			printExcluded(res.Excluded)
			return globalRun{svc: svc, rep: res.Reconcile, held: res.Held}.finish()
		},
	}
	cmd.Flags().StringVarP(&targetCSV, "target", "t", "", "targets to disable the skill or group for, comma-separated (required)")
	cmd.Flags().StringVar(&group, "group", "", "disable this group in place of one skill")
	return cmd
}
