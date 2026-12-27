package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func TestWriteFailure_HooksOfAnEarlierReleaseStayRecorded(t *testing.T) {
	holds := map[string]func(t *testing.T, proj string) (release func()){
		"config": func(t *testing.T, proj string) func() {
			return holdUnwritable(t, filepath.Join(proj, filepath.FromSlash(codexHooks)), true)
		},
		"directory": func(t *testing.T, proj string) func() { return holdUncreatable(t, filepath.Join(proj, ".codex")) },
	}
	for held, hold := range holds {
		for _, command := range []string{"install", "update"} {
			t.Run(command+"/"+held, func(t *testing.T) {
				proj := hookProject(t, "codex", "one")
				legacyHookLock(t, proj)
				writeCompileFile(t, proj, "one/.apm/hooks/one.json", hookSourceText("Stop", "echo changed"))
				failHookWrite(t, func() func() { return hold(t, proj) }, command)
				if hash := crlfLock(t, proj).Dependencies[0].DeployedHashes[codexHooks]; hash == "" {
					t.Errorf("the lock lost %s:\n%s", codexHooks, hookFile(t, "apm.lock.yaml"))
				}
				wantOnlyHook(t, "echo changed", "echo one", "install")
				run(t, 0, "uninstall", "./one")
				if got := hookFile(t, codexHooks); got != "<none>" {
					t.Errorf("uninstall left %s", got)
				}
			})
		}
		t.Run("bundle/"+held, func(t *testing.T) {
			proj := hookProject(t, "codex")
			writeCompileFile(t, proj, codexHooks, hookFile(t, filepath.Join(hookBundle(t, proj, "old", "first"), "hooks.json")))
			hash, err := lockfile.HashDeployedFile(codexHooks)
			if err != nil {
				t.Fatal(err)
			}
			writeCompileFile(t, proj, "apm.lock.yaml", "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- "+codexHooks+"\nlocal_deployed_file_hashes:\n  "+codexHooks+": "+hash+
				"\ndeployments:\n- kind: project-relative\n  target: codex\n  value: "+codexHooks+"\n  runtime: null\n  scope: project\n  owners: [., local-bundle]\n  active_owner: local-bundle\n")
			bundle := hookBundle(t, proj, "kit", "second")
			failHookWrite(t, func() func() { return hold(t, proj) }, "install", bundle)
			wantOnlyHook(t, "echo second", "echo first", "install", bundle)
		})
	}
}

func failHookWrite(t *testing.T, hold func() (release func()), command ...string) {
	t.Helper()
	before := hookFile(t, codexHooks)
	release := hold()
	defer release()
	out := run(t, 1, command...)
	wantIn(t, out, ".codex/")
	wantNotIn(t, out, "written to "+codexHooks, "Removed the hooks")
	if got := hookFile(t, codexHooks); got != before {
		t.Errorf("the failed %s left %s, want %s", strings.Join(command, " "), got, before)
	}
}

func wantOnlyHook(t *testing.T, want, gone string, command ...string) {
	t.Helper()
	wantNotIn(t, run(t, 0, command...), "was changed")
	if got := hookFile(t, codexHooks); strings.Count(got, want) != 1 || strings.Contains(got, gone) {
		t.Errorf("want one %q and no %q:\n%s", want, gone, got)
	}
	run(t, 0, "install", "--frozen")
}
