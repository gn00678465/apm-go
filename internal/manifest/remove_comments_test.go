package manifest

import (
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestRemoveFromManifest_CommentsGoWithTheirEntry(t *testing.T) {
	const head = "name: demo\nversion: 1.0.0\n"
	packages := func(names ...string) func([]byte) ([]byte, error) {
		return func(src []byte) ([]byte, error) {
			doc, err := yamlcore.SafeLoad(src)
			if err != nil {
				return nil, err
			}
			ids := map[string]bool{}
			for _, n := range names {
				ref, err := ParseDepString(n)
				if err != nil {
					return nil, err
				}
				ids[ref.IdentityKey()] = true
			}
			out, _, err := RemovePackagesFromManifest(src, doc, ids)
			return out, err
		}
	}
	server := func(names ...string) func([]byte) ([]byte, error) {
		return func(src []byte) ([]byte, error) {
			doc, err := yamlcore.SafeLoad(src)
			if err != nil {
				return nil, err
			}
			set := map[string]bool{}
			for _, n := range names {
				set[n] = true
			}
			out, _, err := RemoveMCPServersFromManifest(src, doc, set)
			return out, err
		}
	}
	const deps = "dependencies:\n  apm:\n    # about one\n    - acme/one # first\n    # about two\n    - acme/two # second\n    # about three\n    - acme/three\n  # about mcp\n  mcp:\n    # about a\n    - a # srv a\n    # about b\n    - b # srv b\n"
	const dev = "# only for development\ndevDependencies:\n  # about the list\n  apm:\n    # about dev\n    - acme/dev\n# about scripts\nscripts: {}\n"
	for _, c := range []struct {
		name      string
		src       string
		remove    func([]byte) ([]byte, error)
		gone      []string
		wantEmpty string
	}{
		{"first package", deps + dev, packages("acme/one"), []string{"    # about one\n    - acme/one # first\n"}, ""},
		{"middle package", deps + dev, packages("acme/two"), []string{"    # about two\n    - acme/two # second\n"}, ""},
		{"last package", deps + dev, packages("acme/three"), []string{"    # about three\n    - acme/three\n"}, ""},
		{"two neighbours", deps + dev, packages("acme/one", "acme/two"), []string{"    # about one\n    - acme/one # first\n    # about two\n    - acme/two # second\n"}, ""},
		{"every package", deps + dev, packages("acme/one", "acme/two", "acme/three"), []string{"    # about one\n    - acme/one # first\n    # about two\n    - acme/two # second\n    # about three\n    - acme/three\n"}, "apm"},
		{"the only development package", deps + dev, packages("acme/dev"), []string{"# only for development\ndevDependencies:\n  # about the list\n  apm:\n    # about dev\n    - acme/dev\n"}, ""},
		{"a package of each section", deps + dev, packages("acme/dev", "acme/one"), []string{"# only for development\ndevDependencies:\n  # about the list\n  apm:\n    # about dev\n    - acme/dev\n", "    # about one\n    - acme/one # first\n"}, ""},
		{"first server", deps + dev, server("a"), []string{"    # about a\n    - a # srv a\n"}, ""},
		{"last server", deps + dev, server("b"), []string{"    # about b\n    - b # srv b\n"}, ""},
		{"every server", deps + dev, server("a", "b"), []string{"    # about a\n    - a # srv a\n    # about b\n    - b # srv b\n"}, "mcp"},
		{"a server that ends in a text with its blank lines", "dependencies:\n  mcp:\n    - name: a\n      command: |+\n        a\n\n      # KEEP\n\n    - b\n", server("a"), []string{"    - name: a\n      command: |+\n        a\n"}, ""},
		{"the last package, with such a text in a list of its own", "dependencies:\n  apm:\n    - acme/one\n    - git: acme/two\n      skills:\n        - >+\n          a\n\n\n        # KEEP\n  mcp: []\n", packages("acme/two"), []string{"    - git: acme/two\n      skills:\n        - >+\n          a\n"}, ""},
		{"a package with such a text before another field", "dependencies:\n  apm:\n    - git: acme/one\n      skills:\n        - |+\n          a\n\n      # in one\n      ref: x\n\n      # KEEP\n    - acme/two\n", packages("acme/one"), []string{"    - git: acme/one\n      skills:\n        - |+\n          a\n\n      # in one\n      ref: x\n"}, ""},
		{"a package of a list in brackets", "dependencies:\n  apm: [\n    # about one\n    acme/one, # first\n    # about two\n    acme/two # second\n  ] # closed\n", packages("acme/one"), []string{"    # about one\n    acme/one, # first\n"}, ""},
	} {
		for _, crlf := range []bool{false, true} {
			src, want := head+c.src, head+c.src
			for _, g := range c.gone {
				if strings.Count(want, g) != 1 {
					t.Fatalf("%s: %q is not once in the file", c.name, g)
				}
				want = strings.Replace(want, g, "", 1)
			}
			if c.wantEmpty != "" {
				want = strings.Replace(want, "  "+c.wantEmpty+":\n", "  "+c.wantEmpty+": []\n", 1)
			}
			if crlf {
				src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
			}
			got, err := c.remove([]byte(src))
			if err != nil || string(got) != want {
				t.Errorf("%s, CRLF %v: %v\ngot\n%s\nwant\n%s", c.name, crlf, err, got, want)
			}
		}
	}
}
