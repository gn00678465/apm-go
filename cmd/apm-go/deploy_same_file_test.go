package main

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func sameFileCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, stderr, code := runCompileCLI(t, args...)
	if code != 0 {
		t.Fatalf("%v exit %d: %s%s", args, code, out, stderr)
	}
	return out + stderr
}

func TestSameContentAdopted(t *testing.T) {
	files := map[string]string{}
	unmanagedPackage("claude, opencode, codex", files)
	files["m/.apm/commands/raw.md"] = "raw\rbody\n"
	summaryProject(t, files)
	sameFileCLI(t, "install")
	for _, cmd := range []string{"install", "update"} {
		if err := os.Remove("apm.lock.yaml"); err != nil {
			t.Fatal(err)
		}
		out := sameFileCLI(t, cmd)
		if strings.Contains(out, "skipped") || !strings.Contains(out, "4 commands adopted") {
			t.Errorf("%s", out)
		}
		for _, file := range []string{".claude/commands/pr.md", ".opencode/commands/pr.md", ".claude/commands/raw.md", ".opencode/commands/raw.md", ".codex/agents/ag.toml"} {
			if !slices.Contains(lockPaths(t), file) {
				t.Errorf("%s missing %s", cmd, file)
			}
		}
	}
	sameFileCLI(t, "uninstall", "./m")
	for _, file := range []string{".claude/commands/pr.md", ".opencode/commands/pr.md", ".claude/commands/raw.md", ".opencode/commands/raw.md", ".codex/agents/ag.toml"} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("left %s", file)
		}
	}
}

func TestCaseOnlyRename(t *testing.T) {
	files := map[string]string{}
	unmanagedPackage("claude, copilot, codex, opencode", files)
	summaryProject(t, files)
	sameFileCLI(t, "install")
	if err := os.Rename("m/.apm/agents/ag.agent.md", "m/.apm/agents/AG.agent.md"); err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, ".", "m/.apm/agents/AG.agent.md", summaryAgentFile("AG", "changed"))
	sameFileCLI(t, "update")
	for _, file := range []string{".claude/agents/AG.md", ".github/agents/AG.agent.md", ".codex/agents/AG.toml", ".opencode/agents/AG.md"} {
		data, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(data), "changed") || !slices.Contains(lockPaths(t), file) || slices.Contains(lockPaths(t), strings.ToLower(file)) {
			t.Errorf("%s: %s %v %v", file, data, err, lockPaths(t))
		}
	}
	sameFileCLI(t, "install", "--frozen")
	sameFileCLI(t, "audit")
}

func TestCaseCollision(t *testing.T) {
	summaryProject(t, map[string]string{
		"apm.yml":   "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./a\n    - ./b\n",
		"a/apm.yml": "name: a\nversion: 1.0.0\n", "b/apm.yml": "name: b\nversion: 1.0.0\n",
		"a/.apm/agents/rev.agent.md": summaryAgentFile("rev", "first"),
		"b/.apm/agents/REV.agent.md": summaryAgentFile("REV", "second"),
	})
	_, err := os.Stat("APM.YML")
	for _, args := range [][]string{{"install"}, {"install", "--force"}, {"update", "--dry-run"}, {"update"}} {
		out := sameFileCLI(t, args...)
		if err != nil {
			assertLockPaths(t, "distinct", ".claude/agents/rev.md", ".claude/agents/REV.md")
			continue
		}
		assertLockPaths(t, "winner", ".claude/agents/rev.md")
		if strings.Contains(out, "local files exist") || strings.Count(out, "rev.agent.md") != 1 || strings.Count(out, "REV.agent.md") != 1 || !strings.Contains(out, "_local/a") || !strings.Contains(out, "_local/b") {
			t.Errorf("%s", out)
		}
	}
	sameFileCLI(t, "uninstall", "./a")
	assertLockPaths(t, "handover", ".claude/agents/REV.md")
	data, err := os.ReadFile(".claude/agents/REV.md")
	if err != nil || !strings.Contains(string(data), "second") {
		t.Fatalf("%s %v", data, err)
	}
}

func TestCaseOnlyRenameHistory(t *testing.T) {
	summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\n", ".claude/agents/mine.md": "user"})
	rng := rand.New(rand.NewSource(42))
	for step := range 20 {
		pkg := []string{"a", "b"}[rng.Intn(2)]
		name := []string{"rev", "REV", "other"}[rng.Intn(3)]
		body := summaryAgentFile(name, fmt.Sprintf("step-%d", step))
		writeCompileFile(t, ".", "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./"+pkg+"\n")
		writeCompileFile(t, ".", pkg+"/apm.yml", "name: "+pkg+"\nversion: 1.0.0\n")
		writeCompileFile(t, ".", pkg+"/.apm/agents/mine.agent.md", summaryAgentFile("mine", "package"))
		src := pkg + "/.apm/agents/" + name + ".agent.md"
		writeCompileFile(t, ".", src, body)
		sameFileCLI(t, []string{"install", "update"}[rng.Intn(2)])
		rel := ".claude/agents/" + name + ".md"
		assertLockPaths(t, "history", rel)
		got, err := os.ReadFile(rel)
		if err != nil || string(got) != body {
			t.Fatalf("step %d: %s %v", step, got, err)
		}
		dep := readLockfile(t).FindByKey("_local/" + pkg)
		hash, err := lockfile.HashDeployedFile(rel)
		if err != nil || dep == nil || dep.DeployedHashes[rel] != hash {
			t.Fatalf("step %d: %v %v", step, dep, err)
		}
		if rng.Intn(4) == 0 {
			sameFileCLI(t, "uninstall", "./"+pkg)
			if _, err := os.Stat(rel); !os.IsNotExist(err) {
				t.Fatalf("step %d left %s", step, rel)
			}
		}
		if err := os.Remove(src); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(".claude/agents/mine.md"); err != nil || string(data) != "user" {
			t.Fatalf("step %d: user file %q %v", step, data, err)
		}
	}
}

func TestCaseOnlyRenameReadError(t *testing.T) {
	old := &lockfile.Lockfile{LocalDeployedFiles: []string{".claude/agents/x\x00.md"}}
	next := &lockfile.Lockfile{LocalDeployedFiles: []string{".claude/agents/X\x00.md"}}
	result := cleanStaleDeployedFiles(old, next, nil, nil, []string{"claude"}, nil, t.TempDir())
	if len(result) != 1 || len(result[0].removed) != 0 || len(result[0].diags) != 1 || !strings.Contains(result[0].diags[0], "keeping") {
		t.Fatalf("unsafe cleanup: %v", result)
	}
}

func TestCaseOnlyRenameLocalAndSkill(t *testing.T) {
	files := map[string]string{}
	unmanagedPackage("claude, copilot", files)
	files[".apm/agents/local.agent.md"] = summaryAgentFile("local", "initial")
	summaryProject(t, files)
	sameFileCLI(t, "install")
	for old, next := range map[string]string{
		"m/.apm/skills/sk":                       "m/.apm/skills/SK",
		"m/.apm/prompts/pr.prompt.md":            "m/.apm/prompts/PR.prompt.md",
		"m/.apm/instructions/ru.instructions.md": "m/.apm/instructions/RU.instructions.md",
		".apm/agents/local.agent.md":             ".apm/agents/LOCAL.agent.md",
	} {
		if err := os.Rename(old, next); err != nil {
			t.Fatal(err)
		}
	}
	writeCompileFile(t, ".", "m/.apm/skills/SK/SKILL.md", strings.ReplaceAll(unmanagedSkill, "sk", "SK")+"\nchanged\n")
	writeCompileFile(t, ".", "m/.apm/prompts/PR.prompt.md", unmanagedPrompt+"changed\n")
	writeCompileFile(t, ".", "m/.apm/instructions/RU.instructions.md", unmanagedRule+"changed\n")
	writeCompileFile(t, ".", ".apm/agents/LOCAL.agent.md", summaryAgentFile("LOCAL", "changed"))
	sameFileCLI(t, "install")
	for _, file := range []string{".claude/agents/LOCAL.md", ".github/agents/LOCAL.agent.md", ".claude/commands/PR.md", ".github/prompts/PR.prompt.md", ".claude/rules/RU.md", ".github/instructions/RU.instructions.md", ".claude/skills/SK/SKILL.md", ".agents/skills/SK/SKILL.md"} {
		if got, err := os.ReadFile(file); err != nil || !strings.Contains(string(got), "changed") {
			t.Errorf("%s: %q %v", file, got, err)
		}
	}
	sameFileCLI(t, "install", "--frozen")
	sameFileCLI(t, "audit")
}
