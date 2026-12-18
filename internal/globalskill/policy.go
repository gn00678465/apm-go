package globalskill

import (
	"slices"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type PolicyResolver interface {
	Assigned(cfg Config, t projector.TargetKey) map[SkillID]bool
	Desired(cfg Config) map[ProjectionKey]bool
}

type TargetListPolicy struct{}

func (TargetListPolicy) Assigned(cfg Config, t projector.TargetKey) map[SkillID]bool {
	tc := cfg.Targets[t]
	out := map[SkillID]bool{}
	for _, g := range tc.Groups {
		for _, id := range cfg.Groups[g].Skills {
			out[id] = true
		}
	}
	for _, id := range tc.Skills {
		out[id] = true
	}
	for _, id := range tc.Exclude {
		delete(out, id)
	}
	return out
}

func (p TargetListPolicy) Desired(cfg Config) map[ProjectionKey]bool {
	out := map[ProjectionKey]bool{}
	for _, t := range projector.TargetKeys() {
		if !cfg.Targets[t].Enabled {
			continue
		}
		for id := range p.Assigned(cfg, t) {
			if cfg.Skills[id].Enabled {
				out[ProjectionKey{Target: t, Skill: id}] = true
			}
		}
	}
	return out
}

type SkillSource struct {
	Direct   bool
	Groups   []GroupID
	Excluded bool
}

type KeySource struct {
	Key    ProjectionKey
	Source SkillSource
}

func SkillSources(cfg Config, t projector.TargetKey, id SkillID) SkillSource {
	tc := cfg.Targets[t]
	out := SkillSource{Direct: slices.Contains(tc.Skills, id), Excluded: slices.Contains(tc.Exclude, id)}
	for _, g := range tc.Groups {
		if slices.Contains(cfg.Groups[g].Skills, id) {
			out.Groups = append(out.Groups, g)
		}
	}
	return out
}

func Subscribers(cfg Config, g GroupID) []projector.TargetKey {
	var out []projector.TargetKey
	for _, t := range projector.TargetKeys() {
		if slices.Contains(cfg.Targets[t].Groups, g) {
			out = append(out, t)
		}
	}
	return out
}

type Scope struct {
	Targets []projector.TargetKey
	Skills  []SkillID
	Keys    []ProjectionKey
}

func (s Scope) Contains(k ProjectionKey) bool {
	return (len(s.Targets) == 0 || slices.Contains(s.Targets, k.Target)) &&
		(len(s.Skills) == 0 || slices.Contains(s.Skills, k.Skill)) &&
		(len(s.Keys) == 0 || slices.Contains(s.Keys, k))
}
