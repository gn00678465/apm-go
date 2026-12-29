package authoring

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetPackage_PreservesInsideAndTailComments(t *testing.T) {
	dir := t.TempDir()
	for _, pkg := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, pkg), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := strings.Join([]string{
		"name: p",
		"version: 1.0.0",
		"marketplace:",
		"  description: d",
		"  owner:",
		"    name: o",
		"  packages:",
		"    # above a",
		"    - name: a",
		"      # inside a",
		"      source: ./a    # tail a",
		"",
		"    # above b",
		"    - name: b",
		"      # inside b",
		"      source: ./b    # tail b",
		"    # end of list",
		"",
	}, "\n")
	writeFile(t, dir, "apm.yml", before)

	if _, err := SetPackage(dir, "a", SetOptions{Tags: []string{"x"}}, panicLister{}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(after)
	for _, want := range []string{
		"# above a",
		"# inside a",
		"# tail a",
		"# above b",
		"# inside b",
		"# tail b",
		"# end of list",
		"tags: [x]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, c := range []string{"# above a", "# inside a", "# tail a", "# above b", "# inside b", "# tail b", "# end of list"} {
		if got := strings.Count(out, c); got != 1 {
			t.Errorf("comment %q appeared %d times, want 1:\n%s", c, got, out)
		}
	}
}

func TestSetPackage_PreservesRemovedFieldComment(t *testing.T) {
	dir := t.TempDir()
	before := strings.Join([]string{
		"name: p",
		"version: 1.0.0",
		"marketplace:",
		"  description: d",
		"  owner:",
		"    name: o",
		"  packages:",
		"    - name: a",
		"      source: owner/a",
		"      # old ref note",
		"      ref: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa    # pinned commit",
		"    # end",
		"",
	}, "\n")
	writeFile(t, dir, "apm.yml", before)

	ver := "^2.0.0"
	if _, err := SetPackage(dir, "a", SetOptions{Version: &ver}, panicLister{}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(after)
	for _, want := range []string{"# old ref note", "# pinned commit", "# end", `version: ^2.0.0`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestSetPackage_PreservesFlowMappingTrailingComment(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := strings.Join([]string{
		"name: p",
		"version: 1.0.0",
		"marketplace:",
		"  description: d",
		"  owner: {name: o}",
		"  packages:",
		"    - {name: a, source: ./a} # keep",
		"",
	}, "\n")
	writeFile(t, dir, "apm.yml", before)

	if _, err := SetPackage(dir, "a", SetOptions{Tags: []string{"x"}}, panicLister{}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(after)
	if !strings.Contains(out, "tags: [x]") {
		t.Errorf("missing tags: [x] in:\n%s", out)
	}
	if got := strings.Count(out, "# keep"); got != 1 {
		t.Errorf("comment # keep appeared %d times, want 1:\n%s", got, out)
	}
}
