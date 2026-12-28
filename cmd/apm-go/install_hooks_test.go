package main

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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
	manifest := "name: proj\nversion: 1.0.0\ntargets: [" + targets + "]\n"
	if len(deps) > 0 {
		manifest += "dependencies:\n  apm:\n"
	}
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

func legacyHookLock(t *testing.T, proj string, deps ...string) {
	t.Helper()
	run(t, 0, "install")
	if len(deps) == 0 {
		deps = []string{"one"}
	}
	if err := os.RemoveAll(".codex"); err != nil {
		t.Fatal(err)
	}
	lock := hookFile(t, "apm.lock.yaml")
	i := strings.Index(lock, "hook_configs:")
	if i < 0 {
		t.Fatalf("no hook_configs:\n%s", lock)
	}
	parts := strings.Split(lock[:i], "  package_type: apm_package\n")
	if len(parts) != len(deps)+1 {
		t.Fatalf("%d packages, want %d:\n%s", len(parts)-1, len(deps), lock)
	}
	text := parts[0]
	for i, dep := range deps {
		writeCompileFile(t, proj, codexHooks, hookSourceText("Stop", "echo "+dep))
		hash, err := lockfile.HashDeployedFile(filepath.Join(proj, ".codex", "hooks.json"))
		if err != nil {
			t.Fatal(err)
		}
		text += "  package_type: apm_package\n  deployed_files:\n  - .codex/hooks.json\n  deployed_file_hashes:\n    .codex/hooks.json: " + hash + "\n" + parts[i+1]
	}
	writeCompileFile(t, proj, "apm.lock.yaml", text)
	for _, dep := range crlfLock(t, proj).Dependencies {
		if dep.DeployedHashes[codexHooks] == "" {
			t.Fatalf("lock:\n%s", text)
		}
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
		wantIn(t, run(t, 0, "uninstall", "./one"), "Removed the hooks of _local/one from "+codexHooks)
		if got := hookFile(t, codexHooks); got != "<none>" {
			t.Errorf("left %s", got)
		}
	})
	for _, removed := range []string{"one", "two"} {
		t.Run("uninstall first, file of two packages, "+removed, func(t *testing.T) {
			proj := hookProject(t, "codex", "one", "two")
			legacyHookLock(t, proj, "one", "two")
			stays := map[string]string{"one": "two", "two": "one"}[removed]
			wantNotIn(t, run(t, 0, "uninstall", "./"+removed), "keeping", "were modified", "was changed")
			if got := hookFile(t, codexHooks); strings.Count(got, "echo "+stays) != 1 || strings.Contains(got, "echo "+removed) {
				t.Errorf("want one hook of %s and none of %s:\n%s", stays, removed, got)
			}
			lock := crlfLock(t, proj)
			if len(lock.Dependencies) != 1 || len(lock.Dependencies[0].DeployedFiles) != 0 || lock.HookConfigs[codexHooks]["_local/"+stays] == "" {
				t.Errorf("lock:\n%s", hookFile(t, "apm.lock.yaml"))
			}
			run(t, 0, "install", "--frozen")
			run(t, 0, "uninstall", "./"+stays)
			if got := hookFile(t, codexHooks); got != "<none>" {
				t.Errorf("left %s", got)
			}
		})
	}
	t.Run("uninstall first, file the user edited", func(t *testing.T) {
		proj := hookProject(t, "codex", "one", "two")
		legacyHookLock(t, proj, "one", "two")
		writeCompileFile(t, proj, codexHooks, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo two"}]},{"hooks":[{"type":"command","command":"echo user"}]}]}}`)
		wantIn(t, run(t, 0, "uninstall", "./one"), codexHooks+" was changed since an earlier apm-go wrote it")
		got := hookFile(t, codexHooks)
		wantIn(t, got, "echo user")
		if strings.Count(got, "echo two") != 1 {
			t.Errorf("want one hook of two:\n%s", got)
		}
	})
	t.Run("uninstall first, file that is no JSON", func(t *testing.T) {
		proj := hookProject(t, "codex", "one", "two")
		legacyHookLock(t, proj, "one", "two")
		writeCompileFile(t, proj, codexHooks, "{ mine")
		wantIn(t, run(t, 0, "uninstall", "./one"), codexHooks+" is not valid JSON", "The hooks of _local/one may still be in it")
		if got := hookFile(t, codexHooks); got != "{ mine" {
			t.Errorf("wrote %s", got)
		}
		if lock := crlfLock(t, proj); len(lock.Dependencies) != 1 || lock.Dependencies[0].DeployedHashes[codexHooks] == "" {
			t.Errorf("the record of two is gone:\n%s", hookFile(t, "apm.lock.yaml"))
		}
	})
}

const claudeSettings = ".claude/settings.json"

const userSettings = "{\r\n    \"permissions\": {\"allow\": [\"Bash(ls:*)\"]},\r\n    \"env\": {\"名稱\": \"值\"},\r\n    \"hooks\": {\r\n        \"Stop\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"echo user\"}]}]\r\n    }\r\n}\r\n"

func TestInstallHooks_ClaudeSettings(t *testing.T) {
	proj := hookProject(t, "claude", "one")
	writeCompileFile(t, proj, claudeSettings, userSettings)
	writeCompileFile(t, proj, "one/.apm/hooks/one.json", `{"hooks":{"preToolUse":[{"type":"command","bash":"echo one","timeoutSec":5}],"agentStop":[{"hooks":[{"type":"command","command":"echo end"}]}]}}`)
	wantIn(t, run(t, 0, "install"), "|-- 1 hook(s) integrated -> .claude/settings.json", "  |   PreToolUse: runs echo one (one.json)", "  |   Stop: runs echo end (one.json)")
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []map[string]any
		}
	}
	text := hookFile(t, claudeSettings)
	if err := json.Unmarshal([]byte(text), &settings); err != nil {
		t.Fatal(err)
	}
	pre := settings.Hooks["PreToolUse"]
	if len(pre) != 1 || pre[0].Matcher != "*" || pre[0].Hooks[0]["command"] != "echo one" || pre[0].Hooks[0]["timeout"] != 5.0 || len(settings.Hooks["Stop"]) != 2 {
		t.Errorf("settings = %s", text)
	}
	wantIn(t, text, "\"env\": {\"名稱\": \"值\"},\r\n")
	run(t, 0, "audit")
	run(t, 0, "install", "--frozen")
	run(t, 0, "uninstall", "./one")
	if got := hookFile(t, claudeSettings); got != userSettings {
		t.Errorf("settings = %q, want the user's %q", got, userSettings)
	}
}

func TestInstallHooks_ClaudeOnlyContentInstalls(t *testing.T) {
	proj := filepath.Join(bootstrapProject(t, "proj"), "proj")
	writeCompileFile(t, proj, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude]\n")
	writeCompileFile(t, proj, ".apm/hooks/p.json", hookSourceText("Stop", "echo own"))
	wantIn(t, run(t, 0, "install"), "Stop: runs echo own (p.json)")
	wantIn(t, hookFile(t, claudeSettings), "echo own")
}

func hookBundle(t *testing.T, dir, name, command string) string {
	t.Helper()
	bundle := filepath.Join(dir, "..", name+"-"+command)
	writeCompileFile(t, bundle, "plugin.json", `{"name":"`+name+`","version":"1.0.0"}`)
	writeCompileFile(t, bundle, "hooks.json", hookSourceText("Stop", "echo "+command))
	return bundle
}

func TestInstallHooks_Bundle(t *testing.T) {
	proj := hookProject(t, "claude, codex, copilot", "one")
	writeCompileFile(t, proj, claudeSettings, userSettings)
	writeCompileFile(t, proj, codexHooks, hookSourceText("Stop", "echo user"))
	run(t, 0, "install")
	first := hookBundle(t, proj, "kit", "first")
	out := run(t, 0, "install", first)
	wantIn(t, out, "Hooks of kit written to "+claudeSettings, "Hooks of kit written to "+codexHooks, "Stop: runs echo first (hooks.json)")
	for _, config := range []string{claudeSettings, codexHooks} {
		wantIn(t, hookFile(t, config), "echo user", "echo one", "echo first")
	}
	wantIn(t, hookFile(t, ".github/hooks/kit-hooks.json"), "echo first", `"version": 1`, "agentStop")
	for _, old := range []string{".claude/hooks.json", ".github/hooks.json"} {
		if got := hookFile(t, old); got != "<none>" {
			t.Errorf("%s = %s", old, got)
		}
	}
	for _, args := range [][]string{{"audit"}, {"install", "--frozen"}, {"install"}, {"update"}} {
		run(t, 0, args...)
		wantIn(t, hookFile(t, claudeSettings), "echo first")
	}
	wantNotIn(t, run(t, 0, "install", first), "runs echo")

	wantIn(t, run(t, 0, "install", hookBundle(t, proj, "kit", "second")), "Stop: runs echo second")
	wantNotIn(t, hookFile(t, claudeSettings), "echo first")
	run(t, 0, "uninstall", "./one")
	wantIn(t, hookFile(t, claudeSettings), "echo user", "echo second")
	run(t, 0, "audit")

	if err := os.RemoveAll(".codex"); err != nil {
		t.Fatal(err)
	}
	wantIn(t, run(t, 1, "install", "--frozen"), "cannot restore the hooks of a local bundle")
}

func TestInstallHooks_BundleOfAnEarlierRelease(t *testing.T) {
	for _, marked := range []bool{true, false} {
		t.Run(map[bool]string{true: "marked in the lock", false: "v0.4.4 lock"}[marked], func(t *testing.T) {
			proj := hookProject(t, "claude, codex, copilot")
			bundle := hookBundle(t, proj, "kit", "first")
			raw := hookFile(t, filepath.Join(bundle, "hooks.json"))
			files := []string{".claude/hooks.json", codexHooks, ".github/hooks.json"}
			lock := "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n"
			hashes, rows := "local_deployed_file_hashes:\n", "deployments:\n"
			for _, f := range files {
				writeCompileFile(t, proj, f, raw)
				hash, err := lockfile.HashDeployedFile(filepath.Join(proj, filepath.FromSlash(f)))
				if err != nil {
					t.Fatal(err)
				}
				lock += "- " + f + "\n"
				hashes += "  " + f + ": " + hash + "\n"
				rows += "- kind: project-relative\n  target: x\n  value: " + f + "\n  runtime: null\n  scope: project\n  owners: [., local-bundle]\n  active_owner: local-bundle\n"
			}
			lock += hashes
			if marked {
				lock += rows
			}
			writeCompileFile(t, proj, "apm.lock.yaml", lock)
			if got := crlfLock(t, proj); marked && len(got.LocalBundleFiles) != 3 {
				t.Fatalf("bundle files %v", got.LocalBundleFiles)
			}
			wantIn(t, run(t, 0, "install", bundle), "stale hook files of an earlier bundle install")
			for _, gone := range []string{".claude/hooks.json", ".github/hooks.json"} {
				if got := hookFile(t, gone); got != "<none>" {
					t.Errorf("%s = %s", gone, got)
				}
			}
			for _, config := range []string{claudeSettings, codexHooks} {
				if got := strings.Count(hookFile(t, config), "echo first"); got != 1 {
					t.Errorf("%s: %d hooks, want 1", config, got)
				}
			}
			run(t, 0, "audit")
			run(t, 0, "install", "--frozen")
		})
	}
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

func TestInstallHooks_CommandOfSeveralLinesIsShownWhole(t *testing.T) {
	proj := hookProject(t, "claude", "one")
	writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("Stop", `echo 'a   b'\necho c`))
	wantIn(t, run(t, 0, "install"), `Stop: runs, escaped: "echo 'a   b'\necho c" (one.json)`)
}

func TestInstallHooks_NumbersKeepTheirValue(t *testing.T) {
	const pluginHooks = ".agents/plugins/one/hooks.json"
	configs := []string{claudeSettings, codexHooks, antigravityHooks, pluginHooks}
	for number, want := range map[string]string{
		"9007199254740993.0":                   "9007199254740993.0",
		"-9007199254740993.0":                  "-9007199254740993.0",
		"9007199254740993e0":                   "9007199254740993e0",
		"9007199254740993":                     "9007199254740993",
		"9007199254740992.0":                   "9007199254740992.0",
		"0.1000000000000000055511151231257827": "0.1000000000000000055511151231257827",
		"1.5":                                  "1.5",
		"1.50":                                 "1.5",
		"1e3":                                  "1000.0",
		"1E22":                                 "1e+22",
		"0.1":                                  "0.1",
		"-0.0":                                 "-0.0",
		"1e400":                                "1e400",
	} {
		t.Run(number, func(t *testing.T) {
			proj := hookProject(t, "claude, codex, antigravity", "one")
			hook := func(number string) string {
				return `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo one","timeout":` + number + `}]}]}}`
			}
			writeCompileFile(t, proj, "one/.apm/hooks/one.json", hook(number))
			writeCompileFile(t, proj, ".apm/hooks/own.json", hook(number))
			user := hook("9007199254740992")
			writeCompileFile(t, proj, claudeSettings, user)
			writeCompileFile(t, proj, codexHooks, user)
			run(t, 0, "install")
			state := func() string {
				text := hookFile(t, "apm.lock.yaml")
				for _, config := range configs {
					text += "\n" + hookFile(t, config) + hookFile(t, path.Dir(config)+"/apm-hooks.json")
				}
				return text
			}
			timeouts := func(config string) []string {
				var out []string
				for _, found := range regexp.MustCompile(`"timeout": ?([^\s},]+)`).FindAllStringSubmatch(hookFile(t, config), -1) {
					out = append(out, found[1])
				}
				return out
			}
			check := func(when, want string) {
				t.Helper()
				for config, wants := range map[string][]string{
					claudeSettings:   {"9007199254740992", want, want},
					codexHooks:       {"9007199254740992", want, want},
					antigravityHooks: {want},
					pluginHooks:      {want},
				} {
					if got := timeouts(config); !slices.Equal(got, wants) {
						t.Errorf("%s, %s: timeouts %v, want %v", when, config, got, wants)
					}
				}
			}
			check("install", want)
			first := state()
			for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"audit"}} {
				run(t, 0, args...)
				if got := state(); got != first {
					t.Errorf("%v changed\n%s\nto\n%s", args, first, got)
				}
			}
			writeCompileFile(t, proj, "one/.apm/hooks/one.json", hook("7"))
			writeCompileFile(t, proj, ".apm/hooks/own.json", hook("7"))
			run(t, 0, "update")
			check("after the packages changed", "7")
			run(t, 0, "uninstall", "./one")
			if err := os.RemoveAll(filepath.Join(proj, ".apm")); err != nil {
				t.Fatal(err)
			}
			run(t, 0, "install")
			for _, config := range []string{claudeSettings, codexHooks} {
				if got := hookFile(t, config); got != user {
					t.Errorf("%s: left %s, want %s", config, got, user)
				}
			}
		})
	}
}
