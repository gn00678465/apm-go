package resolver

import (
	"fmt"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestRegistryRangeProperty(t *testing.T) {
	for i := 1; i <= 12; i++ {
		want := fmt.Sprintf("1.%d.1", i)
		specs := []string{"^1.0.0", fmt.Sprintf("~1.%d.0", i)}
		versions := []string{"1.20.0", want, fmt.Sprintf("1.%d.0", i), "2.0.0"}
		cfg := ResolverConfig{RegistryVersions: func(*manifest.DependencyReference) (string, []string, error) { return "r", versions, nil }}
		for j := 0; j < 2; j++ {
			root := &manifest.Manifest{}
			for _, spec := range specs {
				root.ParsedDeps = append(root.ParsedDeps, &manifest.DependencyReference{Source: "registry", RepoURL: "acme/lib", Reference: spec})
			}
			result, err := Resolve(root, nil, nil, &propertyLoader{}, cfg)
			if err != nil || len(result.Deps) != 1 || result.Deps[0].ResolvedRef != want {
				t.Fatalf("%v: %+v %v", specs, result, err)
			}
			specs[0], specs[1] = specs[1], specs[0]
		}
	}
}
