package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

const (
	codexHooks       = ".codex/hooks.json"
	antigravityHooks = ".agents/hooks.json"
)

func hookSourceText(event, command string) string {
	return `{"hooks":{"` + event + `":[{"hooks":[{"type":"command","command":"` + command + `"}]}]}}`
}

func hookProject(t *testing.T, targets string, deps ...string) string {
	t.Helper()
	proj := filepath.Join(bootstrapProject(t, "proj"), "proj")
	manifest := "name: proj\nversion: 1.0.0\ntargets: [" + targets + "]\ndependencies:\n  apm:\n"
	for _, dep := range deps {
		manifest += "    - ./" + dep + "\n"
		writeCompileFile(t, proj, dep+"/apm.yml", "name: "+dep+"\nversion: 1.0.0\n")
		writeCompileFile(t, proj, dep+"/.apm/hooks/"+dep+".json", hookSourceText("Stop", "echo "+dep))
	}
	writeCompileFile(t, proj, "apm.yml", manifest)
	return proj
}

func run(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	stdout, stderr, code := runCompileCLI(t, args...)
	if code != wantCode {
		t.Fatalf("%v: exit %d, want %d\n%s%s", args, code, wantCode, stdout, stderr)
	}
	return stdout + stderr
}

func hookFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(rel))
	if os.IsNotExist(err) {
		return "<none>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func wantIn(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
}

func wantNotIn(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if strings.Contains(text, want) {
			t.Errorf("has %q:\n%s", want, text)
		}
	}
}

func TestInstallHooks_UserContentSurvives(t *testing.T) {
	for target, config := range map[string]string{"codex": codexHooks, "antigravity": antigravityHooks} {
		t.Run(target, func(t *testing.T) {
			proj := hookProject(t, target)
			user := "{\n\t\"mine\": {\"Stop\": [{\"type\": \"command\", \"command\": \"echo user\"}]},\n\t\"hooks\": {\"Stop\": []}\n}"
			writeCompileFile(t, proj, config, user)
			writeCompileFile(t, proj, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: ["+target+"]\n")
			writeCompileFile(t, proj, ".apm/hooks/p.json", hookSourceText("Stop", "echo project"))
			out := run(t, 0, "install")
			wantIn(t, out, "|-- 1 hook(s) integrated -> "+config, "  |   Stop: runs echo project (p.json)")
			wantIn(t, hookFile(t, config), "echo user", "echo project")
			lock := crlfLock(t, proj)
			if len(lock.LocalDeployedFiles) != 0 || lock.HookConfigs[config]["_local/proj"] == "" {
				t.Errorf("lock records %v and %v", lock.LocalDeployedFiles, lock.HookConfigs)
			}

			before, lockBefore := hookFile(t, config), hookFile(t, "apm.lock.yaml")
			wantNotIn(t, run(t, 0, "install"), "runs echo")
			if hookFile(t, config) != before || hookFile(t, "apm.lock.yaml") != lockBefore {
				t.Error("a second install changed the config or the lock")
			}
			for _, args := range [][]string{{"audit"}, {"install", "--frozen"}} {
				run(t, 0, args...)
			}
			wantIn(t, run(t, 0, "update", "--dry-run"), "Already up to date")

			if err := os.RemoveAll(filepath.Join(proj, ".apm")); err != nil {
				t.Fatal(err)
			}
			writeCompileFile(t, proj, ".apm/instructions/i.instructions.md", "text\n")
			wantIn(t, run(t, 0, "install"), "Removed the hooks of the project from "+config)
			if got := hookFile(t, config); got != user {
				t.Errorf("config = %q, want the user's %q", got, user)
			}
		})
	}
}

func TestInstallHooks_TwoPackagesAndUninstall(t *testing.T) {
	proj := hookProject(t, "codex", "one", "two")
	user := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo user"}]}]},"description":"mine"}`
	writeCompileFile(t, proj, codexHooks, user)
	wantIn(t, run(t, 0, "install"), "Stop: runs echo one (one.json)", "Stop: runs echo two (two.json)")
	wantIn(t, hookFile(t, codexHooks), "echo user", "echo one", "echo two", `"description":"mine"`)

	wantIn(t, run(t, 0, "uninstall", "--dry-run", "./one"), "the hooks of _local/one from "+codexHooks)
	wantIn(t, run(t, 0, "uninstall", "./one"), "Removed the hooks of _local/one from "+codexHooks)
	wantIn(t, hookFile(t, codexHooks), "echo user", "echo two")
	wantNotIn(t, hookFile(t, codexHooks), "echo one")
	run(t, 0, "install", "--frozen")

	run(t, 0, "uninstall", "./two")
	if got := hookFile(t, codexHooks); got != user {
		t.Errorf("config = %q, want the user's %q", got, user)
	}
	if got := hookFile(t, "apm.lock.yaml"); got != "<none>" {
		t.Errorf("lock left:\n%s", got)
	}
}

func TestInstallHooks_FileThatAPMMadeGoes(t *testing.T) {
	hookProject(t, "codex", "one")
	run(t, 0, "install")
	run(t, 0, "uninstall", "./one")
	if _, err := os.Stat(".codex"); !os.IsNotExist(err) {
		t.Errorf(".codex: %v, want it gone", err)
	}
}

func TestInstallHooks_UpdatedAndUndeclaredPackage(t *testing.T) {
	proj := hookProject(t, "codex", "one", "two")
	run(t, 0, "install")
	writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("PreToolUse", "echo new"))
	wantIn(t, run(t, 0, "update"), "Hooks of _local/one written to "+codexHooks, "PreToolUse: runs echo new (one.json)")
	wantNotIn(t, hookFile(t, codexHooks), "echo one")
	writeCompileFile(t, proj, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [codex]\ndependencies:\n  apm:\n    - ./one\n")
	wantIn(t, run(t, 0, "install"), "Removed the hooks of _local/two from "+codexHooks)
	wantIn(t, hookFile(t, codexHooks), "echo new")
	wantNotIn(t, hookFile(t, codexHooks), "echo two")
}

func TestInstallHooks_ScopedInstallKeepsTheOthers(t *testing.T) {
	proj := hookProject(t, "codex", "one", "two")
	run(t, 0, "install")
	writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("Stop", "echo changed"))
	run(t, 0, "install", "./two")
	wantIn(t, hookFile(t, codexHooks), "echo one", "echo two")
	wantNotIn(t, hookFile(t, codexHooks), "echo changed")
}

func TestInstallHooks_TargetChange(t *testing.T) {
	proj := hookProject(t, "codex, claude", "one")
	run(t, 0, "install")
	run(t, 0, "install", "--target", "claude")
	wantIn(t, hookFile(t, codexHooks), "echo one")
	manifest := strings.Replace(hookFile(t, "apm.yml"), "[codex, claude]", "[claude]", 1)
	writeCompileFile(t, proj, "apm.yml", manifest)
	run(t, 0, "install")
	if got := hookFile(t, codexHooks); got != "<none>" {
		t.Errorf("codex is no target any more: %s", got)
	}
}

func TestInstallHooks_ConfigThatIsNoJSON(t *testing.T) {
	proj := hookProject(t, "codex", "one")
	writeCompileFile(t, proj, codexHooks, "{ // mine\n}")
	wantIn(t, run(t, 0, "install"), codexHooks+" is not valid JSON", "the hooks of _local/one are not installed")
	if got := hookFile(t, codexHooks); got != "{ // mine\n}" {
		t.Errorf("config = %q", got)
	}
	writeCompileFile(t, proj, codexHooks, "{}")
	run(t, 0, "install")
	writeCompileFile(t, proj, codexHooks, "{ broken")
	wantIn(t, run(t, 0, "uninstall", "./one"), "The hooks of _local/one may still be in it", "apm-go install")
	if got := crlfLock(t, proj).HookConfigs[codexHooks]["_local/one"]; got == "" {
		t.Error("the lock forgot the hooks that may still be in the file")
	}
	writeCompileFile(t, proj, codexHooks, hookSourceText("Stop", "echo one"))
	run(t, 0, "install")
	wantNotIn(t, hookFile(t, codexHooks), "echo one")
}

func TestInstallHooks_Frozen(t *testing.T) {
	proj := hookProject(t, "codex", "one")
	user := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo user"}]}]}}`
	writeCompileFile(t, proj, codexHooks, user)
	run(t, 0, "install")
	full := hookFile(t, codexHooks)

	if err := os.RemoveAll(".codex"); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "install", "--frozen")
	wantIn(t, hookFile(t, codexHooks), "echo one")

	writeCompileFile(t, proj, codexHooks, full)
	if err := os.Remove(filepath.FromSlash(".codex/apm-hooks.json")); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "install", "--frozen")
	if got := hookFile(t, codexHooks); got != full {
		t.Errorf("config = %q, want %q", got, full)
	}

	writeCompileFile(t, proj, codexHooks, user)
	for _, args := range [][]string{{"install", "--frozen"}, {"audit"}} {
		out := run(t, 1, args...)
		wantIn(t, out, codexHooks+": a hook of _local/one was changed or removed", "'apm-go install' adds the package's own hooks again")
		if got := hookFile(t, codexHooks); got != user {
			t.Errorf("%v wrote the config: %q", args, got)
		}
	}
	run(t, 0, "install")
	wantIn(t, hookFile(t, codexHooks), "echo user", "echo one")
	run(t, 0, "audit")

	writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("Stop", "echo other"))
	if err := os.RemoveAll("apm_modules"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(".codex"); err != nil {
		t.Fatal(err)
	}
	wantIn(t, run(t, 1, "install", "--frozen"), codexHooks+": the hooks of _local/one are not those apm.lock.yaml records")
}

func TestInstallHooks_DryRunShowsAndWritesNothing(t *testing.T) {
	proj := hookProject(t, "codex", "one")
	run(t, 0, "install")
	before := hookFile(t, codexHooks)
	writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("Stop", "echo other"))
	wantIn(t, run(t, 0, "update", "--dry-run"), "./one (local files changed)")
	if hookFile(t, codexHooks) != before {
		t.Error("the dry run wrote the config")
	}
}

func legacyHookLock(t *testing.T, proj string) {
	t.Helper()
	run(t, 0, "install")
	raw := hookSourceText("Stop", "echo one")
	if err := os.RemoveAll(".codex"); err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, proj, codexHooks, raw)
	hash, err := lockfile.HashDeployedFile(filepath.Join(proj, ".codex", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	lock := hookFile(t, "apm.lock.yaml")
	i := strings.Index(lock, "hook_configs:")
	if i < 0 {
		t.Fatalf("no hook_configs:\n%s", lock)
	}
	lock = strings.Replace(lock[:i], "  package_type: apm_package\n", "  package_type: apm_package\n  deployed_files:\n  - .codex/hooks.json\n  deployed_file_hashes:\n    .codex/hooks.json: "+hash+"\n", 1)
	writeCompileFile(t, proj, "apm.lock.yaml", lock)
	if got := crlfLock(t, proj); got.Dependencies[0].DeployedHashes[codexHooks] != hash {
		t.Fatalf("lock:\n%s", lock)
	}
}

func TestInstallHooks_LockOfAnEarlierRelease(t *testing.T) {
	t.Run("unchanged file", func(t *testing.T) {
		proj := hookProject(t, "codex", "one")
		legacyHookLock(t, proj)
		run(t, 0, "install", "--frozen")
		out := run(t, 0, "install")
		wantNotIn(t, out, "keeping", "Cleaned", "runs echo")
		if got := strings.Count(hookFile(t, codexHooks), "echo one"); got != 1 {
			t.Errorf("%d hooks, want 1:\n%s", got, hookFile(t, codexHooks))
		}
		lock := crlfLock(t, proj)
		if len(lock.Dependencies[0].DeployedFiles) != 0 || lock.HookConfigs[codexHooks]["_local/one"] == "" {
			t.Errorf("lock %v %v", lock.Dependencies[0].DeployedFiles, lock.HookConfigs)
		}
		run(t, 0, "uninstall", "./one")
		if got := hookFile(t, codexHooks); got != "<none>" {
			t.Errorf("left %s", got)
		}
	})
	t.Run("file the user edited", func(t *testing.T) {
		proj := hookProject(t, "codex", "one")
		legacyHookLock(t, proj)
		writeCompileFile(t, proj, codexHooks, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo one"}]},{"hooks":[{"type":"command","command":"echo user"}]}]}}`)
		wantIn(t, run(t, 0, "install"), codexHooks+" was changed since an earlier apm-go wrote it")
		if got := strings.Count(hookFile(t, codexHooks), "echo one"); got != 1 {
			t.Errorf("%d hooks of the package, want 1:\n%s", got, hookFile(t, codexHooks))
		}
		wantNotIn(t, run(t, 0, "install"), "was changed")
		run(t, 0, "uninstall", "./one")
		wantIn(t, hookFile(t, codexHooks), "echo user")
		wantNotIn(t, hookFile(t, codexHooks), "echo one")
	})
	t.Run("uninstall first", func(t *testing.T) {
		proj := hookProject(t, "codex", "one")
		legacyHookLock(t, proj)
		run(t, 0, "uninstall", "./one")
		if got := hookFile(t, codexHooks); got != "<none>" {
			t.Errorf("left %s", got)
		}
	})
}

func TestInstallHooks_SharedLocalSlotWithTheTargetFlag(t *testing.T) {
	s := newOtherScope(t, true)
	sharedSlotPair(t, s.srcRoot, "dep")
	writeCompileFile(t, s.srcRoot, "b/dep/.apm/hooks/h.json", hookSourceText("Stop", "echo old"))
	head := "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n"
	writeCompileFile(t, s.manifestDir, "apm.yml", head+"    - ./b/dep\n")
	t.Chdir(s.deployRoot)
	run(t, 0, "install", "--target", "codex,copilot")
	addFirstDeclarations(t, s.manifestDir, head, []string{"./a/dep"}, []string{"./b/dep"})
	writeCompileFile(t, s.srcRoot, "b/dep/.apm/hooks/h.json", hookSourceText("Stop", "echo new"))
	run(t, 0, "uninstall", "./a/dep")
	wantIn(t, hookFile(t, codexHooks), "echo new")
	wantNotIn(t, hookFile(t, codexHooks), "echo old")
	run(t, 0, "install", "--frozen", "--target", "codex,copilot")
}
