package resolver

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/manifest"
)

func TestResolveRefusesEveryReachablePackageWithMarketplacesProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 3))
	refused, resolved := 0, 0
	for i := range 400 {
		n := 2 + rng.IntN(7)
		loader := &propertyLoader{manifests: map[string]*manifest.Manifest{}}
		children := make([][]int, n)
		declares := make([]bool, n)
		for p := range n {
			repo := fmt.Sprintf("acme/p%d", p)
			var deps []*manifest.DependencyReference
			for c := p + 1; c < n; c++ {
				if rng.IntN(3) > 0 {
					continue
				}
				children[p] = append(children[p], c)
				if rng.IntN(2) == 0 {
					deps = append(deps, marketplaceDep("shop", fmt.Sprintf("p%d", c)))
				} else {
					deps = append(deps, makeDep(fmt.Sprintf("acme/p%d", c), "main"))
				}
			}
			m := makeManifest(repo, deps...)
			if declares[p] = rng.IntN(12) == 0; declares[p] {
				m.Marketplaces = &yaml.Node{Kind: yaml.SequenceNode}
			}
			loader.manifests[repo] = m
		}
		reachable := map[int]bool{0: true}
		wantRefusal := declares[0]
		for p := range n {
			if !reachable[p] {
				continue
			}
			wantRefusal = wantRefusal || declares[p]
			for _, c := range children[p] {
				reachable[c] = true
			}
		}
		resolveFn := func(dep *manifest.DependencyReference, requiredBy string) (*manifest.DependencyReference, *MarketplaceProvenance, error) {
			var child, parent int
			fmt.Sscanf(dep.MarketplacePluginName, "p%d", &child)
			if _, err := fmt.Sscanf(requiredBy, "acme/p%d", &parent); err != nil || !slices.Contains(children[parent], child) {
				t.Fatalf("case %d: p%d is asked for by %q", i, child, requiredBy)
			}
			return makeDep("acme/"+dep.MarketplacePluginName, "main"), &MarketplaceProvenance{}, nil
		}
		result, err := Resolve(makeManifest("root", makeDep("acme/p0", "main")), nil, &propertyTagLister{}, loader, ResolverConfig{MarketplaceResolve: resolveFn})
		if wantRefusal {
			refused++
			if err == nil || !strings.Contains(err.Error(), "declares 'marketplaces'") {
				t.Fatalf("case %d: declares=%v children=%v: error = %v", i, declares, children, err)
			}
			continue
		}
		resolved++
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if len(result.Deps) != len(reachable) {
			t.Fatalf("case %d: %d packages, want %d", i, len(result.Deps), len(reachable))
		}
	}
	if refused < 40 || resolved < 40 {
		t.Fatalf("the cases do not cover both outcomes: %d refused, %d resolved", refused, resolved)
	}
}
