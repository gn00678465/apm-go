package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func failProjectWriteAt(t *testing.T, path string) (seen *[]string, heal func()) {
	t.Helper()
	seen = &[]string{}
	broken := true
	old := beforeProjectWrite
	beforeProjectWrite = func(p string) error {
		*seen = append(*seen, p)
		if broken && p == path {
			return errors.New("injected failure")
		}
		return nil
	}
	t.Cleanup(func() { beforeProjectWrite = old })
	return seen, func() { broken = false }
}

func uninstallOrderProject(t *testing.T) {
	t.Helper()
	summaryProject(t, map[string]string{
		"apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n    - ./other\n" +
			"  mcp:\n    - name: own\n      registry: false\n      transport: stdio\n      command: node\n",
		"dep/apm.yml":                       "name: dep\nversion: 1.0.0\n",
		"dep/.apm/agents/helper.agent.md":   summaryAgentFile("helper", "from dep"),
		"dep/.apm/agents/shared.agent.md":   summaryAgentFile("shared", "from dep"),
		"other/apm.yml":                     "name: other\nversion: 1.0.0\n",
		"other/.apm/agents/shared.agent.md": summaryAgentFile("shared", "from other"),
	})
	mustRunCLI(t, "install")
}

func uninstallOrderResult(t *testing.T) map[string]string {
	t.Helper()
	got := treeSnapshot(t, ".")
	for rel := range got {
		if strings.HasPrefix(rel, "apm_modules/") {
			delete(got, rel)
		}
	}
	return got
}

func TestUninstall_WritesLockThenManifestThenDropsTheModules(t *testing.T) {
	uninstallOrderProject(t)
	seen, _ := failProjectWriteAt(t, "")
	mustRunCLI(t, "uninstall", "./dep")
	want := []string{"deployed files", "apm.lock.yaml", "apm.yml", "apm_modules/_local/dep"}
	if !slices.Equal(*seen, want) {
		t.Errorf("uninstall writes in the order %q, want %q", *seen, want)
	}
}

func TestUninstall_FailureBetweenAnyTwoWritesIsFinishedByTheSameCommand(t *testing.T) {
	for _, args := range [][]string{{"uninstall", "./dep"}, {"uninstall", "own"}, {"uninstall", "./dep", "own", "./other"}} {
		t.Run(strings.Join(args[1:], " "), func(t *testing.T) {
			uninstallOrderProject(t)
			mustRunCLI(t, args...)
			want := uninstallOrderResult(t)
			for _, step := range []string{"deployed files", "apm.lock.yaml", "apm.yml"} {
				t.Run(step, func(t *testing.T) {
					uninstallOrderProject(t)
					_, heal := failProjectWriteAt(t, step)
					stdout, _, code := runCompileCLI(t, args...)
					if code != 1 || !strings.Contains(stdout, "injected failure") {
						t.Fatalf("exit %d, want 1 and the failure\n%s", code, stdout)
					}
					for _, claim := range []string{"Updated ", "Removed ", "Uninstall complete"} {
						if strings.Contains(stdout, claim) {
							t.Errorf("a run that failed at %s prints %q:\n%s", step, claim, stdout)
						}
					}
					heal()
					mustRunCLI(t, args...)
					if got := uninstallOrderResult(t); !mapsEqual(got, want) {
						t.Errorf("after the rerun:\n%v\nwant what an uninterrupted run leaves:\n%v", got, want)
					}
				})
			}
		})
	}
}

func TestUninstall_FileTheUserWroteAfterAStopStaysTheirs(t *testing.T) {
	const mine = "MY OWN NOTES\n"
	uninstallOrderProject(t)
	failProjectWriteAt(t, "apm.yml")
	if stdout, _, code := runCompileCLI(t, "uninstall", "./dep"); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, stdout)
	}
	writeTestFile(t, ".claude/agents/helper.md", mine)
	out := mustRunCLI(t, "install")
	if got := readFileT(t, ".claude/agents/helper.md"); got != mine {
		t.Errorf("install wrote over the user's file:\n%s\n%s", got, out)
	}
	if strings.Contains(readFileT(t, "apm.lock.yaml"), ".claude/agents/helper.md") {
		t.Error("the lock records the user's file")
	}
}

func TestUninstall_ModulesThatCannotBeRemovedAreAWarning(t *testing.T) {
	uninstallOrderProject(t)
	failProjectWriteAt(t, "apm_modules/_local/dep")
	stdout, stderr, code := runCompileCLI(t, "uninstall", "./dep")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q, want 0\n%s", code, stderr, stdout)
	}
	const warning = " ! Could not remove apm_modules/_local/dep: injected failure. The package is uninstalled; delete that directory by hand.\n"
	if !strings.Contains(stdout, warning) {
		t.Errorf("stdout lacks %q:\n%s", warning, stdout)
	}
	if strings.Contains(stdout, "not found in apm_modules/") || !strings.Contains(stdout, " + Uninstall complete: Removed 1 package(s) from apm.yml\n") {
		t.Errorf("the summary does not say what happened:\n%s", stdout)
	}
	for _, f := range []string{"apm.yml", "apm.lock.yaml"} {
		if strings.Contains(readFileT(t, f), "./dep") {
			t.Errorf("%s still has ./dep", f)
		}
	}
	if _, err := os.Stat(filepath.Join(".claude", "agents", "helper.md")); !os.IsNotExist(err) {
		t.Errorf("the deployed file is still there: %v", err)
	}
	mustRunCLI(t, "install")
	mustRunCLI(t, "install", "--frozen")
}

func TestUninstall_SharedLocalSlot_FailureIsFinishedByTheSameCommand(t *testing.T) {
	setup := func(t *testing.T) string {
		proj := sharedLocalProject(t, false)
		withSharedAgent(t, proj)
		writeCompileFile(t, proj, "b/dep/.apm/agents/rb.agent.md", sharedAgentNewB)
		return proj
	}
	proj := setup(t)
	mustRunCLI(t, "uninstall", "./a/dep")
	want := treeSnapshot(t, proj)
	for _, step := range []string{"deployed files", "apm.lock.yaml", "apm.yml"} {
		t.Run(step, func(t *testing.T) {
			proj := setup(t)
			modules := treeSnapshot(t, filepath.Join(proj, "apm_modules"))
			_, heal := failProjectWriteAt(t, step)
			if stdout, _, code := runCompileCLI(t, "uninstall", "./a/dep"); code != 1 {
				t.Fatalf("exit %d, want 1\n%s", code, stdout)
			}
			if got := treeSnapshot(t, filepath.Join(proj, "apm_modules")); step != "apm.yml" && !mapsEqual(got, modules) {
				t.Errorf("the shared directory did not get its original back: %v, want %v", got, modules)
			}
			heal()
			mustRunCLI(t, "uninstall", "./a/dep")
			if got := treeSnapshot(t, proj); !mapsEqual(got, want) {
				t.Errorf("after the rerun:\n%v\nwant:\n%v", got, want)
			}
		})
	}
}

func TestUninstall_ManifestFailureNamesACommandThatFinishes(t *testing.T) {
	for _, tc := range []struct {
		name, arg, says string
		lockExtra       string
	}{
		{name: "declared path", arg: "./dep", says: "retry the same uninstall command to finish it."},
		{name: "lock name", arg: "_local/dep", says: "run 'apm-go uninstall ./dep' to finish it."},
		{name: "marketplace", arg: "plug@market", says: "run 'apm-go uninstall ./dep' to finish it.",
			lockExtra: "  discovered_via: market\n  marketplace_plugin_name: plug\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uninstallOrderProject(t)
			if tc.lockExtra != "" {
				lock := strings.Replace(readFileT(t, "apm.lock.yaml"), "  local_path: ./dep\n", "  local_path: ./dep\n"+tc.lockExtra, 1)
				writeTestFile(t, "apm.lock.yaml", lock)
			}
			_, heal := failProjectWriteAt(t, "apm.yml")
			stdout, _, code := runCompileCLI(t, "uninstall", tc.arg)
			if code != 1 || !strings.Contains(stdout, tc.says) {
				t.Fatalf("exit %d, want 1 and %q\n%s", code, tc.says, stdout)
			}
			if strings.Contains(readFileT(t, "apm.lock.yaml"), "local_path: ./dep\n") || !strings.Contains(readFileT(t, "apm.yml"), "- ./dep\n") {
				t.Error("the message does not match the files: apm.yml is to declare the package and the lock is not to record it")
			}
			heal()
			again := tc.arg
			if strings.HasPrefix(tc.says, "run ") {
				again = "./dep"
			}
			mustRunCLI(t, "uninstall", again)
			if strings.Contains(readFileT(t, "apm.yml"), "- ./dep\n") {
				t.Error("the command the message names did not finish the uninstall")
			}
		})
	}
}

func TestUninstall_SharedLocalSlot_FailureWithoutModulesLeavesNone(t *testing.T) {
	for _, step := range []string{"deployed files", "apm.lock.yaml", ""} {
		t.Run("stops at "+step, func(t *testing.T) {
			proj := sharedLocalProject(t, false)
			if err := os.RemoveAll(filepath.Join(proj, "apm_modules")); err != nil {
				t.Fatal(err)
			}
			_, heal := failProjectWriteAt(t, step)
			stdout, _, code := runCompileCLI(t, "uninstall", "./a/dep")
			if step == "" {
				if code != 0 || readTestFile(t, "apm_modules/_local/dep/.apm/skills/sb/SKILL.md") != sharedSkillB {
					t.Fatalf("exit %d, want 0 and the package that stays in apm_modules\n%s", code, stdout)
				}
				return
			}
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s", code, stdout)
			}
			if _, err := os.Lstat("apm_modules"); !os.IsNotExist(err) {
				t.Errorf("the failed uninstall left apm_modules/, which was not there: %v", treeSnapshot(t, "apm_modules"))
			}
			heal()
			mustRunCLI(t, "uninstall", "./a/dep")
			if got := readTestFile(t, "apm_modules/_local/dep/.apm/skills/sb/SKILL.md"); got != sharedSkillB {
				t.Errorf("the package that stays has %q", got)
			}
		})
	}
}

func TestUninstall_FailedTrialDeployIsAWarning(t *testing.T) {
	uninstallOrderProject(t)
	writeTestFile(t, "apm_modules/_local/other/plugin.json", `{"name": "other", "agents": ["./missing.md"]}`)
	writeTestFile(t, "apm_modules/_local/other/apm.yml", "name: other\nversion: 1.0.0\n")
	if err := os.RemoveAll("apm_modules/_local/other/.apm"); err != nil {
		t.Fatal(err)
	}
	out := mustRunCLI(t, "uninstall", "./dep")
	if !strings.Contains(out, "declares missing 'agents' component path './missing.md'") {
		t.Errorf("uninstall does not say why no file was handed over:\n%s", out)
	}
	if strings.Contains(readTestFile(t, "apm.yml"), "./dep") || pathExists(".claude/agents/helper.md") {
		t.Error("the package was not removed")
	}
}
