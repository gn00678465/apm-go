package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
)

// i125Package is the package of the card's scripts (issue125 scripts/lib.sh
// mkpkg): an agent, an instruction, a prompt and a skill, plus a hook.
func i125Package(t *testing.T, dir, name string) {
	t.Helper()
	writeCompileFile(t, dir, "apm.yml", "name: "+name+"\nversion: 1.0.0\n")
	writeCompileFile(t, dir, ".apm/agents/ag-"+name+".agent.md", "---\ndescription: a\n---\nagent "+name+"\n")
	writeCompileFile(t, dir, ".apm/instructions/r-"+name+".instructions.md", "---\napplyTo: \"**/*.go\"\n---\nrule "+name+"\n")
	writeCompileFile(t, dir, ".apm/prompts/p-"+name+".prompt.md", "---\ndescription: p\n---\nprompt "+name+"\n")
	writeCompileFile(t, dir, ".apm/skills/sk-"+name+"/SKILL.md", "---\nname: sk-"+name+"\ndescription: d\n---\nskill "+name+"\n")
	writeCompileFile(t, dir, "hooks/h.json", `{"hooks":{"PreToolUse":[{"matcher":"x","hooks":[{"type":"command","command":"echo"}]}]}}`+"\n")
}

// i125Scope is a project and a HOME with the packages dep and dep2 beside
// them; the working directory is the project.
type i125Scope struct{ root, proj, home, dep, dep2 string }

func newI125Scope(t *testing.T) i125Scope {
	t.Helper()
	root := t.TempDir()
	s := i125Scope{root: root, proj: filepath.Join(root, "proj"), home: filepath.Join(root, "home"),
		dep: filepath.Join(root, "pkgs", "dep"), dep2: filepath.Join(root, "pkgs", "dep2")}
	i125Package(t, s.dep, "dep")
	i125Package(t, s.dep2, "dep2")
	writeCompileFile(t, root, "gitconfig", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	setTestHome(t, s.home)
	for _, d := range []string{s.proj, s.home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(s.proj)
	return s
}

func (s i125Scope) mkdirs(t *testing.T, base string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(base, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func (s i125Scope) manifest(t *testing.T, targets string, deps ...string) {
	t.Helper()
	m := "name: proj\nversion: 1.0.0\n"
	if targets != "" {
		m += "targets: [" + targets + "]\n"
	}
	if len(deps) > 0 {
		m += "dependencies:\n  apm:\n"
		for _, d := range deps {
			m += "    - " + d + "\n"
		}
	}
	writeCompileFile(t, s.proj, "apm.yml", m)
}

// i125Deployed is every deployed path a lock at path records, by entry
// ("<local>" for the project's own content), sorted.
func i125Deployed(t *testing.T, path string) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	lf, err := lockfile.ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, d := range lf.Dependencies {
		out[d.UniqueKey()] = slices.Sorted(slices.Values(d.DeployedFiles))
	}
	if len(lf.LocalDeployedFiles) > 0 {
		out["<local>"] = slices.Sorted(slices.Values(lf.LocalDeployedFiles))
	}
	return out
}

func i125Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func run125(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	stdout, stderr, code := runCompileCLI(t, args...)
	return elapsed86.ReplaceAllString(stdout, "in <t>s."), stderr, code
}

// c47-2: a target named twice deploys once, and the Targets line is sorted,
// as Oracle 0.33.0's resolve_targets sorts (measured, issue125 proj2-or/t1,
// t2, t5).
func TestIssue125_TargetsDedupedAndSorted(t *testing.T) {
	t.Run("copilot,vscode", func(t *testing.T) {
		s := newI125Scope(t)
		stdout, _, code := run125(t, "install", s.dep, "--target", "copilot,vscode")
		if code != 0 || !strings.Contains(stdout, " i Targets: copilot  (source: --target flag)\n") ||
			!strings.Contains(stdout, "  |-- 1 prompts integrated -> .github/prompts/\n") || strings.Contains(stdout, "adopted") {
			t.Fatalf("exit %d, stdout:\n%s", code, stdout)
		}
		stdout, _, _ = run125(t, "install", "--target", "copilot,vscode")
		if !strings.Contains(stdout, "  |-- 1 prompts adopted -> .github/prompts/\n") {
			t.Errorf("second install, stdout:\n%s", stdout)
		}
	})
	t.Run("codex,claude", func(t *testing.T) {
		s := newI125Scope(t)
		stdout, _, code := run125(t, "install", s.dep, "--target", "codex,claude")
		if code != 0 || !strings.Contains(stdout, " i Targets: claude, codex  (source: --target flag)\n") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run("targets: [codex, claude, claude]", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "codex, claude, claude", s.dep)
		stdout, _, code := run125(t, "install")
		if code != 0 || !strings.Contains(stdout, " i Targets: claude, codex  (source: apm.yml)\n") ||
			!strings.Contains(stdout, "  |-- 2 agents integrated -> .claude/agents/, .codex/agents/\n") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
}

// c62-3: two detected harnesses and no target stop the command with exit 2
// before anything is written (measured, issue125 proj2-or/m1-m6,
// amb-or/loc, amb-or/mc, ambf-or/f).
func TestIssue125_MultipleHarnessesRefused(t *testing.T) {
	cases := []struct {
		name, want string
		dirs       []string
		files      map[string]string
		deps, args []string
		created    bool // install <pkg> created apm.yml
		ci         bool
		noManifest bool
	}{
		{name: "install", want: "claude, codex", dirs: []string{".claude", ".codex"}, deps: []string{"dep"}, args: []string{"install"}},
		{name: "adapterless gemini", want: "claude, gemini", dirs: []string{".claude", ".gemini"}, deps: []string{"dep"}, args: []string{"install"}},
		{name: "claude and .github/prompts", want: "claude, copilot", dirs: []string{".claude", ".github/prompts"}, files: map[string]string{"CLAUDE.md": ""}, deps: []string{"dep"}, args: []string{"install"}},
		{name: "install pkg", want: "claude, codex", dirs: []string{".claude", ".codex"}, args: []string{"install", "dep"}, created: true, noManifest: true},
		{name: "update", want: "claude, codex", dirs: []string{".claude", ".codex"}, deps: []string{"dep"}, args: []string{"update"}},
		{name: "own content only", want: "claude, codex", dirs: []string{".claude", ".codex"}, files: map[string]string{".apm/agents/l.agent.md": "---\ndescription: l\n---\nl\n"}, args: []string{"install"}},
		{name: "install --mcp", want: "claude, codex", dirs: []string{".claude", ".codex"}, args: []string{"install", "--mcp", "srv", "--", "echo", "hi"}},
		{name: "frozen", want: "claude, codex", dirs: []string{".claude", ".codex"}, deps: []string{"dep"}, args: []string{"install", "--frozen"}},
		{name: "frozen under CI", want: "claude, codex", dirs: []string{".claude", ".codex"}, deps: []string{"dep"}, args: []string{"install"}, ci: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newI125Scope(t)
			s.mkdirs(t, s.proj, c.dirs...)
			for rel, content := range c.files {
				writeCompileFile(t, s.proj, rel, content)
			}
			var deps []string
			for _, d := range c.deps {
				deps = append(deps, filepath.Join(s.root, "pkgs", d))
			}
			if !c.noManifest {
				s.manifest(t, "", deps...)
			}
			if c.ci {
				t.Setenv("CI", "1")
			}
			args := slices.Clone(c.args)
			if args[len(args)-1] == "dep" {
				args[len(args)-1] = s.dep
			}
			stdout, stderr, code := run125(t, args...)
			want := " x Multiple harnesses detected: " + c.want
			if code != 2 || !strings.Contains(stdout, want) || strings.Contains(stderr, "Usage:") ||
				strings.Contains(stdout, "  1. Pass --target <name> (e.g. --target claude)") != (c.args[0] == "install") {
				t.Fatalf("exit %d, stdout:\n%s\nstderr:\n%s\nwant exit 2 and %q", code, stdout, stderr, want)
			}
			for _, rel := range []string{"apm.lock.yaml", "apm_modules", ".gitignore", ".claude/agents", ".mcp.json"} {
				assertNoFile(t, filepath.Join(s.proj, rel))
			}
			if c.created {
				assertNoFile(t, filepath.Join(s.proj, "apm.yml"))
			}
		})
	}
}

// What two harnesses do not stop (measured, issue125 proj2-or/m5, m7,
// amb-or/c, amb-or/un, glob1-or/d1), and one detected signal of the Oracle's
// table that apm-go did not read before.
func TestIssue125_MultipleHarnessesNotRefused(t *testing.T) {
	t.Run("--target", func(t *testing.T) {
		s := newI125Scope(t)
		s.mkdirs(t, s.proj, ".claude", ".opencode")
		s.manifest(t, "", s.dep)
		if stdout, _, code := run125(t, "install", "--target", "claude"); code != 0 || !strings.Contains(stdout, " i Targets: claude  (source: --target flag)") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run("nothing to integrate", func(t *testing.T) {
		s := newI125Scope(t)
		s.mkdirs(t, s.proj, ".claude", ".codex")
		s.manifest(t, "")
		if stdout, _, code := run125(t, "install"); code != 0 {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run("compile", func(t *testing.T) {
		s := newI125Scope(t)
		s.mkdirs(t, s.proj, ".claude", ".codex")
		s.manifest(t, "")
		writeCompileFile(t, s.proj, ".apm/instructions/i.instructions.md", "---\napplyTo: \"**\"\n---\nx\n")
		if stdout, _, code := run125(t, "compile"); code != 0 || strings.Contains(stdout, "Multiple harnesses") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run("uninstall", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude", s.dep)
		if _, _, code := run125(t, "install"); code != 0 {
			t.Fatal("install failed")
		}
		s.manifest(t, "", s.dep)
		s.mkdirs(t, s.proj, ".codex")
		if stdout, _, code := run125(t, "uninstall", s.dep); code != 0 {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run(".github/prompts/ alone detects copilot", func(t *testing.T) {
		s := newI125Scope(t)
		s.mkdirs(t, s.proj, ".github/prompts")
		s.manifest(t, "", s.dep)
		if stdout, _, code := run125(t, "install"); code != 0 || !strings.Contains(stdout, " i Targets: copilot  (source: auto-detect from .github/prompts/)\n") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
	t.Run("one adapterless harness is no target", func(t *testing.T) {
		s := newI125Scope(t)
		s.mkdirs(t, s.proj, ".gemini")
		s.manifest(t, "", s.dep)
		if stdout, _, code := run125(t, "install"); code != 2 || !strings.Contains(stdout, " x no deployment target detected") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout)
		}
	})
}

// Item 29: files of a target taken out of targets: are removed; a one-off
// --target and a project with no targets: keep them (measured, issue125
// proj2-or/p29a, p29b, p29d, v29-or/b, v29-or/d, only2-or step 3).
func TestIssue125_StaleFilesOfRemovedTargets(t *testing.T) {
	copilotFiles := []string{".github/agents/ag-dep.agent.md", ".github/instructions/r-dep.instructions.md", ".github/prompts/p-dep.prompt.md", ".agents/skills/sk-dep"}
	present := func(t *testing.T, s i125Scope, want bool) {
		t.Helper()
		for _, rel := range copilotFiles {
			if got := i125Exists(filepath.Join(s.proj, filepath.FromSlash(rel))); got != want {
				t.Errorf("%s present = %v, want %v", rel, got, want)
			}
		}
		recorded := i125Deployed(t, filepath.Join(s.proj, "apm.lock.yaml"))["_local/dep"]
		if got := slices.Contains(recorded, copilotFiles[0]); got != want {
			t.Errorf("lock records %s = %v, want %v: %v", copilotFiles[0], got, want, recorded)
		}
	}
	install := func(t *testing.T, args ...string) string {
		t.Helper()
		stdout, _, code := run125(t, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d, stdout:\n%s", args, code, stdout)
		}
		return stdout
	}
	t.Run("targets shrink", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude, copilot", s.dep)
		install(t, "install")
		s.manifest(t, "claude", s.dep)
		if out := install(t, "install"); !strings.Contains(out, " i Cleaned 6 stale files from "+s.dep) {
			t.Errorf("stdout:\n%s", out)
		}
		present(t, s, false)
	})
	t.Run("one-off --target narrower than targets:", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude, copilot", s.dep)
		install(t, "install")
		install(t, "install", "--target", "claude")
		present(t, s, true)
	})
	t.Run("one-off --target wider than targets:", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude", s.dep)
		install(t, "install")
		install(t, "install", "--target", "claude,copilot")
		install(t, "install")
		present(t, s, false)
	})
	t.Run("no targets:", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "", s.dep)
		install(t, "install", "--target", "claude,copilot")
		install(t, "install", "--target", "claude")
		present(t, s, true)
	})
	t.Run("copilot replaced by codex", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude, copilot", s.dep)
		install(t, "install")
		s.manifest(t, "claude, codex", s.dep)
		install(t, "install")
		for _, rel := range copilotFiles[:3] {
			assertNoFile(t, filepath.Join(s.proj, filepath.FromSlash(rel)))
		}
		for _, rel := range []string{".codex/agents/ag-dep.toml", ".agents/skills/sk-dep/SKILL.md"} {
			if !i125Exists(filepath.Join(s.proj, filepath.FromSlash(rel))) {
				t.Errorf("%s missing", rel)
			}
		}
	})
	t.Run("the project's own content", func(t *testing.T) {
		s := newI125Scope(t)
		writeCompileFile(t, s.proj, ".apm/agents/loc.agent.md", "---\ndescription: l\n---\nlocal\n")
		s.manifest(t, "claude", s.dep)
		install(t, "install")
		install(t, "install", s.dep2, "--target", "claude,copilot")
		if out := install(t, "install"); !strings.Contains(out, " i Cleaned 1 stale file from <local .apm/>\n") {
			t.Errorf("stdout:\n%s", out)
		}
		assertNoFile(t, filepath.Join(s.proj, ".github", "agents", "loc.agent.md"))
	})
}

// install <pkg> integrates the named package alone (measured, issue125
// only-or, impl1/same1).
func TestIssue125_InstallPackageDeploysItAlone(t *testing.T) {
	t.Run("another package's changed source is not deployed", func(t *testing.T) {
		s := newI125Scope(t)
		s.manifest(t, "claude", s.dep)
		if _, _, code := run125(t, "install"); code != 0 {
			t.Fatal("install failed")
		}
		before := i125Deployed(t, "apm.lock.yaml")["_local/dep"]
		writeCompileFile(t, s.dep, ".apm/agents/ag-dep.agent.md", "---\ndescription: a\n---\nagent dep CHANGED\n")
		if _, _, code := run125(t, "install", s.dep2); code != 0 {
			t.Fatal("install dep2 failed")
		}
		if got := readFileString(t, filepath.Join(s.proj, ".claude", "agents", "ag-dep.md")); strings.Contains(got, "CHANGED") {
			t.Errorf("dep's agent was deployed again:\n%s", got)
		}
		if got := i125Deployed(t, "apm.lock.yaml")["_local/dep"]; !slices.Equal(got, before) {
			t.Errorf("dep's record %v, want %v", got, before)
		}
		if _, _, code := run125(t, "install"); code != 0 {
			t.Fatal("install failed")
		}
		if got := readFileString(t, filepath.Join(s.proj, ".claude", "agents", "ag-dep.md")); !strings.Contains(got, "CHANGED") {
			t.Errorf("full install did not deploy dep's agent:\n%s", got)
		}
	})
	t.Run("a same-named agent goes to the named package", func(t *testing.T) {
		s := newI125Scope(t)
		a, b := filepath.Join(s.root, "pkgs", "a"), filepath.Join(s.root, "pkgs", "b")
		for name, dir := range map[string]string{"a": a, "b": b} {
			writeCompileFile(t, dir, "apm.yml", "name: "+name+"\nversion: 1.0.0\n")
			writeCompileFile(t, dir, ".apm/agents/x.agent.md", "---\ndescription: x\n---\nagent from "+name+"\n")
		}
		s.manifest(t, "claude", a)
		if _, _, code := run125(t, "install"); code != 0 {
			t.Fatal("install failed")
		}
		if _, _, code := run125(t, "install", b); code != 0 {
			t.Fatal("install b failed")
		}
		if got := readFileString(t, filepath.Join(s.proj, ".claude", "agents", "x.md")); !strings.Contains(got, "agent from b") {
			t.Errorf("x.md:\n%s\nwant b's agent", got)
		}
		lock := i125Deployed(t, "apm.lock.yaml")
		if len(lock["_local/a"]) != 0 || !slices.Equal(lock["_local/b"], []string{".claude/agents/x.md"}) {
			t.Errorf("lock %v, want x.md under _local/b alone", lock)
		}
	})
}

func TestIssue125_ProjectPathsOfCopilotAndOpencode(t *testing.T) {
	for _, atHome := range []bool{false, true} {
		name := "project"
		if atHome {
			name = "project at HOME"
		}
		t.Run(name, func(t *testing.T) {
			p := newI125Scope(t)
			if atHome {
				setTestHome(t, p.proj)
			}
			if stdout, _, code := run125(t, "install", p.dep, "--target", "copilot,opencode"); code != 0 {
				t.Fatalf("project install failed: exit %d, stdout:\n%s", code, stdout)
			}
			for _, rel := range []string{".github/agents/ag-dep.agent.md", ".opencode/agents/ag-dep.md", ".agents/skills/sk-dep/SKILL.md"} {
				if !i125Exists(filepath.Join(p.proj, filepath.FromSlash(rel))) {
					t.Errorf("project %s not deployed", rel)
				}
			}
			for _, f := range i125Deployed(t, filepath.Join(p.proj, "apm.lock.yaml"))["_local/dep"] {
				if strings.HasPrefix(f, ".copilot/") || strings.HasPrefix(f, ".config/") {
					t.Errorf("project lock records %s", f)
				}
			}
			for _, rel := range []string{".copilot", ".config"} {
				assertNoFile(t, filepath.Join(p.proj, rel))
			}
		})
	}
}

func TestIssue125_ProjectMCPForOpencode(t *testing.T) {
	for _, atHome := range []bool{false, true} {
		name := "project"
		if atHome {
			name = "project at HOME"
		}
		t.Run(name, func(t *testing.T) {
			s := newI125Scope(t)
			if atHome {
				setTestHome(t, s.proj)
			}
			s.manifest(t, "")
			if stdout, _, code := run125(t, "install", "--mcp", "srv", "--target", "opencode", "--", "echo", "hi"); code != 0 {
				t.Fatalf("exit %d, stdout:\n%s", code, stdout)
			}
			if !i125Exists(filepath.Join(s.proj, "opencode.json")) {
				t.Error("opencode.json not written")
			}
			assertNoFile(t, filepath.Join(s.proj, ".config"))
		})
	}
}
