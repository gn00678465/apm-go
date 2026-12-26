package resolver

import (
	"slices"
	"testing"
)

func TestOfferedSkillsOfSeveralReferences(t *testing.T) {
	list := func(depth int, skills ...string) ConstraintEntry {
		return ConstraintEntry{Depth: depth, Skills: skills}
	}
	for _, c := range []struct {
		name    string
		entries []ConstraintEntry
		want    []string
	}{
		{"none", nil, nil},
		{"one", []ConstraintEntry{list(1, "b", "a")}, []string{"a", "b"}},
		{"two plugins", []ConstraintEntry{list(1, "b"), list(1, "a", "b")}, []string{"a", "b"}},
		{"one of them has no list", []ConstraintEntry{list(1, "b"), list(1)}, nil},
		{"the project decides over a dependency", []ConstraintEntry{list(1, "b"), list(2)}, []string{"b"}},
		{"two dependencies", []ConstraintEntry{list(2, "b"), list(3, "a")}, []string{"a", "b"}},
		{"a dependency wants all", []ConstraintEntry{list(2, "b"), list(3)}, nil},
	} {
		if got := offeredSkills(c.entries); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
