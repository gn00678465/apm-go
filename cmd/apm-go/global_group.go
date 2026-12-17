package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

func globalGroupCmd(d globalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "group",
		Short: "Manage groups of global skills",
		Long: `Manage groups of global skills.

A group names a set of installed skills. 'apm-go global enable --group <group>'
deploys the group to a target, and the target follows the group from then on:
a skill added to the group is deployed there, a skill removed from it is taken
out.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(
		globalGroupCreateCmd(d),
		globalGroupDeleteCmd(d),
		globalGroupAddCmd(d),
		globalGroupRemoveCmd(d),
		globalGroupListCmd(d),
	)
	return cmd
}

func parseGroupArgs(args []string) (globalskill.GroupID, []globalskill.SkillID, error) {
	g, err := parseGlobalGroupID(args[0])
	if err != nil {
		return "", nil, err
	}
	var ids []globalskill.SkillID
	for _, a := range args[1:] {
		id, err := parseGlobalSkillID(a)
		if err != nil {
			return "", nil, err
		}
		ids = append(ids, id)
	}
	return g, ids, nil
}

func globalGroupCreateCmd(d globalDeps) *cobra.Command {
	return &cobra.Command{
		Use:          "create <group> [skill...]",
		Short:        "Create a group, empty or with installed skills",
		Args:         usageArgs(cobra.MinimumNArgs(1)),
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, args []string) error {
			g, ids, err := parseGroupArgs(args)
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			if err := svc.CreateGroup(g, ids); err != nil {
				return err
			}
			if len(ids) == 0 {
				ux.Success(os.Stdout, "Created group %s (empty)", g)
			} else {
				ux.Success(os.Stdout, "Created group %s with %s", g, skillNames(ids))
			}
			return nil
		},
	}
}

func globalGroupDeleteCmd(d globalDeps) *cobra.Command {
	return &cobra.Command{
		Use:          "delete <group>",
		Short:        "Delete a group that no target has enabled",
		Args:         usageArgs(cobra.ExactArgs(1)),
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, args []string) error {
			g, err := parseGlobalGroupID(args[0])
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			if err := svc.DeleteGroup(g); err != nil {
				return groupInUse(err)
			}
			ux.Success(os.Stdout, "Deleted group %s", g)
			return nil
		},
	}
}

func globalGroupAddCmd(d globalDeps) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:          "add <group> <skill>...",
		Short:        "Add installed skills to a group and deploy them where it is enabled",
		Args:         usageArgs(cobra.MinimumNArgs(2)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			g, ids, err := parseGroupArgs(args)
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			res, err := svc.AddGroupSkills(g, ids, force)
			if err != nil {
				return versionMismatches(err)
			}
			ux.Success(os.Stdout, "Added %s to group %s (%s)", skillNames(res.Skills), g, enabledOn(res))
			printHandover(g, res.Handover, res.Held)
			return globalRun{svc: svc, deploy: true, force: force, again: againWithForce(cmd, args), rep: res.Reconcile, held: res.Held}.finish()
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "replace an entry apm-go did not make at the path of an added skill")
	return cmd
}

func globalGroupRemoveCmd(d globalDeps) *cobra.Command {
	return &cobra.Command{
		Use:          "remove <group> <skill>...",
		Short:        "Remove skills from a group, and from the targets where nothing else gives them",
		Args:         usageArgs(cobra.MinimumNArgs(2)),
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, args []string) error {
			g, ids, err := parseGroupArgs(args)
			if err != nil {
				return err
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			res, err := svc.RemoveGroupSkills(g, ids)
			if err != nil {
				return err
			}
			ux.Success(os.Stdout, "Removed %s from group %s (%s)", skillNames(res.Skills), g, enabledOn(res))
			printKept(res.Kept)
			return globalRun{svc: svc, rep: res.Reconcile, held: res.Held}.finish()
		},
	}
}

func enabledOn(res globalskill.GroupResult) string {
	if len(res.Targets) == 0 {
		return "enabled on no target"
	}
	return "enabled on " + targetNames(res.Targets)
}

func globalGroupListCmd(d globalDeps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "list",
		Short:        "List the groups, their skills and the targets that have them enabled",
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			svc, err := d.service()
			if err != nil {
				return err
			}
			cfg, _, err := readGlobalLedger(svc)
			if err != nil {
				return err
			}
			out := globalGroupListing(cfg)
			if asJSON {
				data, err := json.MarshalIndent(out, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(os.Stdout, "%s\n", data)
				return err
			}
			printGlobalGroups(out)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func globalGroupListing(cfg globalskill.Config) globalGroupListOutput {
	out := globalGroupListOutput{Groups: []globalGroupRow{}}
	for _, g := range slices.Sorted(maps.Keys(cfg.Groups)) {
		row := globalGroupRow{Name: g, Skills: append([]globalskill.SkillID{}, cfg.Groups[g].Skills...), Targets: []globalGroupTarget{}}
		for _, t := range globalskill.Subscribers(cfg, g) {
			row.Targets = append(row.Targets, globalGroupTarget{Target: t, Enabled: cfg.Targets[t].Enabled})
		}
		out.Groups = append(out.Groups, row)
	}
	return out
}

func printGlobalGroups(out globalGroupListOutput) {
	if len(out.Groups) == 0 {
		ux.Info(os.Stdout, "No skill groups")
		return
	}
	rows := make([][]string, 0, len(out.Groups))
	for _, g := range out.Groups {
		skills, targets := skillNames(g.Skills), make([]string, len(g.Targets))
		for i, t := range g.Targets {
			targets[i] = string(t.Target)
			if !t.Enabled {
				targets[i] += " (disabled)"
			}
		}
		on := strings.Join(targets, ", ")
		if skills == "" {
			skills = "-"
		}
		if on == "" {
			on = "-"
		}
		rows = append(rows, []string{string(g.Name), skills, on})
	}
	ux.Table(os.Stdout, []string{"Group", "Skills", "Targets"}, rows)
}
