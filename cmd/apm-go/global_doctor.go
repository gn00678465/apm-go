package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

const legacyGlobalNote = "a leftover of apm-go's earlier --global install (it links into ~/.apm/apm_modules); check it and remove it by hand, or take it over with 'apm-go global install --force'"

const unreadLinkNote = "whether apm-go made this link cannot be checked: %v; make that readable and run the command again, or delete the link by hand if you do not need it"

const unprovenLinkNote = "state.json has no record of this link, so apm-go cannot prove it made it; delete it by hand if you do not need it"

var objectFaults = map[globalskill.FindingKind]globalskill.ObjectFault{
	globalskill.FindingMissingObject:    globalskill.ObjectMissing,
	globalskill.FindingModifiedObject:   globalskill.ObjectModified,
	globalskill.FindingUnreadableObject: globalskill.ObjectUnreadable,
}

type globalDoctorFinding struct {
	Kind    globalskill.FindingKind `json:"kind"`
	Target  projector.TargetKey     `json:"target,omitempty"`
	Skill   globalskill.SkillID     `json:"skill,omitempty"`
	Path    string                  `json:"path"`
	Detail  string                  `json:"detail,omitempty"`
	Fixable bool                    `json:"fixable"`
	Legacy  bool                    `json:"legacy_global,omitempty"`
	Note    string                  `json:"note,omitempty"`
}

type globalDoctorOutput struct {
	Findings  []globalDoctorFinding `json:"findings"`
	Leftovers []string              `json:"leftovers"`
	Unowned   []string              `json:"unowned"`
	Kept      []string              `json:"kept"`
	Cleaned   []string              `json:"cleaned"`
	Warnings  []string              `json:"warnings"`
	Fixed     []globalDoctorFix     `json:"fixed"`
}

type globalDoctorFix struct {
	Target  projector.TargetKey `json:"target"`
	Skill   globalskill.SkillID `json:"skill"`
	Outcome globalskill.Outcome `json:"outcome"`
	Path    string              `json:"path,omitempty"`
	Error   string              `json:"error,omitempty"`
}

func globalDoctorCmd(d globalDeps) *cobra.Command {
	var fix, asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the global skills against the disk, and repair what is safe to repair",
		Long: `Check the global skills against the disk.

It reports dangling links, missing and orphan projections, projections of
another revision than the active one, skills that ~/.agents/skills shadows,
copy deploys, copies apm-go cannot prove it made, skills whose active revision
does not satisfy the version constraint, and skills in a target's directory
that apm-go does not manage. It also hashes the stored content the skills are
deployed from, and reports stored content that is missing, that was modified
since it was stored, or that it cannot read; a __pycache__ directory and a
.DS_Store file do not count. --fix repairs the first four kinds and removes
apm-go's own leftovers; it leaves a dangling link into the store that apm-go
cannot prove it made, and never removes a directory of the user's and never
replaces stored content: 'apm-go global upgrade' and 'apm-go global install'
do that, and delete the changes made inside it. Content that a replace which
did not finish took out of the store is listed as kept and stays. It exits 1
when a finding needs attention: one --fix can repair, a link or a copy apm-go
cannot prove it made, a revision that does not satisfy the version constraint,
or damaged stored content.`,
		Args:         usageArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := d.homeDir()
			if err != nil {
				return err
			}
			svc, err := d.newService(home)
			if err != nil {
				return err
			}
			rep, err := svc.Doctor(fix)
			if err != nil {
				return err
			}
			out := globalDoctorReport(rep, home)
			if err := noteDamagedObjects(svc, out.Findings); err != nil {
				return err
			}
			if asJSON {
				if err := printJSON(out); err != nil {
					return err
				}
			} else {
				printGlobalDoctor(out, fix)
			}
			if n := doctorAttention(out, fix); n > 0 {
				return withSilentExitCode(1, fmt.Errorf("%d finding(s) need attention", n))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "repair dangling links, missing, orphan and stale projections, and remove apm-go's leftovers")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func globalDoctorReport(rep globalskill.DoctorReport, home string) globalDoctorOutput {
	out := globalDoctorOutput{Findings: []globalDoctorFinding{}, Leftovers: nonNil(rep.Leftovers), Unowned: nonNil(rep.Unowned), Kept: nonNil(rep.Kept), Cleaned: nonNil(rep.Cleaned), Warnings: []string{}, Fixed: []globalDoctorFix{}}
	for _, f := range rep.Findings {
		row := globalDoctorFinding{Kind: f.Kind, Target: f.Key.Target, Skill: f.Key.Skill, Path: f.Path, Detail: f.Detail, Fixable: f.Fixable()}
		if f.Unproven {
			row.Note = unprovenLinkNote
			if f.Err != nil {
				row.Note = fmt.Sprintf(unreadLinkNote, f.Err)
			}
		}
		if f.Kind == globalskill.FindingDiscoveredUnmanaged && linksIntoLegacyModules(f.Path, home) {
			row.Legacy, row.Note = true, legacyGlobalNote
		}
		out.Findings = append(out.Findings, row)
	}
	for _, w := range rep.Warnings {
		out.Warnings = append(out.Warnings, w.Error())
	}
	if rep.Fixed != nil {
		for _, r := range rep.Fixed.Results {
			fx := globalDoctorFix{Target: r.Key.Target, Skill: r.Key.Skill, Outcome: r.Outcome, Path: r.Path}
			if r.Err != nil {
				fx.Error = r.Err.Error()
			}
			out.Fixed = append(out.Fixed, fx)
		}
	}
	return out
}

func noteDamagedObjects(svc globalskill.Service, findings []globalDoctorFinding) error {
	if !slices.ContainsFunc(findings, func(f globalDoctorFinding) bool { return objectFaults[f.Kind] != "" }) {
		return nil
	}
	cfg, st, err := readGlobalLedger(svc)
	if err != nil {
		return err
	}
	for i, f := range findings {
		fault, ok := objectFaults[f.Kind]
		switch {
		case !ok:
		case cfg.Skills[f.Skill].Source.Type == globalskill.SourceLocalLink:
			findings[i].Note = linkedSkillRepair(cfg, st, f)
		default:
			findings[i].Note = objectRepair(f.Skill, fault)
		}
	}
	return nil
}

func linkedSkillRepair(cfg globalskill.Config, st globalskill.State, f globalDoctorFinding) string {
	wanted := globalskill.TargetListPolicy{}.Desired(cfg)
	var link, remove []string
	for _, t := range projector.TargetKeys() {
		k := globalskill.ProjectionKey{Target: t, Skill: f.Skill}
		rec, ok := st.Projections[k]
		switch {
		case !ok || !projector.SameLocation(rec.SourcePath, f.Path) && (rec.Pending == nil || !projector.SameLocation(rec.Pending.SourcePath, f.Path)):
		case wanted[k]:
			link = append(link, string(t))
		default:
			remove = append(remove, string(t))
		}
	}
	var steps []string
	if len(link) > 0 {
		step := fmt.Sprintf("run '%s' to deploy the skill's own directory in place of the stored copy", skillCommand("enable", f.Skill, "--target "+strings.Join(link, ",")))
		if f.Kind == globalskill.FindingModifiedObject {
			step += ", without the changes made inside that copy"
		}
		steps = append(steps, step)
	}
	if len(remove) > 0 {
		steps = append(steps, fmt.Sprintf("run 'apm-go global doctor --fix' to remove it from %s", strings.Join(remove, ", ")))
	}
	if len(steps) == 0 {
		return "no target uses the stored copy any more"
	}
	return strings.Join(steps, "; ")
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func linksIntoLegacyModules(p, home string) bool {
	info, err := os.Lstat(p)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	target, err := os.Readlink(p)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(p), target)
	}
	modules := filepath.Join(home, ".apm", "apm_modules")
	if projector.Inside(modules, target) {
		return true
	}
	resolved, err := projector.Resolve(p)
	return err == nil && projector.Inside(modules, resolved)
}

func printGlobalDoctor(out globalDoctorOutput, fix bool) {
	if len(out.Findings) == 0 && len(out.Leftovers) == 0 && len(out.Unowned) == 0 && len(out.Kept) == 0 {
		ux.Success(os.Stdout, "No problems found")
	}
	for _, f := range out.Findings {
		where := f.Path
		switch {
		case objectFaults[f.Kind] != "":
			where = fmt.Sprintf("%s %s", f.Skill, f.Path)
		case f.Skill != "" || f.Target != "":
			where = fmt.Sprintf("%s:%s %s", f.Target, f.Skill, f.Path)
		}
		line := fmt.Sprintf("%s: %s", f.Kind, where)
		if f.Detail != "" {
			line += " (" + f.Detail + ")"
		}
		switch {
		case f.Fixable || needsUser(f):
			ux.Warn(os.Stdout, "%s", line)
		default:
			ux.Info(os.Stdout, "%s", line)
		}
		if f.Note != "" {
			ux.InfoAt(os.Stdout, "  ", "%s", f.Note)
		}
	}
	for _, l := range out.Leftovers {
		if fix {
			continue
		}
		ux.Warn(os.Stdout, "leftover: %s (--fix removes it)", l)
	}
	for _, u := range out.Unowned {
		ux.Info(os.Stdout, "not apm-go's, left as it is: %s", u)
	}
	for _, k := range out.Kept {
		ux.Warn(os.Stdout, "kept: %s (content taken out of the store by a replace that did not finish; copy what you need, then delete it by hand)", k)
	}
	for _, fx := range out.Fixed {
		if fx.Error != "" {
			ux.Error(os.Stdout, "fix %s:%s failed: %s", fx.Target, fx.Skill, fx.Error)
			continue
		}
		ux.Success(os.Stdout, "fixed %s:%s (%s)", fx.Target, fx.Skill, fx.Outcome)
	}
	for _, c := range out.Cleaned {
		ux.Success(os.Stdout, "removed leftover %s", c)
	}
	for _, w := range out.Warnings {
		ux.Warn(os.Stdout, "%s", w)
	}
}

func needsUser(f globalDoctorFinding) bool {
	return f.Kind == globalskill.FindingUnprovenCopy || f.Kind == globalskill.FindingVersionMismatch || objectFaults[f.Kind] != "" || f.Kind == globalskill.FindingDanglingLink && !f.Fixable
}

func doctorAttention(out globalDoctorOutput, fix bool) int {
	n := 0
	for _, f := range out.Findings {
		if needsUser(f) || (f.Fixable && !fix) {
			n++
		}
	}
	for _, fx := range out.Fixed {
		if fx.Error != "" {
			n++
		}
	}
	if !fix {
		n += len(out.Leftovers)
	}
	return n + len(out.Warnings)
}
