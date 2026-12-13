package deploy

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type agyFieldVariant struct {
	line string
	set  bool
}

var agyNameVariants = []agyFieldVariant{
	{"", false},
	{"name: x", true},
	{"name:", false},
	{`name: ""`, false},
	{"name: ~", false},
	{"name: null", false},
	{"name: 123", true},
	{`name: "   "`, true},
	{"name: 'a: b'", true},
}

var agyDescVariants = []agyFieldVariant{
	{"", false},
	{"description: d", true},
	{"description:", false},
	{"description: ''", false},
	{"description: ~", false},
	{"description: 5", true},
	{"description: yes", true},
	{"description: |\n  two\n  lines", true},
}

func TestAntigravityAgentNotes_PropertyMatchesAgyModel(t *testing.T) {
	rng := rand.New(rand.NewSource(20261214))
	pick := func(xs ...string) string { return xs[rng.Intn(len(xs))] }
	src := filepath.Join(t.TempDir(), "agent.md")
	for i := 0; i < 1000; i++ {
		nl := pick("\n", "\r\n")
		prefix := pick("", "\ufeff") + pick("", "\n", "  \n\t", "\r\n", " ")
		body := pick("body"+nl, "", "# heading"+nl+"---"+nl+"more"+nl)
		var content, want string
		switch rng.Intn(6) {
		case 0:
			content = prefix + pick("just text", "--- x", "----", "hello"+nl+"---") + nl + body
			want = agyNoFM
		case 1:
			content = prefix + "---" + nl + "name: x" + nl + "description: d" + nl + "body" + nl
			want = agyNoFM
		case 2:
			content = prefix + "---" + nl + pick("", "  ", "\t") + nl + pick("---", " --- ") + nl + body
			want = agyNoFM
		default:
			name := agyNameVariants[rng.Intn(len(agyNameVariants))]
			desc := agyDescVariants[rng.Intn(len(agyDescVariants))]
			extra := pick("", "foo: bar", "# comment")
			var lines []string
			for _, l := range []string{name.line, desc.line, extra} {
				if l != "" {
					lines = append(lines, strings.ReplaceAll(l, "\n", nl))
				}
			}
			if rng.Intn(2) == 0 {
				for a, b := 0, len(lines)-1; a < b; a, b = a+1, b-1 {
					lines[a], lines[b] = lines[b], lines[a]
				}
			}
			closing := pick("---", "  ---", "---\t")
			if len(lines) == 0 {
				content = prefix + pick("---", "--- ") + nl + closing + nl + body
				want = agyNoFM
				break
			}
			content = prefix + pick("---", "--- ") + nl + strings.Join(lines, nl) + nl + closing
			if body != "" || rng.Intn(2) == 0 {
				content += nl + body
			}
			switch {
			case name.set && desc.set:
				want = ""
			case !name.set && !desc.set:
				want = agyNoBoth
			case !name.set:
				want = agyNoName
			default:
				want = agyNoDesc
			}
		}
		if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		notes := antigravityAgentNotes(src, "a.md", "p")
		var got string
		switch len(notes) {
		case 0:
		case 1:
			got = strings.TrimPrefix(notes[0].Text, "Antigravity agent 'p/a.md'")
		default:
			t.Fatalf("%q: %d notes, want at most one", content, len(notes))
		}
		if got != want {
			t.Fatalf("an agent agy would %s got %q for %q", map[bool]string{true: "load", false: "skip"}[want == ""], got, content)
		}
	}
}
