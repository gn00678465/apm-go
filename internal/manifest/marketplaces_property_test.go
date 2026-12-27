package manifest

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestMarketplacesKeyIsSeenWhateverItsValueProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 4))
	values := []string{"", " null", " ~", " []", " {}", " 7", " text", "\n  - name: shop\n    source: a/b", "\n  shop: a/b", " ''"}
	others := []string{"version: 1.0.0\n", "dependencies:\n  apm: []\n", "x-marketplaces: [a]\n", "marketplace:\n  owner:\n    name: o\n", "description: 'marketplaces: []'\n"}
	for i := range 400 {
		parts := []string{"name: '" + strings.Repeat("é漢a", 1+rng.IntN(3)) + "'\n"}
		for _, o := range others {
			if o == others[0] || rng.IntN(2) == 0 {
				parts = append(parts, o)
			}
		}
		declares := rng.IntN(2) == 0
		if declares {
			parts = append(parts, "marketplaces:"+values[rng.IntN(len(values))]+"\n")
		}
		rng.Shuffle(len(parts), func(a, b int) { parts[a], parts[b] = parts[b], parts[a] })
		text := strings.Join(parts, "")
		node, err := yamlcore.SafeLoad([]byte(text))
		if err != nil {
			t.Fatalf("case %d: %v\n%s", i, err, text)
		}
		m, _, err := ParseManifest(node)
		if err != nil {
			t.Fatalf("case %d: %v\n%s", i, err, text)
		}
		refusal := m.RefuseDependencyMarketplaces()
		if (refusal != nil) != declares {
			t.Fatalf("case %d: refusal = %v, declares = %v\n%s", i, refusal, declares, text)
		}
		if refusal != nil && strings.ContainsFunc(refusal.Error(), func(r rune) bool { return r > 0x7e }) {
			t.Fatalf("case %d: %q is not printable ASCII", i, refusal)
		}
	}
}
