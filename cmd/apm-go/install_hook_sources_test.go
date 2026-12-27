package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const userClaudeSettings = `{
    "env": {"MINE": "1"},
    "hooks": {
        "Stop": [
            {"hooks": [{"type": "command", "command": "echo mine"}]}
        ]
    }
}
`

func hookedPackage(name string) map[string]string {
	return map[string]string{
		"apm.yml":                 "name: " + name + "\nversion: 1.0.0\n",
		".apm/hooks/h.json":       hookSourceText("Stop", "bash ./run.sh "+name),
		".apm/hooks/run.sh":       "echo " + name + "\n",
		".apm/hooks/lib/note.txt": name + "\n",
	}
}

func wantHooksOf(t *testing.T, what, name string) {
	t.Helper()
	settings := hookFile(t, claudeSettings)
	if !strings.Contains(settings, "echo mine") || !strings.Contains(settings, `"env": {"MINE": "1"}`) {
		t.Errorf("%s: the content of the user is gone:\n%s", what, settings)
	}
	if got := strings.Count(settings, "run.sh"); got != 1 || !strings.Contains(settings, "/.claude/hooks/"+name+"/run.sh") {
		t.Errorf("%s: %d hooks of packages, want the one of %s:\n%s", what, got, name, settings)
	}
	if got := hookFile(t, ".claude/hooks/"+name+"/run.sh"); got != "echo "+name+"\n" {
		t.Errorf("%s: the script of %s is %q", what, name, got)
	}
	if rows := readLock(t).HookConfigs[claudeSettings]; len(rows) != 1 || rows["acme/"+name] == "" {
		t.Errorf("%s: hook_configs has %v, want acme/%s alone", what, rows, name)
	}
}

func wantHooksGone(t *testing.T, what, name string) {
	t.Helper()
	mustNotExist(t, ".claude/hooks/"+name)
	if got := hookFile(t, claudeSettings); strings.Contains(got, "/hooks/"+name+"/") {
		t.Errorf("%s: a hook of %s is left:\n%s", what, name, got)
	}
}

func TestInstallHooks_PackageThatAnotherNeedsKeepsItsHooks(t *testing.T) {
	declaringProject(t)
	subdirGitRepo(t, "acme/hooked", hookedPackage("hooked"))
	subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n    - acme/hooked\n"))
	writeTestFile(t, claudeSettings, userClaudeSettings)
	writeDeclaring(t, "", "    - acme/hooked\n    - acme/par\n")
	wantRun(t, 0, "install")
	wantHooksOf(t, "install", "hooked")
	before := hookFile(t, claudeSettings)

	if out := wantRun(t, 0, "uninstall", "acme/hooked", "--dry-run"); strings.Contains(out, "settings.json") {
		t.Errorf("the dry run names the hooks that stay:\n%s", out)
	}
	out := wantRun(t, 0, "uninstall", "acme/hooked")
	if !strings.Contains(out, " i Kept acme/hooked: acme/par needs it\n") || strings.Contains(out, "Removed the hooks") {
		t.Errorf("uninstall printed\n%s", out)
	}
	wantHooksOf(t, "uninstall of the entry", "hooked")
	if got := hookFile(t, claudeSettings); got != before {
		t.Errorf("uninstall changed the settings:\n%s\nwant\n%s", got, before)
	}
	wantSettled(t)

	wantRun(t, 0, "uninstall", "acme/par")
	wantHooksGone(t, "uninstall of the last one", "hooked")
	if got := hookFile(t, claudeSettings); got != userClaudeSettings {
		t.Errorf("after the last uninstall:\n%s\nwant\n%s", got, userClaudeSettings)
	}
}

func TestInstallHooks_PluginThatMovesToAnotherPackage(t *testing.T) {
	server, _ := declaringProject(t)
	subdirGitRepo(t, "acme/hooked", hookedPackage("hooked"))
	subdirGitRepo(t, "acme/next", hookedPackage("next"))
	catalog := func(repo string) string { return strings.ReplaceAll(demoFromGit, "acme/demo", repo) }
	server.catalogs["acme/cat-a"] = catalog("acme/hooked")
	writeTestFile(t, claudeSettings, userClaudeSettings)
	writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
	wantRun(t, 0, "install")
	wantHooksOf(t, "install", "hooked")

	server.catalogs["acme/cat-a"] = catalog("acme/next")
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "--frozen")
	wantHooksOf(t, "install before the update", "hooked")

	before := projectState(t)
	if out := wantRun(t, 0, "update", "--dry-run"); !strings.Contains(out, "acme/next") {
		t.Errorf("the dry run printed\n%s", out)
	}
	if after := projectState(t); diffTrees(after, before) != "" {
		t.Errorf("the dry run changed\n%s", diffTrees(after, before))
	}
	wantRun(t, 0, "update")
	wantHooksOf(t, "update", "next")
	wantHooksGone(t, "update", "hooked")
	wantSettled(t)

	wantRun(t, 0, "uninstall", "demo@shop")
	wantHooksGone(t, "uninstall", "next")
	if got := hookFile(t, claudeSettings); got != userClaudeSettings {
		t.Errorf("after the uninstall:\n%s\nwant\n%s", got, userClaudeSettings)
	}
}

func TestInstallHooks_BranchThatMovesKeepsTheLockedHooks(t *testing.T) {
	declaringProject(t)
	subdirGitRepo(t, "acme/hooked", hookedPackage("hooked"))
	writeTestFile(t, claudeSettings, userClaudeSettings)
	writeDeclaring(t, "", "    - acme/hooked\n")
	wantRun(t, 0, "install")
	before, script := hookFile(t, claudeSettings), hookFile(t, ".claude/hooks/hooked/run.sh")

	writeTestFile(t, filepath.Join("acme", "hooked", ".apm", "hooks", "h.json"), hookSourceText("Stop", "bash ./run.sh newer"))
	writeTestFile(t, filepath.Join("acme", "hooked", ".apm", "hooks", "run.sh"), "echo newer\n")
	gitCmd(t, "acme/hooked", "commit", "-am", "newer")
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}} {
		removeInstalled(t)
		writeTestFile(t, claudeSettings, userClaudeSettings)
		wantRun(t, 0, args...)
		if hookFile(t, claudeSettings) != before || hookFile(t, ".claude/hooks/hooked/run.sh") != script {
			t.Errorf("%v in a fresh clone gave other hooks than the lock records:\n%s", args, hookFile(t, claudeSettings))
		}
	}

	if out := wantRun(t, 0, "update"); !strings.Contains(out, `run.sh" newer (h.json)`) {
		t.Errorf("update does not show the changed command:\n%s", out)
	}
	if got := hookFile(t, claudeSettings); strings.Count(got, "run.sh") != 1 || !strings.Contains(got, "newer") {
		t.Errorf("after update:\n%s", got)
	}
	if got := hookFile(t, ".claude/hooks/hooked/run.sh"); got != "echo newer\n" {
		t.Errorf("after update the script is %q", got)
	}
}
