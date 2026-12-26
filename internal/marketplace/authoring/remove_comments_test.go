package authoring

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemovePackage_CommentsGoWithTheirEntry(t *testing.T) {
	const head = "name: demo\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: acme\n"
	const block = "  packages: # ours\n    # about foo\n    - name: foo # first\n      source: ./pkgs/foo\n    # about bar\n    - name: bar\n      source: ./pkgs/bar\n# about scripts\nscripts: {}\n"
	const flow = "  packages: [\n    # about foo\n    {name: foo, source: ./pkgs/foo}, # first\n    # about bar\n    {name: bar, source: ./pkgs/bar}\n  ]\n"
	const only = "  packages: # ours\n    # about foo\n    - name: foo\n      source: ./pkgs/foo\n# about scripts\nscripts: {}\n"
	for _, c := range []struct{ name, src, pkg, want string }{
		{"first", block, "foo", "  packages: # ours\n    # about bar\n    - name: bar\n      source: ./pkgs/bar\n# about scripts\nscripts: {}\n"},
		{"last", block, "bar", "  packages: # ours\n    # about foo\n    - name: foo # first\n      source: ./pkgs/foo\n# about scripts\nscripts: {}\n"},
		{"only", only, "foo", "  packages: [] # ours\n# about scripts\nscripts: {}\n"},
		{"first in brackets", flow, "foo", "  packages: [\n    # about bar\n    {name: bar, source: ./pkgs/bar}\n  ]\n"},
	} {
		for _, crlf := range []bool{false, true} {
			src, want := head+c.src, head+c.want
			if crlf {
				src, want = strings.ReplaceAll(src, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")
			}
			dir := t.TempDir()
			writeFile(t, dir, "apm.yml", src)
			if _, err := RemovePackage(dir, c.pkg); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
			if err != nil || string(got) != want {
				t.Errorf("%s, CRLF %v: %v\ngot\n%s\nwant\n%s", c.name, crlf, err, got, want)
			}
		}
	}
}
