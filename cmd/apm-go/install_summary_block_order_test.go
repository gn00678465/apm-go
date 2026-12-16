package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// Issue #47: the summary prints one block per dependency and one for local
// content. Their order is the resolver's order with local content last.

const summaryOrderRuns = 20

// summaryBlockLabels returns the label of each summary block in out, in
// printed order. A dependency's block is headed by the path apm.yml declares
// it with; the label here is its lock key, _local/<directory name>.
func summaryBlockLabels(out string) []string {
	var labels []string
	for _, line := range strings.Split(out, "\n") {
		label, ok := strings.CutPrefix(strings.TrimSpace(line), "+ ")
		if !ok || !strings.HasSuffix(label, " (local)") {
			continue
		}
		if !strings.HasPrefix(label, "<project root>") {
			label = "_local/" + filepath.Base(strings.TrimSuffix(label, " (local)"))
		}
		labels = append(labels, label)
	}
	return labels
}

func assertSummaryBlockOrder(t *testing.T, run int, out string, want []string) {
	t.Helper()
	if got := summaryBlockLabels(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("run %d: summary blocks = %q, want %q\n%s", run, got, want, out)
	}
}

func summaryOrderSkill(name string) string {
	return "---\nname: " + name + "\ndescription: d\n---\nskill\n"
}

func TestInstall_SummaryBlockOrder_DependencyThenLocalContent(t *testing.T) {
	manifestYAML := "name: p\nversion: 1.0.0\ntargets:\n  - claude\ndependencies:\n  apm:\n    - ./vendor/dep\n  mcp: []\n"
	staleCleanupProject(t, manifestYAML, map[string]string{
		".apm/skills/L1/SKILL.md":            summaryOrderSkill("L1"),
		"vendor/dep/apm.yml":                 "name: dep\nversion: 1.0.0\n",
		"vendor/dep/.apm/skills/s1/SKILL.md": summaryOrderSkill("s1"),
	})
	want := []string{"_local/dep", "<project root> (local)"}

	for i := 0; i <= summaryOrderRuns; i++ {
		assertSummaryBlockOrder(t, i, staleCleanupInstall(t, ""), want)
	}
}

func TestInstall_SummaryBlockOrder_DependenciesInDeclaredOrder(t *testing.T) {
	manifestYAML := "name: p\nversion: 1.0.0\ntargets:\n  - claude\ndependencies:\n  apm:\n" +
		"    - ./vendor/zeta\n    - ./vendor/alpha\n    - ./vendor/mid\n  mcp: []\n"
	files := map[string]string{".apm/skills/L1/SKILL.md": summaryOrderSkill("L1")}
	for _, name := range []string{"zeta", "alpha", "mid"} {
		files["vendor/"+name+"/apm.yml"] = "name: " + name + "\nversion: 1.0.0\n"
		files["vendor/"+name+"/.apm/skills/s-"+name+"/SKILL.md"] = summaryOrderSkill("s-" + name)
	}
	staleCleanupProject(t, manifestYAML, files)
	want := []string{"_local/zeta", "_local/alpha", "_local/mid", "<project root> (local)"}

	for i := 0; i <= summaryOrderRuns; i++ {
		assertSummaryBlockOrder(t, i, staleCleanupInstall(t, ""), want)
	}
}
