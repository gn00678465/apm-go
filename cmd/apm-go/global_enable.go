package main

import (
	"errors"
	"os"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type skillOrGroup struct {
	skill   globalskill.SkillID
	group   globalskill.GroupID
	targets []projector.TargetKey
}

func parseSkillOrGroup(cmd *cobra.Command, args []string, group, targetCSV string) (s skillOrGroup, err error) {
	byGroup := cmd.Flags().Changed("group")
	switch {
	case byGroup && len(args) > 0:
		return s, withUsageError(errors.New("name a skill or --group, not both"))
	case byGroup:
		s.group, err = parseGlobalGroupID(group)
	case len(args) == 0:
		return s, withUsageError(errors.New("name a skill or use --group"))
	default:
		s.skill, err = parseGlobalSkillID(args[0])
	}
	if err != nil {
		return s, err
	}
	if !cmd.Flags().Changed("target") {
		return s, withUsageError(errors.New("--target is required"))
	}
	if s.targets, err = parseGlobalTargets(targetCSV); err == nil && len(s.targets) == 0 {
		err = withUsageError(errors.New("--target: name at least one target"))
	}
	return s, err
}

func globalEnableCmd(d globalDeps) *cobra.Command {
	var targetCSV, group string
	var force bool
	cmd := &cobra.Command{
		Use:   "enable (<skill> | --group <group>)",
		Short: "Project an installed skill, or the skills of a group, into more targets",
		Long: `Project an installed skill, or the skills of a group, into more targets.

A target with a group enabled follows the group: a skill the group gains is
projected there too. A skill 'apm-go global disable <skill>' excluded on a target
stays excluded until 'apm-go global enable <skill>' names it.`,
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
			run := globalRun{svc: svc, deploy: true, force: force, again: againWithForce(cmd, args)}
			if s.group != "" {
				res, err := svc.EnableGroup(s.group, s.targets, force)
				if err != nil {
					return versionMismatches(err)
				}
				ux.Success(os.Stdout, "Enabled group %s for %s", s.group, targetNames(res.Targets))
				if len(res.Skills) == 0 {
					ux.InfoAt(os.Stdout, "  ", "the group is empty; a skill added to it is deployed there")
				}
				printHandover(s.group, res.Handover, res.Held)
				run.rep, run.held = res.Reconcile, res.Held
				return run.finish()
			}
			res, err := svc.Enable(s.skill, s.targets, force)
			if err != nil {
				return err
			}
			ux.Success(os.Stdout, "Enabled %s for %s", s.skill, targetNames(s.targets))
			printRestored(res.Restored)
			run.rep, run.held = res.Reconcile, res.Held
			return run.finish()
		},
	}
	oneStringVar(cmd, &targetCSV, "target", "t", "targets to enable the skill or group for, comma-separated (required)")
	oneStringVar(cmd, &group, "group", "", "enable this group in place of one skill")
	cmd.Flags().BoolVar(&force, "force", false, "replace an entry apm-go did not make at the skill's path")
	return cmd
}
