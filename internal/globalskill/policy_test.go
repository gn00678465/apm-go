package globalskill

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestPolicy_AssignedAndDesired(t *testing.T) {
	claude := projector.TargetClaude
	for _, tt := range []struct {
		name              string
		tc                TargetConfig
		off               SkillID
		assigned, desired []SkillID
	}{
		{"nothing", TargetConfig{Enabled: true}, "", nil, nil},
		{"hand-written skills", TargetConfig{Enabled: true, Skills: []SkillID{"c", "a"}}, "", []SkillID{"a", "c"}, []SkillID{"a", "c"}},
		{"one group", TargetConfig{Enabled: true, Groups: []GroupID{"ab"}}, "", []SkillID{"a", "b"}, []SkillID{"a", "b"}},
		{"two groups that share a skill", TargetConfig{Enabled: true, Groups: []GroupID{"ab", "bc"}}, "", []SkillID{"a", "b", "c"}, []SkillID{"a", "b", "c"}},
		{"the same groups in another order", TargetConfig{Enabled: true, Groups: []GroupID{"bc", "ab"}}, "", []SkillID{"a", "b", "c"}, []SkillID{"a", "b", "c"}},
		{"an empty group", TargetConfig{Enabled: true, Groups: []GroupID{"none"}}, "", nil, nil},
		{"a group and a skill", TargetConfig{Enabled: true, Groups: []GroupID{"ab"}, Skills: []SkillID{"c"}}, "", []SkillID{"a", "b", "c"}, []SkillID{"a", "b", "c"}},
		{"exclude wins over two groups", TargetConfig{Enabled: true, Groups: []GroupID{"ab", "bc"}, Exclude: []SkillID{"b"}}, "", []SkillID{"a", "c"}, []SkillID{"a", "c"}},
		{"exclude wins over skills", TargetConfig{Enabled: true, Skills: []SkillID{"a", "c"}, Exclude: []SkillID{"a"}}, "", []SkillID{"c"}, []SkillID{"c"}},
		{"exclude of a skill nothing gives", TargetConfig{Enabled: true, Groups: []GroupID{"ab"}, Exclude: []SkillID{"c"}}, "", []SkillID{"a", "b"}, []SkillID{"a", "b"}},
		{"a disabled skill", TargetConfig{Enabled: true, Groups: []GroupID{"ab"}}, "b", []SkillID{"a", "b"}, []SkillID{"a"}},
		{"a disabled target", TargetConfig{Groups: []GroupID{"ab"}, Skills: []SkillID{"c"}, Exclude: []SkillID{"a"}}, "", []SkillID{"b", "c"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := groupConfig()
			cfg.Groups = map[GroupID]GroupConfig{"ab": {Skills: []SkillID{"a", "b"}}, "bc": {Skills: []SkillID{"b", "c"}}, "none": {}}
			cfg.Targets = map[projector.TargetKey]TargetConfig{claude: tt.tc}
			if sk, ok := cfg.Skills[tt.off]; ok {
				sk.Enabled = false
				cfg.Skills[tt.off] = sk
			}
			if got := slices.Sorted(maps.Keys(TargetListPolicy{}.Assigned(cfg, claude))); !slices.Equal(got, tt.assigned) {
				t.Errorf("Assigned = %v, want %v", got, tt.assigned)
			}
			want := map[ProjectionKey]bool{}
			for _, id := range tt.desired {
				want[ProjectionKey{Target: claude, Skill: id}] = true
			}
			if got := (TargetListPolicy{}).Desired(cfg); !maps.Equal(got, want) {
				t.Errorf("Desired = %v, want %v", got, want)
			}
		})
	}
	if got := (TargetListPolicy{}).Assigned(groupConfig(), projector.TargetAntigravity); len(got) != 0 {
		t.Errorf("Assigned of a target the config does not have = %v", got)
	}
}

func TestPolicy_SourcesAndSubscribers(t *testing.T) {
	cfg := groupConfig()
	claude, codex, antigravity := projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity
	for _, tt := range []struct {
		target projector.TargetKey
		id     SkillID
		want   SkillSource
	}{
		{claude, "a", SkillSource{Direct: true, Groups: []GroupID{"go-dev"}}},
		{claude, "b", SkillSource{Groups: []GroupID{"go-dev"}, Excluded: true}},
		{claude, "c", SkillSource{Direct: true}},
		{codex, "a", SkillSource{Groups: []GroupID{"go-dev"}}},
		{codex, "c", SkillSource{}},
		{antigravity, "a", SkillSource{}},
	} {
		if got := SkillSources(cfg, tt.target, tt.id); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("SkillSources(%s, %s) = %+v, want %+v", tt.target, tt.id, got, tt.want)
		}
	}
	if got := Subscribers(cfg, "go-dev"); !slices.Equal(got, []projector.TargetKey{claude, codex}) {
		t.Errorf("Subscribers(go-dev) = %v, want claude and the disabled codex", got)
	}
	if got := Subscribers(cfg, "nope"); len(got) != 0 {
		t.Errorf("Subscribers(nope) = %v", got)
	}
}
