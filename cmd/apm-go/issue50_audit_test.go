package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localSkillProject deploys three files (one rule, SKILL.md, extra.txt) and
// the lock also lists the skill's directory; both audits count the files.
func TestAuditContent_SkillDirectoryIsNotCountedAsFile(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install")

	if out := mustRunCLI(t, "audit"); !strings.Contains(out, "3 deployed files verified") {
		t.Errorf("audit stdout = %q, want it to report 3 deployed files", out)
	}
	const want = " + audit --content: 3 file(s) scanned, no hidden characters\n"
	if out := mustRunCLI(t, "audit", "--content"); out != want {
		t.Errorf("audit --content stdout = %q, want %q", out, want)
	}
}

func TestInstallMCP_MalformedMCPJSON_RefusedAndKept(t *testing.T) {
	const content = "{not json"
	dir := chdirTemp(t)
	writeCompileFile(t, dir, "apm.yml", "name: proj\nversion: 1.0.0\n")
	writeCompileFile(t, dir, ".mcp.json", content)

	stdout, stderr, exitCode := runCompileCLI(t, "install", "--mcp", "one", "--target", "claude", "--", "npx")

	var v any
	want := " ! write mcp config for claude failed: existing .mcp.json is not valid, refusing to overwrite: " +
		json.Unmarshal([]byte(content), &v).Error() + "\n" +
		" ! MCP server \"one\" declared in apm.yml but not deployed to any target; see diagnostics above\n"
	if stdout != want || stderr != "" || exitCode != 0 {
		t.Errorf("stdout = %q, stderr = %q, exit = %d; want stdout %q, empty stderr, exit 0", stdout, stderr, exitCode, want)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil || string(got) != content {
		t.Errorf(".mcp.json = %q, %v; want it unchanged", got, err)
	}
}
