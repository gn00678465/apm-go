package authoring

import (
	"fmt"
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
		{"a comment between its fields", "  packages:\n    - name: b\n      source: ./b\n    - name: a\n      source: ./a\n    # inner\n      description: only-a\n", "a", "  packages:\n    - name: b\n      source: ./b\n"},
		{"a comment after its first field", "  packages:\n    - name: a\n    # inner\n      source: ./a\n    - name: b\n      source: ./b\n", "a", "  packages:\n    - name: b\n      source: ./b\n"},
		{"a deep comment after a blank line", "  packages:\n    - name: a\n      source: ./a\n\n      # list note\n\n    - name: b\n      source: ./b\n", "a", "  packages:\n\n      # list note\n\n    - name: b\n      source: ./b\n"},
		{"a deep comment after a text that keeps its blank lines", "  packages:\n    - name: a\n      source: ./a\n      description: |+\n        hi\n\n      # KEEP\n\n    - name: b\n      source: ./b\n", "a", "  packages:\n\n      # KEEP\n\n    - name: b\n      source: ./b\n"},
		{"the same text in the last entry", "  packages:\n    - name: b\n      source: ./b\n    - name: a\n      source: ./a\n      description: >+\n        hi\n\n      # KEEP\n", "a", "  packages:\n    - name: b\n      source: ./b\n\n      # KEEP\n"},
		{"braces on two lines", "  packages:\n    - {name: a,\n    source: ./a}\n    - name: b\n      source: ./b\n", "a", "  packages:\n    - name: b\n      source: ./b\n"},
		{"a text on two lines", "  packages:\n    - name: a\n      source: ./a\n      description: |-\n        first\n    # inner\n      version: 1.0.0\n    - name: b\n      source: ./b\n", "a", "  packages:\n    - name: b\n      source: ./b\n"},
		{"a comma on its own line", "  packages: [\n    {name: a, source: ./a} # a\n    ,\n    # KEEP B\n\n    # b\n    {name: b, source: ./b}\n  ]\n", "a", "  packages: [\n    # KEEP B\n\n    # b\n    {name: b, source: ./b}\n  ]\n"},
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

func TestPackageEdits_ANoteBelowATextThatKeepsItsBlankLinesStays(t *testing.T) {
	const entry = "  - name: a\n    source: ./pkgs/a\n    description: |+\n      hi\n"
	const note = "\n    # KEEP\n"
	const other = "\n  - name: b\n    source: ./pkgs/b\n"
	for _, file := range []struct{ name, head string }{
		{"apm.yml", "name: demo\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: acme\n  packages:\n"},
		{"marketplace.yml", "name: demo\ndescription: d\nversion: 1.0.0\nowner:\n  name: acme\npackages:\n"},
	} {
		for _, edit := range []struct {
			name, src, want string
			run             func(dir string) error
		}{
			{"remove", entry + note + other, note + other, func(dir string) error { _, err := RemovePackage(dir, "a"); return err }},
			{"set", entry + note + other, "  - name: a\n    source: ./pkgs/a\n    description: |+\n      hi\n\n    tags: [x]\n" + note + other, func(dir string) error {
				_, err := SetPackage(dir, "a", SetOptions{Tags: []string{"x"}}, nil)
				return err
			}},
			{"add", entry + note, entry + "\n  - name: c\n    source: ./pkgs/c\n" + note, func(dir string) error {
				_, _, err := AddPackage(dir, "./pkgs/c", AddOptions{}, nil)
				return err
			}},
		} {
			for _, crlf := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, CRLF %v", file.name, edit.name, crlf), func(t *testing.T) {
					text := func(packages string) string {
						if file.name == "apm.yml" {
							packages = strings.ReplaceAll("\n"+packages, "\n  ", "\n    ")[1:]
						}
						if crlf {
							return strings.ReplaceAll(file.head+packages, "\n", "\r\n")
						}
						return file.head + packages
					}
					dir := t.TempDir()
					writeFile(t, dir, file.name, text(edit.src))
					if err := os.MkdirAll(filepath.Join(dir, "pkgs", "c"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := edit.run(dir); err != nil {
						t.Fatal(err)
					}
					got, err := os.ReadFile(filepath.Join(dir, file.name))
					if err != nil {
						t.Fatal(err)
					}
					if string(got) != text(edit.want) {
						t.Errorf("got\n%s\nwant\n%s", got, text(edit.want))
					}
				})
			}
		}
	}
}

func TestSetPackage_KeepsTheFieldsBelowAComment(t *testing.T) {
	const head = "name: demo\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: acme\n  packages:\n"
	const item = "    - name: a\n      source: ./pkgs/a\n    # inner\n      description: only-a\n"
	const other = "\n      # list note\n\n    - {name: b,\n     source: ./pkgs/b}\n"
	const tail = "# about scripts\nscripts: {}\n"
	dir := t.TempDir()
	writeFile(t, dir, "apm.yml", head+item+other+tail)
	if _, err := SetPackage(dir, "a", SetOptions{Tags: []string{"x"}}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.HasPrefix(text, head+"    - name: a\n") || !strings.HasSuffix(text, other+tail) || strings.Count(text, "only-a") != 1 || !strings.Contains(text, "tags:") {
		t.Errorf("after set:\n%s", text)
	}
}

func TestPackageEdits_AListInBracketsKeepsItsComments(t *testing.T) {
	const src = "name: demo\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: acme\n  packages: [ # open\n    {name: a, source: ./pkgs/a}, # about a\n    # about b\n    {name: b, source: ./pkgs/b}\n    # last\n  ] # closed\n"
	for name, edit := range map[string]func(dir string) error{
		"set": func(dir string) error {
			_, err := SetPackage(dir, "b", SetOptions{Tags: []string{"x"}}, nil)
			return err
		},
		"add": func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "pkgs", "c"), 0o755); err != nil {
				return err
			}
			_, _, err := AddPackage(dir, "./pkgs/c", AddOptions{}, nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "apm.yml", src)
			if err := edit(dir); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
			if err != nil {
				t.Fatal(err)
			}
			for _, comment := range []string{"# open", "# about a", "# about b", "# last", "# closed"} {
				if strings.Count(string(got), comment+"\n") != 1 {
					t.Errorf("%q is not there once:\n%s", comment, got)
				}
			}
		})
	}
}

func TestEditPackages_AListWithATagKeepsItsLayout(t *testing.T) {
	const (
		head = "---\nname: demo\nversion: 1.0.0\nmarketplace: !!map\n  owner:\n    name: acme\n  packages: !!seq # tagged\n"
		a    = "    # about a\n    - !!map\n      name: a\n      source: ./pkgs/a\n"
		b    = "    # about b\n    - ? name\n      : b\n      source: !!str ./pkgs/b\n"
		tail = "...\n# after\n"
	)
	version := "^2.0.0"
	for name, tc := range map[string]struct {
		edit func(dir string) error
		want string
	}{
		"remove": {func(dir string) error { _, err := RemovePackage(dir, "a"); return err }, head + b + tail},
		"set": {func(dir string) error {
			_, err := SetPackage(dir, "a", SetOptions{Version: &version}, nil)
			return err
		}, head + "    # about a\n    - name: a\n      source: ./pkgs/a\n      version: ^2.0.0\n" + b + tail},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "apm.yml", head+a+b+tail)
			if err := tc.edit(dir); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("apm.yml =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
