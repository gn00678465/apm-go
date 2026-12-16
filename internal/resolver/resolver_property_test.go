package resolver

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

type propertyTagLister struct {
	tags map[string][]semver.TagInfo
}

func (p *propertyTagLister) ListTags(repoURL string) ([]semver.TagInfo, error) {
	return p.tags[repoURL], nil
}

type propertyLoader struct {
	manifests map[string]*manifest.Manifest
}

func (p *propertyLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	if m, ok := p.manifests[ref.RepoURL+"@"+resolvedRef]; ok {
		return m, nil
	}
	if m, ok := p.manifests[ref.RepoURL]; ok {
		return m, nil
	}
	return &manifest.Manifest{Name: ref.RepoURL}, nil
}

func TestPickHighestInIntersectionOrderInvarianceProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(201, 202))
	for i := 0; i < 200; i++ {
		nTags := 2 + rng.IntN(12)
		tags := make([]semver.TagInfo, nTags)
		for j := 0; j < nTags; j++ {
			tags[j] = semver.TagInfo{
				Name:   fmt.Sprintf("v1.%d.%d", rng.IntN(5), rng.IntN(5)),
				Commit: fmt.Sprintf("%040x", j+1),
			}
		}

		low := rng.IntN(4)
		high := 1 + rng.IntN(5)
		constraints := []ConstraintEntry{
			{Chain: []string{"root->a", "a->c"}, Constraint: fmt.Sprintf(">=1.%d.0", low), Depth: 2},
			{Chain: []string{"root->b", "b->c"}, Constraint: fmt.Sprintf("<1.%d.0", high), Depth: 2},
		}

		got1, err1 := pickHighestInIntersection(constraints, tags)

		revConstraints := []ConstraintEntry{constraints[1], constraints[0]}
		shufTags := append([]semver.TagInfo(nil), tags...)
		rng.Shuffle(len(shufTags), func(a, b int) { shufTags[a], shufTags[b] = shufTags[b], shufTags[a] })

		got2, err2 := pickHighestInIntersection(revConstraints, shufTags)
		if (err1 == nil) != (err2 == nil) {
			t.Fatalf("case %d: error mismatch under permutation: err1=%v err2=%v", i, err1, err2)
		}
		if err1 != nil {
			continue
		}
		if got1.Name != got2.Name {
			t.Fatalf("case %d: winner changed under permutation: %q vs %q", i, got1.Name, got2.Name)
		}

		for _, ce := range constraints {
			ok, err := semver.Satisfies(semver.StripVPrefix(got1.Name), ce.Constraint)
			if err != nil || !ok {
				t.Fatalf("case %d: winner %q does not satisfy %q", i, got1.Name, ce.Constraint)
			}
		}
	}
}

func TestResolveDiamondDeterminismAndConflictProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(301, 302))
	cTags := []semver.TagInfo{
		{Name: "v1.0.0", Commit: "0000000000000000000000000000000000000001"},
		{Name: "v1.1.0", Commit: "0000000000000000000000000000000000000002"},
		{Name: "v1.2.0", Commit: "0000000000000000000000000000000000000003"},
		{Name: "v1.3.0", Commit: "0000000000000000000000000000000000000004"},
		{Name: "v2.0.0", Commit: "0000000000000000000000000000000000000005"},
	}

	for i := 0; i < 120; i++ {
		minMinor := rng.IntN(4)
		maxMinor := rng.IntN(5)
		cFromA := fmt.Sprintf(">=1.%d.0 <2.0.0", minMinor)
		cFromB := fmt.Sprintf("<=1.%d.0", maxMinor)
		if rng.IntN(4) == 0 {
			cFromB = ">=2.0.0"
		}

		tags := &propertyTagLister{
			tags: map[string][]semver.TagInfo{
				"org/a": {{Name: "v1.0.0", Commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
				"org/b": {{Name: "v1.0.0", Commit: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
				"org/c": cTags,
			},
		}
		loader := &propertyLoader{
			manifests: map[string]*manifest.Manifest{
				"org/a": makeManifest("a", makeDep("org/c", cFromA)),
				"org/b": makeManifest("b", makeDep("org/c", cFromB)),
			},
		}

		refA := makeDep("org/a", "^1.0.0")
		refB := makeDep("org/b", "^1.0.0")

		rootAB := makeManifest("root", refA, refB)
		rootBA := makeManifest("root", refB, refA)

		resAB, errAB := Resolve(rootAB, nil, tags, loader, ResolverConfig{})
		resBA, errBA := Resolve(rootBA, nil, tags, loader, ResolverConfig{})

		if (errAB == nil) != (errBA == nil) {
			t.Fatalf("case %d: diamond resolution order changed error state: (%q, %q) errAB=%v errBA=%v", i, cFromA, cFromB, errAB, errBA)
		}

		wantTag := ""
		for _, ct := range cTags {
			okA, _ := semver.Satisfies(semver.StripVPrefix(ct.Name), cFromA)
			okB, _ := semver.Satisfies(semver.StripVPrefix(ct.Name), cFromB)
			if okA && okB {
				wantTag = ct.Name
			}
		}

		if wantTag == "" {
			if errAB == nil {
				t.Fatalf("case %d: disjoint diamond (%q, %q) must fail, got %+v", i, cFromA, cFromB, resAB.Deps)
			}
			continue
		}
		if errAB != nil {
			t.Fatalf("case %d: satisfiable diamond (%q, %q) failed: %v", i, cFromA, cFromB, errAB)
		}

		gotAB := findResolvedTag(resAB.Deps, "org/c")
		gotBA := findResolvedTag(resBA.Deps, "org/c")
		if gotAB != wantTag || gotBA != wantTag {
			t.Fatalf("case %d: diamond winner mismatch for (%q, %q): AB=%q BA=%q want=%q", i, cFromA, cFromB, gotAB, gotBA, wantTag)
		}
	}
}

func findResolvedTag(deps []ResolvedDep, key string) string {
	for _, d := range deps {
		if d.Key == key {
			return d.ResolvedTag
		}
	}
	return ""
}
