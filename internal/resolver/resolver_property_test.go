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

func comparePair(a, b [2]int) int {
	if a[0] != b[0] {
		if a[0] < b[0] {
			return -1
		}
		return 1
	}
	if a[1] != b[1] {
		if a[1] < b[1] {
			return -1
		}
		return 1
	}
	return 0
}

func TestPickHighestInIntersectionOrderInvarianceProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(201, 202))
	minors := []int{0, 1, 2, 9, 10, 11, 15}
	patches := []int{0, 1, 9, 10, 12}

	for i := 0; i < 250; i++ {
		nTags := 2 + rng.IntN(12)
		tags := make([]semver.TagInfo, nTags)
		pairs := make([][2]int, nTags)
		for j := 0; j < nTags; j++ {
			pairs[j] = [2]int{
				minors[rng.IntN(len(minors))],
				patches[rng.IntN(len(patches))],
			}
			tags[j] = semver.TagInfo{
				Name:   fmt.Sprintf("v1.%d.%d", pairs[j][0], pairs[j][1]),
				Commit: fmt.Sprintf("%040x", j+1),
			}
		}

		low := minors[rng.IntN(len(minors))]
		high := minors[rng.IntN(len(minors))]
		constraints := []ConstraintEntry{
			{Chain: []string{"root->a", "a->c"}, Constraint: fmt.Sprintf(">=1.%d.0", low), Depth: 2},
			{Chain: []string{"root->b", "b->c"}, Constraint: fmt.Sprintf("<1.%d.0", high), Depth: 2},
		}

		wantOK := false
		var wantPair [2]int
		wantName := ""
		for j, p := range pairs {
			if p[0] < low || p[0] >= high {
				continue
			}
			if !wantOK {
				wantOK = true
				wantPair = p
				wantName = tags[j].Name
				continue
			}
			cmp := comparePair(p, wantPair)
			if cmp > 0 || (cmp == 0 && tags[j].Name > wantName) {
				wantPair = p
				wantName = tags[j].Name
			}
		}

		got1, err1 := pickHighestInIntersection(constraints, tags)
		if wantOK {
			if err1 != nil {
				t.Fatalf("case %d: expected winner %q for [>=1.%d.0, <1.%d.0], got error: %v", i, wantName, low, high, err1)
			}
			if got1.Name != wantName {
				t.Fatalf("case %d: winner = %q, independent model wants %q for [>=1.%d.0, <1.%d.0]", i, got1.Name, wantName, low, high)
			}
		} else if err1 == nil {
			t.Fatalf("case %d: expected empty intersection for [>=1.%d.0, <1.%d.0], got %q", i, low, high, got1.Name)
		}

		revConstraints := []ConstraintEntry{constraints[1], constraints[0]}
		shufTags := append([]semver.TagInfo(nil), tags...)
		rng.Shuffle(len(shufTags), func(a, b int) { shufTags[a], shufTags[b] = shufTags[b], shufTags[a] })

		got2, err2 := pickHighestInIntersection(revConstraints, shufTags)
		if (err1 == nil) != (err2 == nil) {
			t.Fatalf("case %d: error mismatch under permutation: err1=%v err2=%v", i, err1, err2)
		}
		if err1 == nil && got1.Name != got2.Name {
			t.Fatalf("case %d: winner changed under permutation: %q vs %q", i, got1.Name, got2.Name)
		}
	}
}

func TestResolveDiamondDeterminismAndConflictProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(301, 302))
	type tagModel struct {
		info  semver.TagInfo
		major int
		minor int
	}
	cModels := []tagModel{
		{info: semver.TagInfo{Name: "v1.0.0", Commit: "0000000000000000000000000000000000000001"}, major: 1, minor: 0},
		{info: semver.TagInfo{Name: "v1.2.0", Commit: "0000000000000000000000000000000000000002"}, major: 1, minor: 2},
		{info: semver.TagInfo{Name: "v1.9.0", Commit: "0000000000000000000000000000000000000003"}, major: 1, minor: 9},
		{info: semver.TagInfo{Name: "v1.10.0", Commit: "0000000000000000000000000000000000000004"}, major: 1, minor: 10},
		{info: semver.TagInfo{Name: "v1.11.0", Commit: "0000000000000000000000000000000000000005"}, major: 1, minor: 11},
		{info: semver.TagInfo{Name: "v2.0.0", Commit: "0000000000000000000000000000000000000006"}, major: 2, minor: 0},
	}
	cTags := make([]semver.TagInfo, len(cModels))
	for i, m := range cModels {
		cTags[i] = m.info
	}
	minorChoices := []int{0, 2, 9, 10, 11, 12}

	for i := 0; i < 150; i++ {
		minMinor := minorChoices[rng.IntN(len(minorChoices))]
		maxMinor := minorChoices[rng.IntN(len(minorChoices))]
		disjointV2 := rng.IntN(4) == 0

		cFromA := fmt.Sprintf(">=1.%d.0 <2.0.0", minMinor)
		cFromB := fmt.Sprintf("<=1.%d.0", maxMinor)
		if disjointV2 {
			cFromB = ">=2.0.0"
		}

		wantTag := ""
		if !disjointV2 {
			bestMinor := -1
			for _, m := range cModels {
				if m.major == 1 && m.minor >= minMinor && m.minor <= maxMinor && m.minor > bestMinor {
					bestMinor = m.minor
					wantTag = m.info.Name
				}
			}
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

func TestResolveChecksEveryChildBeforeDeduplicationProperty(t *testing.T) {
	for n := 1; n <= 16; n++ {
		root := makeManifest("project", makeDep("a/shared", "main"))
		loader := &propertyLoader{manifests: map[string]*manifest.Manifest{}}
		for i := range n {
			name := fmt.Sprintf("a/p%d", i)
			root.ParsedDeps = append(root.ParsedDeps, makeDep(name, "main"))
			loader.manifests[name] = makeManifest(name, makeDep("a/shared", "main"))
		}
		for stop := range n {
			parent := fmt.Sprintf("a/p%d", stop)
			refused := fmt.Errorf("refused %s", parent)
			cfg := ResolverConfig{CheckDependency: func(child *manifest.DependencyReference, from string) error {
				if child.RepoURL == "a/shared" && from == parent {
					return refused
				}
				return nil
			}}
			if _, err := Resolve(root, nil, nil, loader, cfg); err != refused {
				t.Fatalf("missing check of a/shared from %s: %v", parent, err)
			}
		}
	}
}
