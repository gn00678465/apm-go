package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type globalListTarget struct {
	Target  projector.TargetKey `json:"target"`
	Enabled bool                `json:"enabled"`
	State   string              `json:"state"`
	Mode    projector.Mode      `json:"mode,omitempty"`
	Path    string              `json:"path,omitempty"`
}

type globalListSkill struct {
	ID           globalskill.SkillID      `json:"id"`
	Name         string                   `json:"name"`
	SourceType   globalskill.SourceType   `json:"source_type"`
	SourceRef    string                   `json:"source_ref"`
	Subpath      string                   `json:"subpath,omitempty"`
	ActiveRev    projector.Digest         `json:"active_rev,omitempty"`
	UpdateStatus globalskill.UpdateStatus `json:"update_status"`
	Tags         []string                 `json:"tags"`
	Targets      []globalListTarget       `json:"targets"`
}

type globalListOutput struct {
	Skills []globalListSkill `json:"skills"`
}

func globalListCmd(d globalDeps) *cobra.Command {
	var targetName, tag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "list",
		Short:        "List the installed global skills and where each is projected",
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var only projector.TargetKey
			if cmd.Flags().Changed("target") {
				if err := only.UnmarshalText([]byte(targetName)); err != nil {
					return withUsageError(fmt.Errorf("--target: %w", err))
				}
			}
			svc, err := d.service()
			if err != nil {
				return err
			}
			cfg, st, err := readGlobalLedger(svc)
			if err != nil {
				return err
			}
			out := globalListing(cfg, st, only, tag)
			if asJSON {
				data, err := json.MarshalIndent(out, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(os.Stdout, "%s\n", data)
				return err
			}
			printGlobalListing(out)
			return nil
		},
	}
	cmd.Flags().StringVarP(&targetName, "target", "t", "", "show only this target")
	cmd.Flags().StringVar(&tag, "tag", "", "show only skills with this tag")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func globalListing(cfg globalskill.Config, st globalskill.State, only projector.TargetKey, tag string) globalListOutput {
	out := globalListOutput{Skills: []globalListSkill{}}
	ids := make([]globalskill.SkillID, 0, len(cfg.Skills))
	for id := range cfg.Skills {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		sk := cfg.Skills[id]
		if tag != "" && !slices.Contains(sk.Tags, tag) {
			continue
		}
		row := globalListSkill{ID: id, Name: sk.Name, SourceType: sk.Source.Type, SourceRef: sk.Source.Ref, Subpath: sk.Source.Subpath, UpdateStatus: globalskill.UpdateUnknown, Tags: append([]string{}, sk.Tags...), Targets: []globalListTarget{}}
		if s, ok := st.Skills[id]; ok {
			row.ActiveRev, row.UpdateStatus = s.ActiveRev, s.UpdateStatus
		}
		for _, t := range projector.TargetKeys() {
			if only != "" && t != only {
				continue
			}
			enabled := sk.Enabled && cfg.Targets[t].Enabled && slices.Contains(cfg.Targets[t].Skills, id)
			rec, recorded := st.Projections[globalskill.ProjectionKey{Target: t, Skill: id}]
			if !enabled && !recorded {
				continue
			}
			row.Targets = append(row.Targets, globalListTarget{Target: t, Enabled: enabled, State: projectionState(rec, recorded), Mode: rec.Mode, Path: rec.TargetPath})
		}
		if only != "" && len(row.Targets) == 0 {
			continue
		}
		out.Skills = append(out.Skills, row)
	}
	return out
}

func projectionState(rec globalskill.SkillProjection, recorded bool) string {
	switch {
	case !recorded:
		return "missing"
	case rec.Status == globalskill.ProjectionOK:
		return string(rec.Mode)
	}
	return string(rec.Status)
}

func printGlobalListing(out globalListOutput) {
	if len(out.Skills) == 0 {
		ux.Info(os.Stdout, "No global skills installed")
		return
	}
	rows := make([][]string, 0, len(out.Skills))
	for _, s := range out.Skills {
		targets := ""
		for i, t := range s.Targets {
			if i > 0 {
				targets += ", "
			}
			targets += fmt.Sprintf("%s:%s", t.Target, t.State)
			if !t.Enabled {
				targets += "(disabled)"
			}
		}
		if targets == "" {
			targets = "-"
		}
		rows = append(rows, []string{string(s.ID), s.Name, string(s.SourceType), shortRev(s.ActiveRev), string(s.UpdateStatus), targets})
	}
	ux.Table(os.Stdout, []string{"ID", "Name", "Source", "Active", "Update", "Targets"}, rows)
}
