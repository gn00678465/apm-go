package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

const (
	ownerManifest = "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../dep\n"
	missingFive   = " ! 5 files of a local bundle are not on disk; run 'apm-go install <bundle>' with that bundle to restore them\n"
)

var ownerBundleFiles = map[string]string{
	".claude/agents/rev.md":      "---\nname: rev\ndescription: d\n---\nAGENT\n",
	".claude/commands/do.md":     "---\ndescription: d\n---\n\nDO",
	".claude/rules/ts.md":        bundleClaudeRule,
	".claude/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nSK\n",
	".claude/skills/sk/ref/a.md": "REF\n",
}

func newOwnerBox(t *testing.T, files map[string]string) staleBox {
	t.Helper()
	all := map[string]string{
		"pub/.apm/agents/rev.agent.md":               ownerBundleFiles[".claude/agents/rev.md"],
		"pub/.apm/prompts/do.prompt.md":              "---\ndescription: d\n---\nDO\n",
		"pub/.apm/skills/sk/ref/a.md":                "REF\n",
		"dep/apm.yml":                                "name: dep\nversion: 1.0.0\n",
		"dep/.apm/instructions/dep.instructions.md":  "DEP\n",
		"proj/.apm/instructions/own.instructions.md": "OWN\n",
	}
	maps.Copy(all, files)
	return newBundleBox(t, ownerManifest, all)
}

func (b staleBox) repack(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	return b.packAs(t, name, name, files)
}

func (b staleBox) packAs(t *testing.T, dir, name string, files map[string]string) string {
	t.Helper()
	all := map[string]string{dir + "/apm.yml": "name: " + name + "\nversion: 1.0.0\nlicense: MIT\ndependencies:\n  apm: []\n"}
	for rel, content := range files {
		all[dir+"/.apm/"+rel] = content
	}
	b.write(t, all)
	res := mustRunChild(t, filepath.Join(b.root, dir), filepath.Join(b.root, "home"), nil, "pack")
	if res.code != 0 {
		t.Fatalf("pack: exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	return "../" + dir + "/build/" + name + "-1.0.0"
}

func (b staleBox) read(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(b.path(rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (b staleBox) clone(t *testing.T) {
	t.Helper()
	for _, dir := range []string{".claude", "apm_modules"} {
		if err := os.RemoveAll(b.path(dir)); err != nil {
			t.Fatal(err)
		}
	}
}

func (b staleBox) checkBundle(t *testing.T, step string, want map[string]string) {
	t.Helper()
	for f, content := range want {
		if got, err := os.ReadFile(b.path(f)); err != nil || string(got) != content {
			t.Errorf("%s: %s = %q, %v; want %q", step, f, got, err, content)
		}
	}
	b.checkRecorded(t, step, slices.Collect(maps.Keys(want)))
}

func (b staleBox) checkRecorded(t *testing.T, step string, want []string) {
	t.Helper()
	slices.Sort(want)
	lock := b.lock(t)
	if got := slices.Sorted(maps.Keys(lock.LocalBundleFiles)); !slices.Equal(got, want) {
		t.Errorf("%s: the lock gives the bundle %q, want %q", step, got, want)
	}
	for _, f := range want {
		if !slices.Contains(lock.LocalDeployedFiles, f) || lock.LocalDeployedHashes[f] == "" {
			t.Errorf("%s: %s is not in local_deployed_files with a hash", step, f)
		}
	}
	for _, dep := range lock.Dependencies {
		for _, f := range dep.DeployedFiles {
			if slices.Contains(want, f) {
				t.Errorf("%s: %s is recorded for %s too", step, f, dep.RepoURL)
			}
		}
	}
}

func TestBundleOwner_LockRow(t *testing.T) {
	t.Parallel()
	b := newOwnerBox(t, nil)
	b.run(t, "install", bundleArg)
	want := `- kind: project-relative
  target: claude
  value: .claude/commands/do.md
  runtime: null
  scope: project
  owners:
  - .
  - local-bundle
  active_owner: local-bundle
  content_hash: ` + lockfile.HashBytes([]byte(ownerBundleFiles[".claude/commands/do.md"])) + "\n"
	if lock := b.read(t, "apm.lock.yaml"); !strings.Contains(lock, want) {
		t.Errorf("no row\n%s\nin:\n%s", want, lock)
	}
}

func TestBundleOwner_CommandsKeepTheBundle(t *testing.T) {
	t.Parallel()
	b := newOwnerBox(t, nil)
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	b.checkBundle(t, "install of the bundle", ownerBundleFiles)
	lock := b.read(t, "apm.lock.yaml")
	for _, args := range [][]string{{"install"}, {"install", "../dep"}, {"update"}, {"update", "../dep"}, {"install", "--frozen"}, {"audit"}, {"install", bundleArg}} {
		if out := b.run(t, args...); strings.Contains(out, "stale") || strings.Contains(out, "not on disk") {
			t.Errorf("%v:\n%s", args, out)
		}
		b.checkBundle(t, strings.Join(args, " "), ownerBundleFiles)
		if got := b.read(t, "apm.lock.yaml"); got != lock {
			t.Errorf("%v wrote the lock again:\n%s\nwas:\n%s", args, got, lock)
		}
	}
	b.run(t, "uninstall", "../dep")
	b.checkBundle(t, "uninstall ../dep", ownerBundleFiles)
	b.run(t, "install", "--frozen")
	if out := b.run(t, "uninstall", bundleArg); !strings.Contains(out, "not found in apm.yml") {
		t.Errorf("uninstall of the bundle:\n%s", out)
	}
	b.checkBundle(t, "uninstall of the bundle", ownerBundleFiles)
}

func TestBundleOwner_Clone(t *testing.T) {
	t.Parallel()
	b := newOwnerBox(t, nil)
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	third := b.repack(t, "third", map[string]string{"prompts/other.prompt.md": "---\ndescription: d\n---\nTHIRD\n"})
	b.run(t, "install", third)
	lock := b.read(t, "apm.lock.yaml")
	both := maps.Clone(ownerBundleFiles)
	both[".claude/commands/other.md"] = "---\ndescription: d\n---\n\nTHIRD"
	b.checkBundle(t, "both bundles", both)

	b.clone(t)
	before := b.files(t)
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", "--frozen")
	want := " x frozen install: apm.lock.yaml records 6 files of a local bundle that are not on disk, and a frozen install cannot restore them.\n" +
		"  - .claude/agents/rev.md\n  - .claude/commands/do.md\n  - .claude/commands/other.md\n  - .claude/rules/ts.md\n  - .claude/skills/sk/SKILL.md\n  - .claude/skills/sk/ref/a.md\n" +
		" i Run 'apm-go install <bundle>' with that bundle, or commit the deployed files together with apm.lock.yaml.\n"
	if res.code != 1 || res.stdout != want {
		t.Errorf("frozen install of a clone: exit %d\n%s\nwant:\n%s", res.code, res.stdout, want)
	}
	if got := b.files(t); !slices.Equal(got, before) {
		t.Errorf("the frozen install left %v, want %v", got, before)
	}

	warning := strings.Replace(missingFive, "5", "6", 1)
	for _, args := range [][]string{{"install"}, {"install"}, {"install", "../dep"}, {"update"}, {"update", "../dep"}} {
		if out := b.run(t, args...); strings.Count(out, "not on disk") != 1 || !strings.Contains(out, warning) {
			t.Errorf("%v of a clone:\n%s", args, out)
		}
		if got := b.read(t, "apm.lock.yaml"); got != lock {
			t.Errorf("%v of a clone wrote the lock again:\n%s\nwas:\n%s", args, got, lock)
		}
	}

	b.run(t, "install", bundleArg)
	b.run(t, "install", third)
	b.checkBundle(t, "both bundles installed again", both)
	b.run(t, "install", "--frozen")
	if out := b.run(t, "install"); strings.Contains(out, "not on disk") {
		t.Errorf("install with every file in place:\n%s", out)
	}
}

func TestBundleOwner_CloneOfABundleAlone(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil)
	b.run(t, "install", bundleArg)
	lock := b.read(t, "apm.lock.yaml")
	b.clone(t)
	if res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", "--frozen"); res.code != 1 || !strings.Contains(res.stdout, "2 files of a local bundle") {
		t.Errorf("frozen install: exit %d\n%s", res.code, res.stdout)
	}
	if out := b.run(t, "install"); !strings.Contains(out, " ! 2 files of a local bundle are not on disk; ") {
		t.Errorf("install:\n%s", out)
	}
	if got := b.read(t, "apm.lock.yaml"); got != lock {
		t.Errorf("install wrote the lock again:\n%s", got)
	}
	b.run(t, "install", bundleArg)
	b.run(t, "install", "--frozen")
}

func TestBundleOwner_NewVersionWithoutAFile(t *testing.T) {
	t.Parallel()
	const agent = ".claude/agents/rev.md"
	for _, how := range []string{"the file deleted", "a file in the place of its directory"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, nil)
			b.run(t, "install")
			b.run(t, "install", bundleArg)
			next := b.repack(t, "next", map[string]string{"prompts/do.prompt.md": "---\ndescription: d\n---\nDO TWO\n"})
			want := maps.Clone(ownerBundleFiles)
			want[".claude/commands/do.md"] = "---\ndescription: d\n---\n\nDO TWO"
			b.run(t, "install", next)
			b.checkBundle(t, "a bundle without the agent", want)
			b.run(t, "install", "--frozen")

			if err := os.Remove(b.path(agent)); err != nil {
				t.Fatal(err)
			}
			if how != "the file deleted" {
				if err := os.Remove(b.path(".claude/agents")); err != nil {
					t.Fatal(err)
				}
				b.write(t, map[string]string{"proj/.claude/agents": "MINE\n"})
			}
			if out := b.run(t, "install"); !strings.Contains(out, " ! 1 file of a local bundle is not on disk; run 'apm-go install <bundle>' with that bundle to restore it\n") {
				t.Errorf("install after it:\n%s", out)
			}
			b.checkRecorded(t, "install after it", slices.Collect(maps.Keys(want)))
			if out := b.run(t, "install", next); !strings.Contains(out, " i apm.lock.yaml no longer records 1 file that is not on disk and not in this bundle\n  - "+agent+"\n") {
				t.Errorf("the bundle again:\n%s", out)
			}
			delete(want, agent)
			b.checkBundle(t, "the bundle again", want)
			b.run(t, "install", "--frozen")
			if how != "the file deleted" && b.read(t, ".claude/agents") != "MINE\n" {
				t.Errorf(".claude/agents = %q", b.read(t, ".claude/agents"))
			}
		})
	}
}

func TestBundleOwner_MissingRecordGoesWhenEveryFileIsKept(t *testing.T) {
	t.Parallel()
	const rule, agent = ".claude/rules/ts.md", ".claude/agents/rev.md"
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil)
	b.run(t, "install", b.repack(t, "first", map[string]string{"agents/rev.agent.md": ownerBundleFiles[agent], "instructions/ts.instructions.md": bundleRuleSource}))
	if err := os.Remove(b.path(rule)); err != nil {
		t.Fatal(err)
	}
	b.write(t, map[string]string{"proj/" + agent: "MINE\n"})
	next := b.repack(t, "next", map[string]string{"agents/rev.agent.md": "---\nname: rev\ndescription: d\n---\nTWO\n"})
	out := b.run(t, "install", next)
	if !strings.Contains(out, keptLine(agent)) || !strings.Contains(out, " i apm.lock.yaml no longer records 1 file that is not on disk and not in this bundle\n  - "+rule+"\n") {
		t.Errorf("output:\n%s", out)
	}
	b.checkRecorded(t, "the next bundle", []string{agent})
}

func TestBundleOwner_SharedSkillKeepsItsTargetInTheLock(t *testing.T) {
	t.Parallel()
	const skill = ".agents/skills/sk/SKILL.md"
	b := newBundleBox(t, "name: p\nversion: 1.0.0\n", nil)
	b.run(t, "install", bundleArg, "--target", "copilot")
	target := b.lock(t).PathTargets[skill]
	for _, to := range []string{"codex", "opencode", "copilot"} {
		b.write(t, map[string]string{"proj/.apm/skills/" + to + "/SKILL.md": "---\nname: " + to + "\ndescription: d\n---\n"})
		b.run(t, "install", "--target", to)
		lock := b.lock(t)
		if got := lock.PathTargets[skill]; got != target || target == "" || !lock.LocalBundleFiles[skill] {
			t.Errorf("after --target %s the lock gives %s to the target %q, want %q", to, skill, got, target)
		}
	}
}

func TestBundleOwner_MissingFileOfAnotherTargetStaysRecorded(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\n", nil)
	b.run(t, "install", bundleArg, "--target", "claude,copilot,codex")
	recorded := slices.Collect(maps.Keys(b.lock(t).LocalBundleFiles))
	staged := b.lock(t).LocalStagedFiles
	for _, dir := range []string{".claude", ".github", ".agents", "apm_modules"} {
		if err := os.RemoveAll(b.path(dir)); err != nil {
			t.Fatal(err)
		}
	}
	b.run(t, "install", bundleArg, "--target", "claude")
	b.checkRecorded(t, "--target claude", recorded)
	if got := b.lock(t).LocalStagedFiles; len(got) == 0 || !slices.Equal(got, staged) {
		t.Errorf("staged files %q, want %q", got, staged)
	}
}

func TestBundleOwner_ProjectOrPackageTakesTheName(t *testing.T) {
	t.Parallel()
	const (
		rule  = "RULE OF THE OTHER\n"
		skill = "---\nname: sk\ndescription: d\n---\nSK OF THE OTHER\n"
		doIt  = "---\ndescription: d\n---\nDO OF THE OTHER\n"
	)
	taken := map[string]string{".claude/rules/ts.md": rule, ".claude/commands/do.md": "---\ndescription: d\n---\n\nDO OF THE OTHER", ".claude/skills/sk/SKILL.md": skill}
	left := maps.Clone(ownerBundleFiles)
	for f := range taken {
		delete(left, f)
	}
	for _, src := range []string{"proj", "dep"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, nil)
			b.run(t, "install")
			b.run(t, "install", bundleArg)
			b.write(t, map[string]string{
				"proj/.claude/rules/ts.md":                    "EDITED\n",
				src + "/.apm/instructions/ts.instructions.md": rule,
				src + "/.apm/skills/sk/SKILL.md":              skill,
				src + "/.apm/prompts/do.prompt.md":            doIt,
			})
			check := func(step string) {
				t.Helper()
				for f, content := range taken {
					if got := b.read(t, f); got != content {
						t.Errorf("%s: %s = %q, want %q", step, f, got, content)
					}
				}
				b.checkBundle(t, step, left)
				b.run(t, "install", "--frozen")
				b.run(t, "audit")
			}
			b.run(t, "install")
			check("install")

			b.run(t, "install", bundleArg, "--force")
			b.checkBundle(t, "the bundle with --force", ownerBundleFiles)
			b.run(t, "install", "--frozen")
			b.run(t, "install")
			check("install after --force")
			lock := b.read(t, "apm.lock.yaml")
			b.run(t, "install")
			check("second install after --force")
			if got := b.read(t, "apm.lock.yaml"); got != lock {
				t.Errorf("the second install wrote the lock again:\n%s\nwas:\n%s", got, lock)
			}

			if src == "dep" {
				b.run(t, "uninstall", "../dep")
			} else {
				if err := os.RemoveAll(b.path(".apm")); err != nil {
					t.Fatal(err)
				}
				b.run(t, "install")
			}
			for f := range taken {
				if _, err := os.Stat(b.path(f)); !os.IsNotExist(err) {
					t.Errorf("%s is still there: %v", f, err)
				}
			}
			b.checkBundle(t, "the other gone", left)
			b.run(t, "install", "--frozen")
		})
	}
}

func TestBundleOwner_LockOfAnEarlierVersion(t *testing.T) {
	t.Parallel()
	b := newOwnerBox(t, nil)
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	unmarked := strings.NewReplacer("  - local-bundle\n", "", "active_owner: local-bundle\n", "active_owner: .\n").Replace(b.read(t, "apm.lock.yaml"))
	b.write(t, map[string]string{"proj/apm.lock.yaml": unmarked})
	b.checkRecorded(t, "a lock with no owner", nil)
	b.run(t, "install", bundleArg)
	b.checkBundle(t, "the bundle again", ownerBundleFiles)
	b.run(t, "install")
	b.checkBundle(t, "install after it", ownerBundleFiles)
}

func TestBundleOwner_MCPConfigIsNoBundleFile(t *testing.T) {
	t.Parallel()
	b := newOwnerBox(t, map[string]string{"pub/.mcp.json": `{"mcpServers": {"srv": {"type": "stdio", "command": "echo"}}}`})
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	config := b.read(t, ".mcp.json")
	if !strings.Contains(config, `"srv"`) {
		t.Fatalf(".mcp.json:\n%s", config)
	}
	b.checkBundle(t, "install of the bundle", ownerBundleFiles)
	lock := b.read(t, "apm.lock.yaml")
	if strings.Contains(lock, ".mcp.json") {
		t.Errorf("the lock records .mcp.json:\n%s", lock)
	}
	b.run(t, "install")
	if b.read(t, ".mcp.json") != config || b.read(t, "apm.lock.yaml") != lock {
		t.Errorf("install changed the bundle's server or the lock:\n%s\n%s", b.read(t, ".mcp.json"), b.read(t, "apm.lock.yaml"))
	}
}

func TestBundleOwner_EditedFile(t *testing.T) {
	t.Parallel()
	const rule = ".claude/rules/ts.md"
	b := newOwnerBox(t, nil)
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	lock := b.read(t, "apm.lock.yaml")
	b.write(t, map[string]string{"proj/" + rule: "EDITED\n"})
	b.run(t, "install")
	if b.read(t, rule) != "EDITED\n" || b.read(t, "apm.lock.yaml") != lock {
		t.Errorf("install changed the edited file or its record: %q\n%s", b.read(t, rule), b.read(t, "apm.lock.yaml"))
	}
	for _, args := range [][]string{{"audit"}, {"install", "--frozen"}} {
		res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, args...)
		if res.code != 1 || !strings.Contains(res.stdout+res.stderr, rule+" expected sha256:") {
			t.Errorf("%v: exit %d\n%s%s", args, res.code, res.stdout, res.stderr)
		}
	}
}

func TestBundleOwner_UpdateDryRunAgreesWithUpdate(t *testing.T) {
	t.Parallel()
	const upToDate = " i Already up to date\n"
	for _, tc := range []struct{ name, manifest string }{
		{"claude", ownerManifest},
		{"staged files", strings.Replace(ownerManifest, "[claude]", "[claude, codex]", 1)},
		{"no package", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newOwnerBox(t, map[string]string{"proj/apm.yml": tc.manifest})
			b.run(t, "install")
			b.run(t, "install", bundleArg)
			b.run(t, "update")
			lock := b.read(t, "apm.lock.yaml")
			if out := b.run(t, "update", "--dry-run"); out != upToDate {
				t.Errorf("with the bundle's files in place:\n%s", out)
			}
			agent := ".claude/agents/rev.md"
			if err := os.Remove(b.path(agent)); err != nil {
				t.Fatal(err)
			}
			if out := b.run(t, "update", "--dry-run"); out != upToDate {
				t.Errorf("with a file of the bundle gone:\n%s", out)
			}
			b.run(t, "update")
			if got := b.read(t, "apm.lock.yaml"); got != lock {
				t.Errorf("update wrote the lock again:\n%s", got)
			}
			b.write(t, map[string]string{"proj/.apm/agents/rev.agent.md": "---\nname: rev\ndescription: mine\n---\nMINE\n"})
			if out, want := b.run(t, "update", "--dry-run"), " ~ <project root> (local files changed)\n"; !strings.Contains(out, want) {
				t.Errorf("with an agent of that name in the project:\n%s\nwant %q", out, want)
			}
		})
	}
}
