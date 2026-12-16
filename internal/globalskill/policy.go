package globalskill

import (
	"slices"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type PolicyResolver interface {
	Desired(cfg Config) map[ProjectionKey]bool
}

type TargetListPolicy struct{}

func (TargetListPolicy) Desired(cfg Config) map[ProjectionKey]bool {
	out := map[ProjectionKey]bool{}
	for _, t := range projector.TargetKeys() {
		tc, ok := cfg.Targets[t]
		if !ok || !tc.Enabled {
			continue
		}
		for _, id := range tc.Skills {
			if sk, ok := cfg.Skills[id]; ok && sk.Enabled {
				out[ProjectionKey{Target: t, Skill: id}] = true
			}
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
