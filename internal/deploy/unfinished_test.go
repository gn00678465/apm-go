package deploy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
)

func TestRun_FailureAfterTheFirstWriteReportsTheFilesWritten(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	agent := func(name string) string { return "---\nname: " + name + "\ndescription: d\n---\nbody\n" }
	for rel, content := range map[string]string{
		"apm_modules/_local/a/apm.yml":                  "name: a\nversion: 1.0.0\n",
		"apm_modules/_local/a/.apm/agents/one.agent.md": agent("one"),
		"apm_modules/_local/b/apm.yml":                  "name: b\nversion: 1.0.0\n",
		"apm_modules/_local/b/.apm/agents/two.agent.md": agent("two"),
		".agents/plugins/b/plugin.json/not-a-file":      "",
	} {
		if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rel, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dep := func(name string) *manifest.DependencyReference {
		return &manifest.DependencyReference{RepoURL: "_local/" + name, IsLocal: true, LocalPath: "./" + name, Source: "local"}
	}
	m := &manifest.Manifest{Name: "p", Version: "1.0.0", ParsedDeps: []*manifest.DependencyReference{dep("a"), dep("b")},
		MCPServers: []*manifest.MCPDependency{{Name: "srv", Registry: false, Transport: "stdio", Command: "echo"}}}
	result := &resolver.ResolutionResult{Deps: []resolver.ResolvedDep{{Key: "_local/a", RepoURL: "_local/a"}, {Key: "_local/b", RepoURL: "_local/b"}}}

	got, err := Run([]string{"antigravity"}, ".", m, result, nil, "", nil)

	if err != nil || got == nil || got.Unfinished == nil || got.MCPFailure != nil {
		t.Fatalf("Run = %+v, %v, want a result with Unfinished alone set", got, err)
	}
	for key, want := range map[string][]string{
		"_local/a": {".agents/plugins/a/agents/one/agent.md", ".agents/plugins/a/plugin.json"},
		"_local/b": {".agents/plugins/b/agents/two/agent.md"},
	} {
		if dr := got.PerDep[key]; dr == nil || !slices.Equal(dr.Files, want) || len(dr.Hashes) != len(want) {
			t.Errorf("PerDep[%s] = %+v, want the files written, %v, with their hashes", key, dr, want)
		}
	}
	if !got.FailedBuckets["_local/b"] || got.FailedBuckets["_local/a"] {
		t.Errorf("FailedBuckets = %v, want the package with no plugin.json alone", got.FailedBuckets)
	}
	if _, err := os.Stat(".agents/mcp_config.json"); !os.IsNotExist(err) {
		t.Errorf("the MCP config was written after the deploy failed (stat: %v)", err)
	}
}
