package localbundle

import (
	"slices"
	"testing"
)

func TestRetiredPrimitiveFiles_CollidingSources(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{
		"agents/a.agent.md": "---\nname: a\ndescription: first\n---\nfirst\n",
		"agents/a.md":       "---\nname: a\ndescription: second\n---\nsecond\n",
	})
	targets := []string{"claude"}
	earlier := EarlierFiles(bundleDir, nil, targets)
	res := integrate(t, bundleDir, t.TempDir(), Options{}, targets...)
	recorded := []string{".claude/agents/a.agent.md", ".claude/agents/a.md"}
	got := res.RetiredPrimitiveFiles(earlier, recorded)
	want := []string{".claude/agents/a.agent.md"}
	if !slices.Equal(got, want) {
		t.Errorf("retired primitives = %v, want %v (diags=%v)", got, want, res.Diags)
	}
}
