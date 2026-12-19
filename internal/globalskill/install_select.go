package globalskill

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const Phase2Hint = "global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2"

type SkillSelection struct {
	names []string
}

func ParseSkillSelection(values []string) (SkillSelection, error) {
	var sel SkillSelection
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		switch {
		case v == "":
			return SkillSelection{}, errors.New("--skill: skill name must be a non-empty string")
		case strings.Contains(v, ","):
			return SkillSelection{}, errors.New("--skill takes one skill name per flag; repeat --skill for multiple skills (for example --skill a --skill b)")
		case !validSkillValue(v):
			return SkillSelection{}, fmt.Errorf("invalid --skill value %q", raw)
		}
		if !slices.Contains(sel.names, v) {
			sel.names = append(sel.names, v)
		}
	}
	return sel, nil
}

func (s SkillSelection) Len() int { return len(s.names) }

func (s SkillSelection) Names() []string { return slices.Clone(s.names) }

func validSkillValue(v string) bool {
	if strings.HasPrefix(v, "/") {
		return false
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsFunc(seg, func(r rune) bool {
			return r < ' ' || r == 0x7f || strings.ContainsRune(`*?[]\:<>|"`, r)
		}) {
			return false
		}
	}
	return true
}

type pickedSkill struct {
	SkillCandidate
	value string
}

func errNoSkill() error {
	return fmt.Errorf("the package has no skill (no SKILL.md at its root, in .apm/skills/<name>/, in skills/<name>/, or in <name>/); %s; nothing was changed", Phase2Hint)
}

func (s SkillSelection) pick(cands []SkillCandidate) ([]pickedSkill, []string, error) {
	if len(cands) == 0 {
		return nil, nil, errNoSkill()
	}
	if len(s.names) == 0 {
		return pickDefault(cands)
	}
	var picked []pickedSkill
	var missing []string
	var ambiguous error
	for _, v := range s.names {
		var found []SkillCandidate
		for _, c := range cands {
			if strings.Contains(v, "/") && c.Subpath == v || !strings.Contains(v, "/") && c.Name == v {
				found = append(found, c)
			}
		}
		switch {
		case len(found) == 0:
			missing = append(missing, v)
		case len(found) > 1 && ambiguous == nil:
			ambiguous = errAmbiguous(v, found)
		case len(found) == 1 && !slices.ContainsFunc(picked, func(p pickedSkill) bool { return p.SkillCandidate == found[0] }):
			picked = append(picked, pickedSkill{found[0], v})
		}
	}
	switch {
	case len(missing) > 0:
		slices.Sort(missing)
		avail := candidateLabels(cands)
		slices.Sort(avail)
		return nil, nil, fmt.Errorf("--skill: unknown skill(s): %s; available in package: %s; nothing was changed", strings.Join(missing, ", "), strings.Join(avail, ", "))
	case ambiguous != nil:
		return nil, nil, ambiguous
	}
	return picked, nil, nil
}

func pickDefault(cands []SkillCandidate) ([]pickedSkill, []string, error) {
	root := slices.IndexFunc(cands, func(c SkillCandidate) bool { return c.IsRoot })
	switch {
	case root >= 0:
		var others []string
		for _, c := range cands {
			if !c.IsRoot {
				others = append(others, c.Subpath)
			}
		}
		var notes []string
		if len(others) > 0 {
			notes = append(notes, fmt.Sprintf("the package root is a skill; its other skills are not installed: %s; use --skill <name> to install them", strings.Join(others, ", ")))
		}
		return []pickedSkill{{SkillCandidate: cands[root]}}, notes, nil
	case len(cands) == 1:
		return []pickedSkill{{SkillCandidate: cands[0]}}, nil, nil
	}
	labels := candidateLabels(cands)
	return nil, nil, fmt.Errorf("the package has %d skills: %s; pick one or more with --skill (for example --skill %s); nothing was changed", len(cands), strings.Join(labels, ", "), labels[0])
}

func candidateLabels(cands []SkillCandidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		shared := slices.ContainsFunc(cands, func(o SkillCandidate) bool { return o != c && o.Name == c.Name })
		switch {
		case shared && c.IsRoot:
			out[i] = c.Name + " (the package root)"
		case shared:
			out[i] = c.Subpath
		default:
			out[i] = c.Name
		}
	}
	return out
}

func errAmbiguous(v string, found []SkillCandidate) error {
	root := slices.ContainsFunc(found, func(c SkillCandidate) bool { return c.IsRoot })
	if root && slices.ContainsFunc(found, func(c SkillCandidate) bool { return c.Subpath == v }) {
		labels := candidateLabels(found)
		slices.Sort(labels)
		return fmt.Errorf("--skill %s matches %d skills in the package: %s; omit --skill to install the package root, or name the subpath in <source> (for example <source>/%s); nothing was changed", v, len(found), strings.Join(labels, ", "), v)
	}
	paths := make([]string, len(found))
	example := ""
	for i, c := range found {
		paths[i] = c.Subpath
		if c.IsRoot {
			paths[i] = c.Name + " (the package root)"
		} else if example == "" {
			example = c.Subpath
		}
	}
	return fmt.Errorf("--skill %s matches %d skills in the package: %s; name its subpath with --skill (for example --skill %s); nothing was changed", v, len(found), strings.Join(paths, ", "), example)
}
