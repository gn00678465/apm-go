package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

func holdOpen(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	open := true
	release = func() {
		if open {
			open = false
			syscall.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

func TestUninstall_FileOpenInAnotherProgramIsFinishedByTheSameCommand(t *testing.T) {
	uninstallOrderProject(t)
	mustRunCLI(t, "uninstall", "./dep")
	want := uninstallOrderResult(t)
	for _, held := range []string{".claude/agents/helper.md", ".claude/agents/shared.md", "apm.lock.yaml"} {
		t.Run(held, func(t *testing.T) {
			uninstallOrderProject(t)
			release := holdOpen(t, held)
			stdout, _, code := runCompileCLI(t, "uninstall", "./dep")
			if code != 1 || !strings.Contains(stdout, " x Uninstall incomplete: ") || !strings.Contains(stdout, held) ||
				!strings.Contains(stdout, "retry the same uninstall command to finish it.") {
				t.Fatalf("exit %d, want 1 and the file named\n%s", code, stdout)
			}
			if !strings.Contains(readFileT(t, "apm.yml"), "- ./dep\n") || !strings.Contains(readFileT(t, "apm.lock.yaml"), "helper.md") {
				t.Error("apm.yml and the lock are to record the package still")
			}
			release()
			mustRunCLI(t, "uninstall", "./dep")
			if got := uninstallOrderResult(t); !mapsEqual(got, want) {
				t.Errorf("after the rerun:\n%v\nwant:\n%v", got, want)
			}
		})
	}
}

func TestUninstall_ModulesFileOpenInAnotherProgram(t *testing.T) {
	uninstallOrderProject(t)
	holdOpen(t, "apm_modules/_local/dep/apm.yml")
	stdout, stderr, code := runCompileCLI(t, "uninstall", "./dep")
	if code != 0 || stderr != "" || !strings.Contains(stdout, " ! Could not remove apm_modules/_local/dep: ") || strings.Contains(stdout, ".. The") {
		t.Errorf("exit %d, stderr %q, want 0 and a warning that names the directory\n%s", code, stderr, stdout)
	}
	if _, err := os.Stat("apm_modules/_local/dep/apm.yml"); err != nil {
		t.Fatalf("the open file is gone, so this did not test a failed removal: %v", err)
	}
	if lock := readFileT(t, "apm.lock.yaml"); strings.Contains(lock, "helper") || strings.Contains(readFileT(t, "apm.yml"), "- ./dep\n") {
		t.Errorf("the package is still recorded:\n%s", lock)
	}
}
