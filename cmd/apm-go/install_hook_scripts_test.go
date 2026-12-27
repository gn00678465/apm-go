package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func scriptProject(t *testing.T, targets string, deps ...string) string {
	t.Helper()
	proj := hookProject(t, targets, deps...)
	for _, dep := range deps {
		writeCompileFile(t, proj, dep+"/.apm/hooks/"+dep+".json", hookSourceText("Stop", "bash ${PLUGIN_ROOT}/scripts/run.sh "+dep))
		writeCompileFile(t, proj, dep+"/scripts/run.sh", "echo "+dep+"\n")
		writeCompileFile(t, proj, dep+"/scripts/lib.sh", "echo lib\n")
	}
	return proj
}

var scriptPlaces = map[string]struct{ dir, config, command string }{
	"claude":      {".claude/hooks/kit/scripts", claudeSettings, `bash \"${CLAUDE_PROJECT_DIR}/.claude/hooks/kit/scripts/run.sh\" kit`},
	"codex":       {".codex/hooks/kit/scripts", codexHooks, "bash .codex/hooks/kit/scripts/run.sh kit"},
	"copilot":     {".github/hooks/scripts/kit/scripts", ".github/hooks/kit-kit.json", "bash .github/hooks/scripts/kit/scripts/run.sh kit"},
	"antigravity": {".agents/plugins/kit/hooks/scripts", ".agents/plugins/kit/hooks.json", "bash ./hooks/scripts/run.sh kit"},
}

func TestInstallHookScripts_CopiedAndNamed(t *testing.T) {
	for target, want := range scriptPlaces {
		t.Run(target, func(t *testing.T) {
			proj := scriptProject(t, target, "kit")
			run(t, 0, "install")
			wantIn(t, hookFile(t, want.config), want.command)
			for name, text := range map[string]string{"run.sh": "echo kit\n", "lib.sh": "echo lib\n"} {
				if got := hookFile(t, want.dir+"/"+name); got != text {
					t.Errorf("%s = %q, want %q", name, got, text)
				}
				wantIn(t, hookFile(t, "apm.lock.yaml"), want.dir+"/"+name)
			}
			run(t, 0, "audit")

			if err := os.Remove(filepath.FromSlash(want.dir + "/run.sh")); err != nil {
				t.Fatal(err)
			}
			run(t, 0, "install", "--frozen")
			if got := hookFile(t, want.dir+"/run.sh"); got != "echo kit\n" {
				t.Errorf("a frozen install left run.sh = %q", got)
			}

			writeCompileFile(t, proj, "kit/scripts/run.sh", "echo changed\n")
			if err := os.Remove(filepath.Join(proj, "kit", "scripts", "lib.sh")); err != nil {
				t.Fatal(err)
			}
			run(t, 0, "update")
			if got := hookFile(t, want.dir+"/run.sh"); got != "echo changed\n" {
				t.Errorf("update left run.sh = %q", got)
			}
			if got := hookFile(t, want.dir+"/lib.sh"); got != "<none>" {
				t.Errorf("update left lib.sh = %q", got)
			}

			run(t, 0, "uninstall", "./kit")
			if got := hookFile(t, want.dir+"/run.sh"); got != "<none>" {
				t.Errorf("uninstall left run.sh = %q", got)
			}
			if got := hookFile(t, want.config); got != "<none>" {
				t.Errorf("uninstall left %s = %s", want.config, got)
			}
		})
	}
}

func TestInstallHookScripts_ProjectHook(t *testing.T) {
	proj := hookProject(t, "claude, antigravity")
	writeCompileFile(t, proj, ".apm/hooks/own.json", hookSourceText("Stop", "bash ./own.sh && bash ${PLUGIN_ROOT}/tool.sh"))
	writeCompileFile(t, proj, ".apm/hooks/own.sh", "echo own\n")
	writeCompileFile(t, proj, "tool.sh", "echo tool\n")
	writeCompileFile(t, proj, "secret.txt", "secret\n")
	run(t, 0, "install")
	wantIn(t, hookFile(t, claudeSettings), `${CLAUDE_PROJECT_DIR}/.claude/hooks/proj/own.sh`, `${CLAUDE_PROJECT_DIR}/.claude/hooks/proj/tool.sh`)
	wantIn(t, hookFile(t, ".agents/hooks.json"), "bash ./hooks/proj/own.sh && bash ./hooks/proj/tool.sh")
	for _, f := range []string{".claude/hooks/proj/own.sh", ".claude/hooks/proj/tool.sh", ".agents/hooks/proj/own.sh", ".agents/hooks/proj/tool.sh"} {
		if hookFile(t, f) == "<none>" {
			t.Errorf("%s was not copied", f)
		}
	}
	if got := hookFile(t, ".claude/hooks/proj/secret.txt"); got != "<none>" {
		t.Errorf("a file the hook does not name was copied from the project root")
	}
	writeCompileFile(t, proj, ".apm/hooks/own.json", hookSourceText("Stop", "echo no script"))
	run(t, 0, "install")
	for _, f := range []string{".claude/hooks/proj/own.sh", ".agents/hooks/proj/own.sh"} {
		if got := hookFile(t, f); got != "<none>" {
			t.Errorf("%s stayed after the hook stopped naming it", f)
		}
	}
}

func TestInstallHookScripts_FileOfTheUser(t *testing.T) {
	scriptProject(t, "claude", "kit")
	const script = ".claude/hooks/kit/scripts/run.sh"
	writeCompileFile(t, ".", script, "echo mine\n")
	out := run(t, 0, "install")
	wantIn(t, out, "Skipped claude hook kit.json", script)
	if got := hookFile(t, script); got != "echo mine\n" {
		t.Errorf("run.sh = %q", got)
	}
	wantNotIn(t, hookFile(t, claudeSettings), "run.sh")
	run(t, 0, "install", "--force")
	if got := hookFile(t, script); got != "echo kit\n" {
		t.Errorf("--force left run.sh = %q", got)
	}
	wantIn(t, hookFile(t, claudeSettings), "run.sh")
}

func TestInstallHookScripts_ProjectAndPackageOfOneName(t *testing.T) {
	proj := scriptProject(t, "claude", "proj")
	writeCompileFile(t, proj, "hooks/own.json", hookSourceText("Stop", "bash ./scripts/run.sh own"))
	writeCompileFile(t, proj, "hooks/scripts/run.sh", "echo own\n")
	writeCompileFile(t, proj, ".apm/x/keep", "")
	out := run(t, 0, "install")
	wantIn(t, out, "Skipped claude hook", ".claude/hooks/proj/scripts/run.sh", "alias")
	settings := hookFile(t, claudeSettings)
	if strings.Count(settings, "run.sh") != 1 {
		t.Errorf("want one hook with run.sh:\n%s", settings)
	}
	script := hookFile(t, ".claude/hooks/proj/scripts/run.sh")
	if own := strings.Contains(settings, "run.sh\\\" own"); own != (script == "echo own\n") {
		t.Errorf("the hook and the script are of two sources: %q\n%s", script, settings)
	}
}

func TestInstallHookScripts_NothingOutsideThePackage(t *testing.T) {
	proj := hookProject(t, "claude, codex, copilot", "kit")
	writeCompileFile(t, proj, "secret.sh", "echo secret\n")
	writeCompileFile(t, proj, "kit/.apm/hooks/kit.json", hookSourceText("Stop", "bash ${PLUGIN_ROOT}/../secret.sh; bash ../secret.sh; bash ./../../../secret.sh; bash ./gone.sh"))
	out := run(t, 0, "install")
	wantIn(t, out, "Hook path escapes the package: ${PLUGIN_ROOT}/../secret.sh", "Hook script not found in the package: .apm/hooks/gone.sh")
	wantIn(t, hookFile(t, codexHooks), "${PLUGIN_ROOT}/../secret.sh", "./gone.sh")
	filepath.WalkDir(".", func(p string, d os.DirEntry, _ error) error {
		if d != nil && d.Name() == "secret.sh" && filepath.Dir(p) != "." {
			t.Errorf("copied to %s", p)
		}
		return nil
	})
}

func TestInstallHookScripts_LinksAreNotFollowedOut(t *testing.T) {
	proj := scriptProject(t, "claude", "kit")
	outside := t.TempDir()
	writeCompileFile(t, outside, "keep.txt", "keep\n")
	writeCompileFile(t, proj, ".claude/x", "")
	if err := os.Symlink(outside, filepath.FromSlash(".claude/hooks")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	run(t, 0, "install")
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 1 {
		t.Errorf("written through the link: %v %v", entries, err)
	}
	wantNotIn(t, hookFile(t, claudeSettings), "run.sh")
}

func TestInstallHookScripts_Mode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}
	proj := scriptProject(t, "claude", "kit")
	const script = ".claude/hooks/kit/scripts/run.sh"
	if err := os.Chmod(filepath.Join(proj, "kit/scripts/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}} {
		os.Remove(script)
		run(t, 0, args...)
		info, err := os.Stat(script)
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%v: %v %v, want 0755", args, info, err)
		}
	}
}

func TestInstallHookScripts_RoutedByName(t *testing.T) {
	proj := hookProject(t, "claude, codex, copilot", "kit")
	for name, command := range map[string]string{"hooks": "all", "hooks-claude": "for-claude", "kit-codex-copilot-hooks": "for-two"} {
		writeCompileFile(t, proj, "kit/hooks/"+name+".json", hookSourceText("Stop", "echo "+command))
	}
	if err := os.Remove(filepath.Join(proj, "kit", ".apm", "hooks", "kit.json")); err != nil {
		t.Fatal(err)
	}
	out := run(t, 0, "install")
	wantIn(t, hookFile(t, claudeSettings), "for-claude")
	wantNotIn(t, hookFile(t, claudeSettings), "echo all", "for-two")
	wantIn(t, hookFile(t, codexHooks), "for-two")
	wantNotIn(t, hookFile(t, codexHooks), "echo all", "for-claude")
	if got := hookFile(t, ".github/hooks/kit-hooks.json"); got != "<none>" {
		t.Errorf("copilot has the general hook too: %s", got)
	}
	wantIn(t, hookFile(t, ".github/hooks/kit-kit-codex-copilot-hooks.json"), "for-two")
	wantIn(t, out, "Hook file hooks-claude.json is installed for claude alone", "targets:")
}

func TestInstallHookScripts_ClaudePlugin(t *testing.T) {
	for name, hooks := range map[string]string{
		"inline":  `,"hooks":` + hookSourceText("Stop", "bash ${CLAUDE_PLUGIN_ROOT}/bin/run.sh"),
		"file":    `,"hooks":"./config/h.json"`,
		"default": "",
	} {
		t.Run(name, func(t *testing.T) {
			proj := hookProject(t, "claude", "kit")
			for _, f := range []string{"apm.yml", ".apm/hooks/kit.json", ".apm/hooks", ".apm"} {
				if err := os.Remove(filepath.Join(proj, "kit", filepath.FromSlash(f))); err != nil {
					t.Fatal(err)
				}
			}
			writeCompileFile(t, proj, "kit/.claude-plugin/plugin.json", `{"name":"kit","version":"1.0.0"`+hooks+`}`)
			writeCompileFile(t, proj, "kit/bin/run.sh", "echo run\n")
			if name != "inline" {
				at := map[string]string{"file": "kit/config/h.json", "default": "kit/hooks/hooks.json"}[name]
				writeCompileFile(t, proj, at, hookSourceText("Stop", "bash ${CLAUDE_PLUGIN_ROOT}/bin/run.sh"))
			}
			run(t, 0, "install")
			wantIn(t, hookFile(t, claudeSettings), `${CLAUDE_PROJECT_DIR}/.claude/hooks/kit/bin/run.sh`)
			if got := hookFile(t, ".claude/hooks/kit/bin/run.sh"); got != "echo run\n" {
				t.Errorf("run.sh = %q", got)
			}
		})
	}
}

func TestInstallHookScripts_Bundle(t *testing.T) {
	proj := hookProject(t, "claude, codex, copilot, antigravity")
	bundle := hookBundle(t, proj, "kit", "x")
	writeCompileFile(t, bundle, "hooks.json", hookSourceText("Stop", "bash ./run.sh"))
	writeCompileFile(t, bundle, "hooks/run.sh", "echo run\n")
	run(t, 0, "install", bundle)
	for config, script := range map[string]string{
		claudeSettings:                 ".claude/hooks/kit/run.sh",
		codexHooks:                     ".codex/hooks/kit/run.sh",
		".github/hooks/kit-hooks.json": ".github/hooks/scripts/kit/run.sh",
		".agents/hooks.json":           ".agents/hooks/kit/run.sh",
	} {
		wantIn(t, hookFile(t, config), strings.TrimPrefix(script, ".agents"))
		if got := hookFile(t, script); got != "echo run\n" {
			t.Errorf("%s = %q", script, got)
		}
	}
	for _, args := range [][]string{{"audit"}, {"install", "--frozen"}, {"install", bundle}} {
		run(t, 0, args...)
	}
}

func TestInstallHookScripts_AnOddNameStopsNoOtherHook(t *testing.T) {
	const targets = "claude, codex, copilot, antigravity"
	files := map[string]string{
		"a$b'c`d.sh": "echo odd\n",
		"a%b.cmd":    "@echo hi\n",
		"ok.sh":      "echo ok\n",
	}
	source := `{"hooks":{"Stop":[` +
		`{"type":"command","command":"sh './a$b'\\''c` + "`" + `d.sh'"},` +
		`{"type":"command","command":"echo","commandWindows":"\"./a%b.cmd\""},` +
		`{"type":"command","command":"sh ./ok.sh"},` +
		`{"type":"command","command":"echo plain"}]}}`
	check := func(out string, configs map[string]string) {
		t.Helper()
		wantIn(t, out, "the name of ./a%b.cmd holds a character")
		wantNotIn(t, out, "Skipped", "escapes the package")
		for config, scripts := range configs {
			text := hookFile(t, config)
			wantIn(t, text, `/ok.sh`, `echo plain`, `\"./a%b.cmd\"`, `d.sh`)
			wantNotIn(t, text, `sh ./ok.sh`, `sh './a$b`)
			for _, name := range []string{"a$b'c`d.sh", "ok.sh"} {
				wantIn(t, hookFile(t, scripts+"/"+name), files[name])
			}
		}
	}

	proj := hookProject(t, targets, "kit")
	for name, text := range files {
		writeCompileFile(t, proj, "kit/.apm/hooks/"+name, text)
	}
	writeCompileFile(t, proj, "kit/.apm/hooks/kit.json", source)
	check(run(t, 0, "install"), map[string]string{
		".claude/settings.json":          ".claude/hooks/kit",
		".codex/hooks.json":              ".codex/hooks/kit",
		".github/hooks/kit-kit.json":     ".github/hooks/scripts/kit",
		".agents/plugins/kit/hooks.json": ".agents/plugins/kit/hooks",
	})
	run(t, 0, "install", "--frozen")

	proj = hookProject(t, targets)
	bundled := map[string]string{"hooks/kit.json": source}
	for name, text := range files {
		bundled["hooks/"+name] = text
	}
	check(run(t, 0, "install", namedBundle(t, proj, "box", "v1", bundled)), map[string]string{
		".claude/settings.json":      ".claude/hooks/box",
		".codex/hooks.json":          ".codex/hooks/box",
		".github/hooks/box-kit.json": ".github/hooks/scripts/box",
		".agents/hooks.json":         ".agents/hooks/box",
	})
}
