package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/ux"
	"github.com/spf13/cobra"
)

type globalGroupTarget struct {
	Target  projector.TargetKey `json:"target"`
	Enabled bool                `json:"enabled"`
}

type globalGroupRow struct {
	Name    globalskill.GroupID   `json:"name"`
	Skills  []globalskill.SkillID `json:"skills"`
	Targets []globalGroupTarget   `json:"targets"`
}

type globalGroupListOutput struct {
	Groups []globalGroupRow `json:"groups"`
}

type globalListTarget struct {
	Target   projector.TargetKey `json:"target"`
	Enabled  bool                `json:"enabled"`
	State    string              `json:"state"`
	Mode     projector.Mode      `json:"mode,omitempty"`
	Path     string              `json:"path,omitempty"`
	Sources  []string            `json:"sources"`
	Excluded bool                `json:"excluded"`
	disabled bool
}

func (t globalListTarget) String() string {
	state := t.State
	switch {
	case t.Excluded:
		state = "excluded"
	case t.disabled:
		state = "disabled"
	}
	if len(t.Sources) == 0 {
		return fmt.Sprintf("%s:%s", t.Target, state)
	}
	return fmt.Sprintf("%s:%s (%s)", t.Target, state, strings.Join(t.Sources, ", "))
}

func sourceLabels(src globalskill.SkillSource) []string {
	out := []string{}
	for _, g := range src.Groups {
		out = append(out, "group:"+string(g))
	}
	slices.Sort(out)
	if src.Direct {
		out = append([]string{"direct"}, out...)
	}
	return out
}

func groupText(groups []globalskill.GroupID) string {
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = string(g)
	}
	slices.Sort(names)
	if len(names) == 1 {
		return "group " + names[0]
	}
	return "groups " + strings.Join(names, ", ")
}

func skillNames(ids []globalskill.SkillID) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = string(id)
	}
	return strings.Join(names, ", ")
}

type targetLine struct {
	skill   globalskill.SkillID
	note    string
	targets []projector.TargetKey
}

func (l targetLine) csv() string {
	return strings.ReplaceAll(targetNames(l.targets), ", ", ",")
}

func bySkill(keys []globalskill.ProjectionKey) []targetLine {
	sources := make([]globalskill.KeySource, len(keys))
	for i, k := range keys {
		sources[i].Key = k
	}
	return bySource(sources, func(globalskill.SkillSource) string { return "" })
}

func bySource(keys []globalskill.KeySource, note func(globalskill.SkillSource) string) (out []targetLine) {
	for _, k := range keys {
		n := note(k.Source)
		i := slices.IndexFunc(out, func(l targetLine) bool { return l.skill == k.Key.Skill && l.note == n })
		if i < 0 {
			out = append(out, targetLine{skill: k.Key.Skill, note: n})
			i = len(out) - 1
		}
		out[i].targets = append(out[i].targets, k.Key.Target)
	}
	return out
}

func printCommand(indent, command string) {
	ux.Plain(os.Stdout, "%s    %s", indent, command)
}

func printHandover(g globalskill.GroupID, h globalskill.Handover, held []globalskill.HeldEntry) {
	for _, l := range bySkill(h.HandedOver) {
		ux.InfoAt(os.Stdout, "  ", "group %s now gives %s to %s in place of the target's own entry; '%s' removes it there too, unless another group gives it", g, l.skill, targetNames(l.targets), disableGroupCommand(g, l))
	}
	skipped := slices.DeleteFunc(slices.Clone(h.Skipped), func(k globalskill.ProjectionKey) bool {
		return slices.ContainsFunc(held, func(e globalskill.HeldEntry) bool {
			return e.Result.Key == k && e.Result.Outcome != globalskill.OutcomeReleased
		})
	})
	for _, l := range bySkill(skipped) {
		ux.InfoAt(os.Stdout, "  ", "%s is excluded on %s and was skipped there; to end the exclusion, run:", l.skill, targetNames(l.targets))
		printCommand("  ", skillCommand("enable", l.skill, "--target "+l.csv()))
	}
	if len(h.Inactive) > 0 {
		ux.InfoAt(os.Stdout, "  ", "disabled in config.yaml: %s; the change is recorded there, but nothing is deployed and the target is not enabled for you", targetNames(h.Inactive))
	}
}

func printRestored(restored []globalskill.KeySource) {
	for _, l := range bySource(restored, func(s globalskill.SkillSource) string { return groupText(s.Groups) }) {
		ux.InfoAt(os.Stdout, "  ", "%s is no longer excluded on %s; %s gives it", l.skill, targetNames(l.targets), l.note)
	}
}

func printExcluded(excluded []globalskill.KeySource) {
	for _, l := range bySource(excluded, func(s globalskill.SkillSource) string { return groupText(s.Groups) }) {
		ux.InfoAt(os.Stdout, "  ", "%s gives %s, so it is now excluded on %s", l.note, l.skill, targetNames(l.targets))
	}
}

func printKept(kept []globalskill.KeySource) {
	for _, l := range bySource(kept, func(s globalskill.SkillSource) string { return strings.Join(sourceLabels(s), ", ") }) {
		ux.InfoAt(os.Stdout, "  ", "%s keeps another source on %s (%s), so it is not removed there", l.skill, targetNames(l.targets), l.note)
	}
}

func groupInUse(err error) error {
	var inUse *globalskill.GroupInUseError
	if !errors.As(err, &inUse) {
		return err
	}
	on := targetLine{targets: inUse.Targets}
	ux.Error(os.Stdout, "group %s is enabled on %s, so it was not deleted; disable it there first:", inUse.Group, targetNames(on.targets))
	printCommand("", disableGroupCommand(inUse.Group, on))
	return withSilentExitCode(1, err)
}

func disableGroupCommand(g globalskill.GroupID, on targetLine) string {
	return pasteable([]string{"global", "disable", "--group", string(g), "--target", on.csv()})
}

func versionMismatches(err error) error {
	var found []error
	var walk func(error)
	walk = func(e error) {
		if many, ok := e.(interface{ Unwrap() []error }); ok {
			for _, each := range many.Unwrap() {
				walk(each)
			}
			return
		}
		found = append(found, e)
	}
	walk(err)
	for _, e := range found {
		var mismatch *globalskill.VersionMismatchError
		if !errors.As(e, &mismatch) {
			return err
		}
	}
	for _, e := range found {
		ux.Error(os.Stdout, "%s", e)
	}
	ux.Info(os.Stdout, "nothing was changed")
	return withSilentExitCode(1, err)
}

type globalRun struct {
	svc    globalskill.Service
	deploy bool
	force  bool
	again  string
	rep    globalskill.ReconcileReport
	held   []globalskill.HeldEntry
}

func (r globalRun) finish() error {
	failed, steps, conflicts := 0, false, true
	var replaceable []string
	places := r.recordedPlaces()
	dests, sure := r.destinations()
	withDest := func(k globalskill.ProjectionKey, paths []string) []string {
		d, ok := dests[k]
		if ok && !slices.ContainsFunc(paths, func(p string) bool { return projector.SameLocation(p, d) }) {
			paths = append(slices.Clone(paths), d)
		}
		return paths
	}
	for _, res := range r.rep.Results {
		held := r.heldConflict(res)
		switch {
		case res.Outcome != globalskill.OutcomeConflict:
			n := printResult(res, res.Path, res.Err)
			failed += n
			conflicts = conflicts && n == 0
		case held != nil:
			failed += printResult(res, strings.Join(withDest(res.Key, held.Paths), " and "), errors.New("apm-go's record of this copy has no source_hash, so apm-go cannot prove it made it"))
			if sure {
				r.printWayOut(*held)
				steps = true
			}
		default:
			p := places[res.Key]
			if len(p) == 0 {
				p = []string{res.Path}
			}
			failed += printResult(res, strings.Join(withDest(res.Key, p), " and "), res.Err)
			switch {
			case !sure:
			case !r.deploy:
				ux.InfoAt(os.Stdout, "    ", "to replace what is there, losing any local changes in it, run:")
				printCommand("    ", enableForce(res.Key))
				steps = true
			case !r.force:
				replaceable = append(replaceable, fmt.Sprintf("%s:%s", res.Key.Target, res.Key.Skill))
			}
		}
	}
	if len(replaceable) > 0 {
		steps = true
		if r.again == "" {
			ux.InfoAt(os.Stdout, "  ", "to replace what is there for %s, losing any local changes in it, run the same command with --force", strings.Join(replaceable, ", "))
		} else {
			ux.InfoAt(os.Stdout, "  ", "to replace what is there for %s, losing any local changes in it, run:", strings.Join(replaceable, ", "))
			printCommand("  ", r.again)
		}
	}
	if failed == 0 {
		return nil
	}
	switch {
	case steps && conflicts:
		ux.Error(os.Stdout, "%d target(s) were not updated; follow the steps above", failed)
	case steps:
		ux.Error(os.Stdout, "%d target(s) were not updated; follow the steps above, or run 'apm-go global doctor' for details", failed)
	default:
		ux.Error(os.Stdout, "%d target(s) were not updated; run 'apm-go global doctor' for details", failed)
	}
	return withSilentExitCode(1, fmt.Errorf("%d target(s) were not updated", failed))
}

func (r globalRun) heldConflict(res globalskill.ProjectionResult) *globalskill.HeldEntry {
	i := slices.IndexFunc(r.held, func(h globalskill.HeldEntry) bool { return h.Result.Key == res.Key })
	if i < 0 || res.Outcome != globalskill.OutcomeConflict {
		return nil
	}
	return &r.held[i]
}

func (r globalRun) printWayOut(h globalskill.HeldEntry) {
	k := h.Result.Key
	var off []string
	if h.TargetDisabled {
		off = append(off, fmt.Sprintf("targets.%s.enabled", k.Target))
	}
	if h.SkillDisabled {
		off = append(off, fmt.Sprintf("skills.%s.enabled", k.Skill))
	}
	first := ""
	if len(off) > 0 {
		first = fmt.Sprintf("set %s to true in %s, then ", strings.Join(off, " and "), r.svc.Paths.ConfigFile())
	}
	disable := skillCommand("disable", k.Skill, "--target "+string(k.Target))
	if r.deploy {
		why := ""
		if h.Excluded {
			why = fmt.Sprintf("%s is excluded on %s; ", k.Skill, k.Target)
		}
		ux.InfoAt(os.Stdout, "    ", "%sto replace it, losing any local changes in it, %srun this; it changes only %s:", why, first, k.Target)
		printCommand("    ", enableForce(k))
		if h.Excluded {
			ux.InfoAt(os.Stdout, "    ", "to keep it excluded, then run:")
			printCommand("    ", disable)
		}
	} else {
		ux.InfoAt(os.Stdout, "    ", "to remove it, losing any local changes in it, %srun both; they change only %s:", first, k.Target)
		printCommand("    ", enableForce(k))
		printCommand("    ", disable)
	}
	if len(off) > 0 {
		ux.InfoAt(os.Stdout, "    ", "or remove %s from every target, losing any local changes in it:", k.Skill)
		printCommand("    ", skillCommand("uninstall", k.Skill, "--force"))
	}
}

func enableForce(k globalskill.ProjectionKey) string {
	return skillCommand("enable", k.Skill, "--target "+string(k.Target)+" --force")
}

func skillCommand(verb string, skill globalskill.SkillID, flags string) string {
	return globalCommand(verb, []string{string(skill)}, strings.Fields(flags)...)
}

func (r globalRun) destinations() (map[globalskill.ProjectionKey]string, bool) {
	out := map[globalskill.ProjectionKey]string{}
	if !slices.ContainsFunc(r.rep.Results, func(res globalskill.ProjectionResult) bool { return res.Outcome == globalskill.OutcomeConflict }) {
		return out, true
	}
	cfg, _, err := readGlobalLedger(r.svc)
	if err != nil {
		return out, false
	}
	overrides := map[projector.TargetKey]string{}
	for t, tc := range cfg.Targets {
		if tc.OverrideSkillsDir != "" {
			overrides[t] = tc.OverrideSkillsDir
		}
	}
	reg, err := projector.NewTargetRegistry(r.svc.Home, overrides)
	if err != nil {
		return out, false
	}
	for _, res := range r.rep.Results {
		sk, ok := cfg.Skills[res.Key.Skill]
		if res.Outcome != globalskill.OutcomeConflict || !ok {
			continue
		}
		dir, err := reg.SkillsDir(res.Key.Target)
		if err != nil {
			return out, false
		}
		p := filepath.Join(dir, sk.Name)
		if _, err := os.Lstat(p); err == nil {
			out[res.Key] = p
		} else if !errors.Is(err, fs.ErrNotExist) {
			return out, false
		}
	}
	return out, true
}

func (r globalRun) recordedPlaces() map[globalskill.ProjectionKey][]string {
	out := map[globalskill.ProjectionKey][]string{}
	if !slices.ContainsFunc(r.rep.Results, func(res globalskill.ProjectionResult) bool { return res.Outcome == globalskill.OutcomeConflict }) {
		return out
	}
	_, st, err := readGlobalLedger(r.svc)
	if err != nil {
		return out
	}
	for k, rec := range st.Projections {
		if rec.Mode == projector.ModeCopy && rec.SourceHash == "" {
			out[k] = append(out[k], rec.TargetPath)
		}
		if p := rec.Pending; p != nil && p.Mode == projector.ModeCopy && p.SourceHash == "" && !slices.Contains(out[k], p.TargetPath) {
			out[k] = append(out[k], p.TargetPath)
		}
	}
	return out
}

func againWithForce(cmd *cobra.Command, args []string) string {
	raw, _ := cmd.Context().Value(rawArgsKey{}).([]string)
	if len(raw) == 0 {
		return ""
	}
	at := len(raw)
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		at -= len(args) - dash + 1
	}
	return pasteable(slices.Insert(slices.Clone(raw), at, "--force"))
}

func pasteable(args []string) string {
	line := "apm-go"
	for _, a := range args {
		quoted, ok := quoteArg(a)
		if !ok || gitops.SanitizeMessage(a) != a {
			return ""
		}
		line += " " + quoted
	}
	return line
}

const singleQuotes = "'\u2018\u2019\u201a\u201b"

func quoteArg(s string) (string, bool) {
	bare := barePrefix(s)
	if strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "--") && (strings.ContainsAny(s, ".,") || strings.Contains(bare, ":")) {
		bare = ""
	}
	switch {
	case s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f || r == '"' }):
		return "", false
	case s == "--%":
		return "", false
	case strings.HasSuffix(s, `\`) && bare != s && strings.Contains(s, " "):
		return "", false
	case bare == s:
		return s, true
	case !strings.ContainsAny(s, singleQuotes):
		return "'" + s + "'", true
	case !strings.ContainsAny(s, "$`!\u201c\u201d\u201e") && !strings.Contains(s, `\\`) && !strings.HasSuffix(s, `\`):
		return `"` + s + `"`, true
	case strings.Trim(bare, ".") == "":
		return "", false
	}
	out := bare
	for rest := s[len(bare):]; rest != ""; {
		quote, n := "'", strings.IndexAny(rest, singleQuotes)
		if n == 0 {
			quote, n = `"`, strings.IndexFunc(rest, func(r rune) bool { return !strings.ContainsRune(singleQuotes, r) })
		}
		if n < 0 {
			n = len(rest)
		}
		out += quote + rest[:n] + quote
		rest = rest[n:]
	}
	return out, true
}

func barePrefix(s string) string {
	for i, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:-", r) || i > 0 && strings.ContainsRune("=,+#@", r)
		if !ok {
			return s[:i]
		}
	}
	return s
}
