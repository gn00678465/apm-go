package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const stagedMissingLine = " ! Skipping " + bundleStagedRule + ": apm.lock.yaml records it for an installed bundle, but it is missing; install the bundle again to have it in AGENTS.md\n"

func TestBundleStaged_CloneWithNothingElseToCompile(t *testing.T) {
	t.Parallel()
	for _, targets := range []string{"codex", "opencode", "claude, codex"} {
		t.Run(targets, func(t *testing.T) {
			t.Parallel()
			b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: ["+targets+"]\n", nil)
			b.run(t, "install", bundleArg)
			b.run(t, "compile")
			compiled := b.agentsMD(t)
			if !strings.Contains(compiled, "TS-RULE\n") {
				t.Fatalf("AGENTS.md:\n%s", compiled)
			}
			if err := os.RemoveAll(b.path("apm_modules")); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}} {
				if out := b.run(t, args...); strings.Contains(out, staleAgentsMDLine) || b.agentsMD(t) != compiled {
					t.Errorf("%v:\n%s", args, out)
				}
			}
			args := []string{"compile"}
			if strings.HasPrefix(targets, "claude") {
				args = append(args, "--target", "claude")
			}
			if out := b.run(t, args...); strings.Count(out, stagedMissingLine) != 1 {
				t.Errorf("compile of a clone:\n%s", out)
			}
			if got := b.agentsMD(t); strings.Contains(got, "TS-RULE") || !strings.HasPrefix(got, "# AGENTS.md\n") {
				t.Errorf("AGENTS.md:\n%s", got)
			}
			b.run(t, "install", bundleArg)
			b.run(t, "compile")
			if got := b.agentsMD(t); got != compiled {
				t.Errorf("after the bundle is installed again:\n%s\nwant:\n%s", got, compiled)
			}
		})
	}
}

func TestBundleStaged_OtherFilesAreNoContentToCompile(t *testing.T) {
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", map[string]string{
		"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_staged_files:\n- apm_modules/pub/.apm/instructions/notes.md\n- .claude/x.instructions.md\n",
	})
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "compile")
	if res.code != 1 || res.stdout != " x No instruction files found in .apm/ directory\n" {
		t.Errorf("compile: exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
}

func TestBundleStaged_ModuleDirectoryLinkedOutside(t *testing.T) {
	t.Parallel()
	const secret = "outside/.apm/instructions/ts.instructions.md"
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", map[string]string{secret: "SECRET\n"})
	b.run(t, "install", bundleArg)
	b.run(t, "compile")
	compiled := b.agentsMD(t)
	if err := os.RemoveAll(b.path("apm_modules/pub")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(b.root, "outside")
	linkDirectory(t, outside, b.path("apm_modules/pub"))
	real, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "compile")
	if want := " x compile: bundle pub: symlink apm_modules/pub resolves to " + real + ", outside apm_modules\n"; res.code != 1 || res.stdout != want {
		t.Errorf("compile: exit %d\n%s%s\nwant:\n%s", res.code, res.stdout, res.stderr, want)
	}
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"audit"}, {"install", bundleArg}, {"install", bundleArg, "--force"}} {
		if out := b.run(t, args...); strings.Contains(out, staleAgentsMDLine) {
			t.Errorf("%v:\n%s", args, out)
		}
		if got := b.agentsMD(t); got != compiled {
			t.Errorf("%v: AGENTS.md:\n%s", args, got)
		}
		if got, err := os.ReadFile(filepath.Join(b.root, filepath.FromSlash(secret))); err != nil || string(got) != "SECRET\n" {
			t.Errorf("%v: the file outside is %q, %v", args, got, err)
		}
	}
	if err := os.Remove(filepath.Join(b.root, filepath.FromSlash(secret))); err != nil {
		t.Fatal(err)
	}
	if res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "compile"); res.code != 1 || !strings.Contains(res.stdout, "outside apm_modules") {
		t.Errorf("compile with nothing behind the link: exit %d\n%s", res.code, res.stdout)
	}
}

func TestBundleStaged_LinkedApmModulesWorks(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", nil)
	b.run(t, "install", bundleArg)
	if err := os.Rename(b.path("apm_modules"), filepath.Join(b.root, "store")); err != nil {
		t.Fatal(err)
	}
	linkDirectory(t, filepath.Join(b.root, "store"), b.path("apm_modules"))
	b.run(t, "compile")
	if got := b.agentsMD(t); !strings.Contains(got, "TS-RULE\n") {
		t.Errorf("AGENTS.md:\n%s", got)
	}
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}} {
		if out := b.run(t, args...); strings.Contains(out, staleAgentsMDLine) || strings.Contains(out, "not on disk") {
			t.Errorf("%v:\n%s", args, out)
		}
	}
}

func TestBundleStaged_DirectoryOfAPackage(t *testing.T) {
	t.Parallel()
	const (
		project = "name: p\nversion: 1.0.0\ntargets: [codex]\n"
		agent   = ".codex/agents/a.toml"
	)
	skill := map[string]string{
		"agents/a.agent.md": summaryAgentFile("a", "a"), "instructions/ts.instructions.md": "RULE\n",
		"skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\n",
	}
	alias := func(name string) string {
		return project + "dependencies:\n  apm:\n    - {path: ../dep, alias: " + name + "}\n"
	}
	below := "lockfile_version: '1'\ndependencies:\n- repo_url: pub/repo\n  host: github.com\n  resolved_commit: " + strings.Repeat("a", 40) + "\n"
	tests := map[string]struct {
		manifest, lock, dir string
		args                []string
		folds               bool
	}{
		"apm.yml":                        {manifest: alias("pub"), dir: "pub"},
		"apm.yml, with --target":         {manifest: alias("pub"), dir: "pub", args: []string{"--target", "codex"}},
		"apm.yml, another case":          {manifest: alias("PUB"), dir: "PUB", folds: true},
		"the lock":                       {manifest: project, lock: strings.Replace(below, "pub/repo\n", "o/r\n  alias: pub\n", 1), dir: "pub"},
		"a package below, from the lock": {manifest: project, lock: below, dir: "pub/repo"},
		"a package below, from apm.yml":  {manifest: project + "dependencies:\n  apm: [pub/repo]\n", dir: "pub/repo"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.folds && !foldsCase(t) {
				t.Skip("the file system tells the two names apart")
			}
			t.Parallel()
			b := newBundleBox(t, tt.manifest, map[string]string{"dep/apm.yml": "name: dep\nversion: 1.0.0\n", "dep/.apm/agents/d.agent.md": summaryAgentFile("d", "d")})
			if tt.lock != "" {
				b.write(t, map[string]string{"proj/apm.lock.yaml": tt.lock})
			}
			bundle := b.packAs(t, "pack", "pub", skill)
			want := " ! the bundle's instructions for codex are not installed: apm.yml or apm.lock.yaml declares a package at apm_modules/" + tt.dir + ", and they would go to apm_modules/pub; give the package an alias or pack the bundle under another name\n"
			out := b.run(t, append([]string{"install", bundle}, tt.args...)...)
			if strings.Count(out, want) != 1 || strings.Contains(out, "is not in AGENTS.md yet") {
				t.Errorf("output:\n%s\nwant:\n%s", out, want)
			}
			if _, err := os.Stat(b.path("apm_modules/pub/.apm")); !os.IsNotExist(err) {
				t.Errorf("the staging directory: %v", err)
			}
			if lock := b.lock(t); len(lock.LocalStagedFiles) != 0 || !lock.LocalBundleFiles[agent] || !lock.LocalBundleFiles[".agents/skills/sk/SKILL.md"] {
				t.Errorf("staged %q, the bundle's %v", lock.LocalStagedFiles, lock.LocalBundleFiles)
			}
		})
	}
}

func TestBundleStaged_AnotherCaseIsAnotherDirectory(t *testing.T) {
	t.Parallel()
	if foldsCase(t) {
		t.Skip("the file system takes the two names for one")
	}
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\ndependencies:\n  apm:\n    - {path: ../dep, alias: PUB}\n", map[string]string{"dep/apm.yml": "name: dep\nversion: 1.0.0\n"})
	b.run(t, "install", bundleArg)
	if got := b.lock(t).LocalStagedFiles; !slices.Equal(got, []string{bundleStagedRule}) {
		t.Errorf("staged %q", got)
	}
}

func TestBundleStaged_PackageAddedLater(t *testing.T) {
	t.Parallel()
	const project = "name: p\nversion: 1.0.0\ntargets: [codex]\n"
	b := newBundleBox(t, project, map[string]string{"dep/apm.yml": "name: dep\nversion: 1.0.0\n", "dep/.apm/agents/d.agent.md": summaryAgentFile("d", "d")})
	b.run(t, "install", bundleArg)
	b.write(t, map[string]string{"proj/apm.yml": project + "dependencies:\n  apm:\n    - {path: ../dep, alias: pub}\n"})
	if out := b.run(t, "install"); !strings.Contains(out, " ! 1 file of a local bundle is not on disk;") {
		t.Errorf("install:\n%s", out)
	}
	out := b.run(t, "install", bundleArg)
	if !strings.Contains(out, "declares a package at apm_modules/pub,") || !strings.Contains(out, "apm.lock.yaml no longer records 1 file that is not on disk and not in this bundle\n") {
		t.Errorf("install of the bundle:\n%s", out)
	}
	if out := b.run(t, "install"); strings.Contains(out, "not on disk") {
		t.Errorf("install after it:\n%s", out)
	}
}
