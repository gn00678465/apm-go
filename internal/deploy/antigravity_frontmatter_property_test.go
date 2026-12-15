package deploy

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type agyFieldVariant struct {
	line   string
	set    bool
	lastLF bool
}

var agyNameVariants = []agyFieldVariant{
	{"", false, false},
	{"name: x", true, true},
	{"name:", false, false},
	{`name: ""`, false, false},
	{"name: ~", false, false},
	{"name: null", false, false},
	{"name: 123", true, true},
	{`name: "   "`, true, true},
	{"name: 'a: b'", true, true},
	{"name: |+\n  ", true, false},
	{"name: >+\n   ", true, false},
	{"name: |+\n  hi", true, true},
	{"name: >+\n", true, false},
}

var agyDescVariants = []agyFieldVariant{
	{"", false, false},
	{"description: d", true, true},
	{"description:", false, false},
	{"description: ''", false, false},
	{"description: ~", false, false},
	{"description: 5", true, true},
	{"description: yes", true, true},
	{"description: |\n  two\n  lines", true, true},
	{"description: |+\n  ", true, false},
	{"description: |2+\n  ", true, false},
	{"description: |2+\n    ", true, true},
	{"description: |+\n\n  ", true, true},
	{"description: |\n  ", false, false},
	{"description: |+\n", true, false},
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
		switch rng.Intn(7) {
		case 0:
			content = prefix + pick("just text", "--- x", "----", "hello"+nl+"---") + nl + body
			want = agyNoFM
		case 1:
			content = prefix + "---" + nl + "name: x" + nl + "description: d" + nl + "body" + nl
			want = agyNoFM
		case 2:
			content = prefix + "---" + nl + pick("", "  ", "\t") + nl + pick("---", " --- ") + nl + body
			want = agyNoFM
		case 3:
			content = prefix + "---" + nl + pick("null", "~", "Null") + nl + pick("---", "  ---") + nl + body
			want = agyNoBoth
		default:
			name := agyNameVariants[rng.Intn(len(agyNameVariants))]
			desc := agyDescVariants[rng.Intn(len(agyDescVariants))]
			extra := pick("", "foo: bar", "# comment", " # comment", "foo: 1\nfoo: 2")
			tail := pick("", "", " ", "  ")
			var parts []agyFieldVariant
			for _, v := range []agyFieldVariant{name, desc, {extra, true, true}} {
				if v.line != "" {
					parts = append(parts, v)
				}
			}
			if rng.Intn(2) == 0 {
				for a, b := 0, len(parts)-1; a < b; a, b = a+1, b-1 {
					parts[a], parts[b] = parts[b], parts[a]
				}
			}
			var lines []string
			for _, v := range parts {
				lines = append(lines, strings.ReplaceAll(v.line, "\n", nl))
			}
			valueSet := func(v agyFieldVariant) bool {
				if nl == "\n" && tail == "" && len(parts) > 0 && parts[len(parts)-1].line == v.line {
					return v.lastLF
				}
				return v.set
			}
			closing := pick("---", "  ---", "---\t")
			if len(lines) == 0 {
				content = prefix + pick("---", "--- ") + nl + closing + nl + body
				want = agyNoFM
				break
			}
			if tail != "" {
				lines = append(lines, tail)
			}
			lead := ""
			if rng.Intn(3) == 0 {
				lead = pick("----", "--- x", "---x", "---- title", "-----------") + nl
				for n := rng.Intn(3); n > 0; n-- {
					lead += pick("", "# Title", "some text", "x: 1", "name: other", "...") + nl
				}
			}
			content = prefix + lead + pick("---", "--- ") + nl + strings.Join(lines, nl) + nl + closing
			if body != "" || rng.Intn(2) == 0 {
				content += nl + body
			}
			nameSet, descSet := valueSet(name), valueSet(desc)
			switch {
			case strings.Contains(extra, "foo: 2"), nameSet && descSet:
				want = ""
			case !nameSet && !descSet:
				want = agyNoBoth
			case !nameSet:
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
			t.Fatalf("note %q, want %q, for %q", got, want, content)
		}
	}
}
