package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectAtHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeCompileFile(t, root, "gitconfig", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	setTestHome(t, proj)
	t.Chdir(proj)
	return proj
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestProjectAtHome_UninstallKeepsTheUsersConfigDir(t *testing.T) {
	proj := projectAtHome(t)
	const rel = ".config/opencode/agents/a.md"
	writeCompileFile(t, proj, rel, "abc")
	writeCompileFile(t, proj, "apm.yml", "name: p\nversion: 1.0.0\ndependencies:\n  apm: [acme/pkg]\n")
	writeCompileFile(t, proj, "apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n- repo_url: acme/pkg\n  name: pkg\n  version: 1.0.0\n  package_type: apm_package\n  deployed_files: ["+rel+"]\n  deployed_file_hashes:\n    "+rel+": sha256:"+sha256Hex("abc")+"\n")
	stdout, stderr, code := runCompileCLI(t, "uninstall", "acme/pkg")
	if code != 0 || !strings.Contains(stdout, "Cleaned 1 stale file from acme/pkg") {
		t.Fatalf("exit %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	assertNoFile(t, filepath.Join(proj, filepath.FromSlash(rel)))
	if info, err := os.Stat(filepath.Join(proj, ".config")); err != nil || !info.IsDir() {
		t.Errorf("~/.config removed by the cleanup of empty parents (err %v)", err)
	}
}

func TestProjectInstall_OldLockRecordingCopilotUserMCPConfig(t *testing.T) {
	for _, atHome := range []bool{false, true} {
		name := "project"
		if atHome {
			name = "project at HOME"
		}
		t.Run(name, func(t *testing.T) {
			var proj string
			if atHome {
				proj = projectAtHome(t)
			} else {
				proj = newI125Scope(t).proj
			}
			writeCompileFile(t, proj, ".apm/agents/test.agent.md", "---\ndescription: test\n---\ntest\n")
			writeCompileFile(t, proj, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n")
			if stdout, _, code := runCompileCLI(t, "install"); code != 0 {
				t.Fatalf("first install: exit %d, stdout:\n%s", code, stdout)
			}
			const mcp = ".copilot/mcp-config.json"
			writeCompileFile(t, proj, mcp, "{}")
			writeCompileFile(t, proj, "apm.lock.yaml", "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files: ["+mcp+"]\nlocal_deployed_file_hashes:\n  "+mcp+": sha256:"+sha256Hex("{}")+"\n")
			if stdout, _, code := runCompileCLI(t, "install"); code != 0 {
				t.Fatalf("second install: exit %d, stdout:\n%s", code, stdout)
			}
			if lock := readFileString(t, filepath.Join(proj, "apm.lock.yaml")); strings.Contains(lock, "copilot") {
				t.Errorf("the lock records the shared MCP config %s:\n%s", mcp, lock)
			}
			if got := readFileString(t, filepath.Join(proj, filepath.FromSlash(mcp))); got != "{}" {
				t.Errorf("%s = %q, want it left as it was", mcp, got)
			}
		})
	}
}
