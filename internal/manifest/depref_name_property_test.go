package manifest

import (
	"math/rand"
	"sort"
	"strings"
	"testing"
)

type nameFormAlias struct {
	text, want string
	ok         bool
}

var nameFormAliases = []nameFormAlias{
	{"ghs", "ghs", true},
	{"my.pkg_v2-x", "my.pkg_v2-x", true},
	{"' ghs '", "ghs", true},
	{"A1", "A1", true},
	{"other/pkg", "", false},
	{"\"..\"", "", false},
	{".", "", false},
	{"'a b'", "", false},
	{"'  '", "", false},
	{"12", "", false},
	{"'..\\x'", "", false},
}

var nameFormExtraFields = []string{"ref", "reff", "path", "version", "targets", "type", "allow_insecure", "registry", "foo", "Name", "ALIAS", "skill", "skills"}

func TestParseDepDict_NameFormProperty(t *testing.T) {
	r := rand.New(rand.NewSource(166))
	for i := 0; i < 3000; i++ {
		lines := []string{"name: github/gh-stack"}
		var alias *nameFormAlias
		if r.Intn(2) == 0 {
			a := nameFormAliases[r.Intn(len(nameFormAliases))]
			alias = &a
			lines = append(lines, "alias: "+a.text)
		}
		var extra []string
		for _, f := range nameFormExtraFields {
			if r.Intn(5) == 0 {
				extra = append(extra, f)
				lines = append(lines, f+": v1")
			}
		}
		r.Shuffle(len(lines), func(a, b int) { lines[a], lines[b] = lines[b], lines[a] })
		src := strings.Join(lines, "\n") + "\n"

		d, err := parseEntry(t, src)

		hasSkills := false
		var unknown []string
		for _, f := range extra {
			if f == "skills" {
				hasSkills = true
			}
			unknown = append(unknown, f)
		}
		sort.Strings(unknown)
		switch {
		case hasSkills:
			if err == nil || !strings.HasSuffix(err.Error(), "'skills' is only supported for git dependencies") {
				t.Fatalf("%q: error %v, want the skills refusal: a name: entry with skills is refused before any other field is looked at", src, err)
			}
		case len(unknown) > 0:
			want := "dependency entry 0: Unsupported field(s) for name dependency: '" + strings.Join(unknown, "', '") + "'"
			if err == nil || err.Error() != want {
				t.Fatalf("%q: error %v, want %s: a name: entry takes no field but name and alias", src, err, want)
			}
		case alias != nil && !alias.ok:
			if err == nil {
				t.Fatalf("%q: taken with alias %q: an alias that is not one directory name is refused", src, d.Alias)
			}
		default:
			if err != nil {
				t.Fatalf("%q: %v: a name: entry with only name and a valid alias is taken", src, err)
			}
			want := ""
			if alias != nil {
				want = alias.want
			}
			if d.Alias != want || d.RepoURL != "github/gh-stack" {
				t.Fatalf("%q: repo %q alias %q, want github/gh-stack %q", src, d.RepoURL, d.Alias, want)
			}
		}
	}
}
