package marketplace

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestDeclarationNamesAreUniqueInAnyCaseProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 5))
	mixed := func(s string) string {
		b := []byte(s)
		for i := range b {
			if rng.IntN(2) == 0 {
				b[i] = strings.ToUpper(string(b[i]))[0]
			}
		}
		return string(b)
	}
	sources := []string{"acme/%s", "git.example/team/%s", "https://git.example/team/%s", "git@git.example:team/%s", "https://git.example/%s/marketplace.json"}
	refused := 0
	for i := range 400 {
		used := map[string]string{}
		duplicate := false
		text := "marketplaces:\n"
		for range 1 + rng.IntN(5) {
			name := fmt.Sprintf("m%d", rng.IntN(16))
			repo := fmt.Sprintf("r%d", rng.IntN(9))
			if _, seen := used[name]; seen {
				duplicate = true
			} else {
				used[name] = repo
			}
			text += "  - name: " + mixed(name) + "\n    source: " + fmt.Sprintf(sources[rng.IntN(len(sources))], repo) + "\n"
		}
		d, err := ParseDeclarations(declarationNode(t, text), nil)
		if duplicate {
			refused++
			if err == nil || !strings.Contains(err.Error(), "duplicate name") {
				t.Fatalf("case %d: error = %v\n%s", i, err, text)
			}
			continue
		}
		if err != nil {
			t.Fatalf("case %d: %v\n%s", i, err, text)
		}
		for name, repo := range used {
			spelled := mixed(name)
			if err := d.RequireDeclared(spelled); err != nil {
				t.Fatalf("case %d: %v", i, err)
			}
			if found := d.find(spelled); found == nil || !strings.Contains(SourceOrigin(found.source), repo) {
				t.Fatalf("case %d: %s is %+v, want the source with %s\n%s", i, spelled, found, repo, text)
			}
		}
		for _, absent := range []string{"m99", "m", "shop", ""} {
			if d.RequireDeclared(absent) == nil {
				t.Fatalf("case %d: %q is not declared\n%s", i, absent, text)
			}
		}
	}
	if refused < 40 || refused > 360 {
		t.Fatalf("%d of 400 cases have a duplicate name", refused)
	}
}
