package main

import (
	"os"
	"strings"
	"testing"
)

const writeOrderManifest = "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm: []\n"

func writeOrderProject(t *testing.T, manifest string) {
	t.Helper()
	summaryProject(t, map[string]string{
		"apm.yml":                         manifest,
		"dep/apm.yml":                     "name: dep\nversion: 1.0.0\n",
		"dep/.apm/agents/helper.agent.md": summaryAgentFile("helper", "from package"),
	})
}

func TestInstallPkg_WritesManifestWhenTheLockAlreadyHasThePackage(t *testing.T) {
	writeOrderProject(t, writeOrderManifest)
	mustRunCLI(t, "install", "./dep")
	declared := readFileT(t, "apm.yml")
	if err := os.WriteFile("apm.yml", []byte(writeOrderManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustRunCLI(t, "install", "./dep")
	if got := readFileT(t, "apm.yml"); got != declared {
		t.Errorf("apm.yml after the second install:\n%s\nwant:\n%s", got, declared)
	}
	if !strings.Contains(out, " + Updated apm.yml with 1 new package(s)\n") {
		t.Errorf("the written package is not reported:\n%s", out)
	}
	mustRunCLI(t, "install")
	if _, err := os.Stat(".claude/agents/helper.md"); err != nil {
		t.Errorf("a plain install after it took the package's file away: %v", err)
	}
}

func TestInstallPkg_NothingToWriteKeepsManifestAndSaysNothing(t *testing.T) {
	for name, manifest := range map[string]string{
		"block list": "name:   p\nversion: 1.0.0\ntargets: [claude]   # mine\ndependencies:\n    apm:\n    -   ./dep\n",
		"flow list":  "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies: {apm: [./dep]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			writeOrderProject(t, manifest)
			for run := 1; run <= 2; run++ {
				out := mustRunCLI(t, "install", "./dep")
				if got := readFileT(t, "apm.yml"); got != manifest {
					t.Errorf("run %d changed apm.yml:\n%s\nwant:\n%s", run, got, manifest)
				}
				if strings.Contains(out, "Updated apm.yml") {
					t.Errorf("run %d says it updated apm.yml, which it did not write:\n%s", run, out)
				}
			}
		})
	}
}

func TestInstallPkg_FailedRunDoesNotSayItUpdatedTheManifest(t *testing.T) {
	const noTarget = "name: p\nversion: 1.0.0\ndependencies:\n  apm: []\n"
	for _, tc := range []struct {
		name, manifest string
		args           []string
		breakIt        func(t *testing.T)
		want           string
	}{
		{name: "no target", manifest: noTarget, args: []string{"install", "./dep"}, want: "no deployment target detected"},
		{name: "unreadable lock", manifest: writeOrderManifest, args: []string{"install", "./dep"}, want: "parse apm.lock.yaml",
			breakIt: func(t *testing.T) { writeTestFile(t, "apm.lock.yaml", "{ broken\n") }},
		{name: "apm.yml cannot be written", manifest: writeOrderManifest, args: []string{"install", "./dep"}, want: "write apm.yml",
			breakIt: func(t *testing.T) {
				if err := os.Chmod("apm.yml", 0o444); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod("apm.yml", 0o644) })
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeOrderProject(t, tc.manifest)
			if tc.breakIt != nil {
				tc.breakIt(t)
			}
			stdout, stderr, code := runCompileCLI(t, tc.args...)
			if code == 0 || !strings.Contains(stdout+stderr, tc.want) {
				t.Fatalf("exit %d, want a failure that says %q\n%s%s", code, tc.want, stdout, stderr)
			}
			if got := readFileT(t, "apm.yml"); got != tc.manifest {
				t.Errorf("apm.yml changed:\n%s", got)
			}
			for _, claim := range []string{"Updated apm.yml", "restored to its previous state"} {
				if strings.Contains(stdout, claim) {
					t.Errorf("%q is printed, and apm.yml was never written:\n%s", claim, stdout)
				}
			}
		})
	}
}

func TestInstallPkg_ManifestWriteFailureIsFinishedByTheSameCommand(t *testing.T) {
	writeOrderProject(t, writeOrderManifest)
	if err := os.Chmod("apm.yml", 0o444); err != nil {
		t.Fatal(err)
	}
	if stdout, _, code := runCompileCLI(t, "install", "./dep"); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, stdout)
	}
	if err := os.Chmod("apm.yml", 0o644); err != nil {
		t.Fatal(err)
	}
	mustRunCLI(t, "install", "./dep")
	if got := readFileT(t, "apm.yml"); !strings.Contains(got, "- ./dep\n") {
		t.Errorf("apm.yml lacks the package after the rerun:\n%s", got)
	}
}
