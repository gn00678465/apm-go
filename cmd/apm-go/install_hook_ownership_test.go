package main

import (
	"os"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func TestInstallHooks_FrozenPutsBackASourceThatIsNotListed(t *testing.T) {
	proj := hookProject(t, "claude", "one", "two")
	run(t, 0, "install")
	const sidecar = ".claude/apm-hooks.json"
	text := hookFile(t, sidecar)
	writeCompileFile(t, proj, sidecar, strings.ReplaceAll(text, `"_apm_source": "_local/one"`, `"x": 1`))
	if hookFile(t, sidecar) == text {
		t.Fatalf("nothing to change in\n%s", text)
	}
	run(t, 0, "install", "--frozen")
	if got := hookFile(t, claudeSettings); strings.Count(got, "echo one") != 1 || strings.Count(got, "echo two") != 1 {
		t.Errorf("want each hook once:\n%s", got)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "install", "./one")
	run(t, 0, "install")
	if got := hookFile(t, claudeSettings); strings.Count(got, "echo one") != 1 || strings.Count(got, "echo two") != 1 {
		t.Errorf("want each hook once:\n%s", got)
	}
}

func TestInstallHooks_AKeyGivenTwice(t *testing.T) {
	proj := hookProject(t, "claude", "one")
	run(t, 0, "install")
	config, sidecar := hookFile(t, claudeSettings), hookFile(t, ".claude/apm-hooks.json")
	for rel, text := range map[string]string{
		claudeSettings:           strings.Replace(config, `"command": "echo one"`, `"command": "echo mine", "c\u006fmmand": "echo one"`, 1),
		".claude/apm-hooks.json": strings.Replace(sidecar, "{", `{"Stop": [], `, 1),
	} {
		writeCompileFile(t, proj, claudeSettings, config)
		writeCompileFile(t, proj, ".claude/apm-hooks.json", sidecar)
		writeCompileFile(t, proj, rel, text)
		for _, command := range [][]string{{"install"}, {"update"}} {
			wantIn(t, run(t, 0, command...), rel+" is ambiguous", "the hooks of _local/one are not installed")
			if got := hookFile(t, rel); got != text {
				t.Errorf("%v: %s became %s", command, rel, got)
			}
			if crlfLock(t, proj).HookConfigs[claudeSettings]["_local/one"] == "" {
				t.Errorf("%v: the lock forgot the hooks", command)
			}
		}
	}
	wantIn(t, run(t, 0, "uninstall", "./one"), "is ambiguous", "The hooks of _local/one may still be in it")
	if crlfLock(t, proj).HookConfigs[claudeSettings]["_local/one"] == "" {
		t.Error("uninstall: the lock forgot the hooks")
	}
}

func TestInstallHooks_AnEditedRecordKeepsTheHooks(t *testing.T) {
	for _, command := range [][]string{{"install"}, {"update"}, {"uninstall", "./one"}} {
		t.Run(command[0], func(t *testing.T) {
			proj := hookProject(t, "claude", "one", "two")
			writeCompileFile(t, proj, claudeSettings, `{"hooks":{"Stop":[{"matcher":"*","hooks":[{"type":"command","command":"echo user"}]}]}}`)
			writeCompileFile(t, proj, "one/.apm/hooks/one.json", `{"hooks":{"Stop":[{"matcher":"*","hooks":[{"type":"command","command":"echo one"}]}]}}`)
			run(t, 0, "install")
			const sidecar = ".claude/apm-hooks.json"
			writeCompileFile(t, proj, sidecar, strings.Replace(hookFile(t, sidecar), "echo one", "echo user", 1))
			if command[0] != "uninstall" {
				manifest := hookFile(t, "apm.yml")
				writeCompileFile(t, proj, "apm.yml", strings.Replace(manifest, "    - ./one\n", "", 1))
			}
			wantIn(t, run(t, 0, command...), claudeSettings, "_local/one", "by hand")
			wantIn(t, hookFile(t, claudeSettings), "echo user", "echo one", "echo two")
		})
	}
}

func TestInstallHookBundles_SettingsOfAnEarlierRelease(t *testing.T) {
	proj := hookProject(t, "claude")
	bundle := bundleOf(t, proj, "old", map[string]string{"settings.json": hookSourceText("Stop", "echo hidden")})
	text := `{"env":{"X":"mine"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo hidden"}]}]},"permissions":{"allow":["Bash"]}}`
	writeCompileFile(t, proj, claudeSettings, text)
	hash, err := lockfile.HashDeployedFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, proj, "apm.lock.yaml", "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- "+claudeSettings+"\nlocal_deployed_file_hashes:\n  "+claudeSettings+": "+hash+
		"\ndeployments:\n- kind: project-relative\n  target: claude\n  value: "+claudeSettings+"\n  runtime: null\n  scope: project\n  owners: [., local-bundle]\n  active_owner: local-bundle\n")
	run(t, 0, "install", bundle)
	if got, want := hookFile(t, claudeSettings), `{"env":{"X":"mine"},"permissions":{"allow":["Bash"]}}`; got != want {
		t.Errorf("settings %s, want %s", got, want)
	}
	if lock := hookFile(t, "apm.lock.yaml"); strings.Contains(lock, "settings.json") {
		t.Errorf("lock:\n%s", lock)
	}
}
