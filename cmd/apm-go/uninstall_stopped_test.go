package main

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var sharedSlotSteps = []string{"apm_modules/%s", "new apm_modules/%s", "deployed files", "apm.lock.yaml", "backup of apm_modules", "apm.yml"}

type sharedSlotProject struct {
	*testing.T
	dir, home, slot string
}

func newSharedSlotProject(t *testing.T, slot string) sharedSlotProject {
	t.Helper()
	root := t.TempDir()
	p := sharedSlotProject{t, filepath.Join(root, "proj"), filepath.Join(root, "home"), slot}
	writeSharedLocalProject(t, p.dir, false)
	withSharedAgent(t, p.dir)
	if slot != "_local/dep" {
		for _, path := range []string{"apm.lock.yaml", "apm_modules"} {
			if err := os.RemoveAll(filepath.Join(p.dir, path)); err != nil {
				t.Fatal(err)
			}
		}
		writeCompileFile(t, p.dir, "b/other/apm.yml", "name: other\nversion: 2.0.0\n")
		writeCompileFile(t, p.dir, "b/other/.apm/skills/sb/SKILL.md", sharedSkillB)
		writeCompileFile(t, p.dir, "b/other/.apm/agents/rb.agent.md", sharedAgentB)
		writeCompileFile(t, p.dir, "apm_modules/"+slot+"/apm.yml", "name: other\nversion: 2.0.0\n")
		writeCompileFile(t, p.dir, "apm_modules/"+slot+"/.apm/skills/sb/SKILL.md", sharedSkillB)
		writeCompileFile(t, p.dir, "apm_modules/"+slot+"/.apm/agents/rb.agent.md", sharedAgentB)
		writeCompileFile(t, p.dir, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n"+
			"    - path: ./a/dep\n      alias: "+slot+"\n    - path: ./b/other\n      alias: "+slot+"\n")
		writeCompileFile(t, p.dir, "apm.lock.yaml", "lockfile_version: '1'\napm_version: dev\ndependencies:\n"+
			"- repo_url: _local/dep\n  alias: "+slot+"\n  name: other\n  version: 2.0.0\n  package_type: apm_package\n"+
			"  deployed_files:\n  - .claude/agents/rb.md\n  - .claude/skills/sb\n  - .claude/skills/sb/SKILL.md\n"+
			"  deployed_file_hashes:\n    .claude/agents/rb.md: "+sharedAgentHashB+"\n    .claude/skills/sb/SKILL.md: "+sharedHashB+"\n"+
			"  source: local\n  local_path: ./a/dep\n"+
			"- repo_url: _local/other\n  alias: "+slot+"\n  name: other\n  version: 2.0.0\n  package_type: apm_package\n"+
			"  source: local\n  local_path: ./b/other\n"+
			"deployments:\n"+
			"- kind: project-relative\n  target: claude\n  value: .claude/agents/rb.md\n  runtime: null\n  scope: project\n  owners:\n  - ./a/dep\n  active_owner: ./a/dep\n  content_hash: "+sharedAgentHashB+"\n"+
			"- kind: project-relative\n  target: claude\n  value: .claude/skills/sb\n  runtime: null\n  scope: project\n  owners:\n  - ./a/dep\n  active_owner: ./a/dep\n  content_hash: null\n"+
			"- kind: project-relative\n  target: claude\n  value: .claude/skills/sb/SKILL.md\n  runtime: null\n  scope: project\n  owners:\n  - ./a/dep\n  active_owner: ./a/dep\n  content_hash: "+sharedHashB+"\n")
	}
	writeCompileFile(t, p.dir, p.source()+"/.apm/agents/rb.agent.md", sharedAgentNewB)
	return p
}

func (p sharedSlotProject) source() string {
	if p.slot == "_local/dep" {
		return "b/dep"
	}
	return "b/other"
}

func (p sharedSlotProject) run(stopAt string, args ...string) childResult {
	p.Helper()
	res, err := runChild(p.dir, p.home, []string{childStopEnv + "=" + stopAt}, args...)
	if err != nil {
		p.Fatal(err)
	}
	return res
}

func (p sharedSlotProject) succeeds(args ...string) childResult {
	p.Helper()
	res := p.run("", args...)
	if res.code != 0 {
		p.Fatalf("%q: exit %d\n%s%s", args, res.code, res.stdout, res.stderr)
	}
	return res
}

func (p sharedSlotProject) tree() map[string]string {
	p.Helper()
	return treeSnapshot(p.T, p.dir)
}

func (p sharedSlotProject) sameTree(when string, want map[string]string) {
	p.Helper()
	got := p.tree()
	if mapsEqual(got, want) {
		return
	}
	for path, text := range want {
		if have, ok := got[path]; !ok || have != text {
			p.Errorf("%s: %s is %q, want %q", when, path, have, text)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			p.Errorf("%s: %s is there, want it gone", when, path)
		}
	}
}

func TestUninstall_KilledWhileItReplacesASharedDirectory(t *testing.T) {
	t.Parallel()
	for _, slot := range []string{"_local/dep", "shared"} {
		commands := [][]string{{"uninstall", "./a/dep"}, {"install"}, {"update"}}
		want := map[string]map[string]string{}
		codes := map[string]int{}
		for _, args := range commands {
			p := newSharedSlotProject(t, slot)
			codes[args[0]] = p.run("", args...).code
			if codes[args[0]] == 0 && args[0] != "uninstall" {
				p.succeeds("uninstall", "./a/dep")
			}
			want[args[0]] = p.tree()
		}
		if codes["uninstall"] != 0 {
			t.Fatalf("%s: uninstall exits %d", slot, codes["uninstall"])
		}
		for _, step := range sharedSlotSteps {
			step = strings.Replace(step, "%s", slot, 1)
			for _, args := range commands {
				t.Run(slot+"/"+step+"/"+args[0], func(t *testing.T) {
					t.Parallel()
					p := newSharedSlotProject(t, slot)
					if res := p.run(step, "uninstall", "./a/dep"); res.code != 9 {
						t.Fatalf("uninstall did not stop at %q: exit %d\n%s%s", step, res.code, res.stdout, res.stderr)
					}
					p.readOnlyCommandsLeaveIt()
					res := p.run("", args...)
					if res.code != codes[args[0]] {
						t.Fatalf("%q after a stop at %q: exit %d, want %d\n%s%s", args, step, res.code, codes[args[0]], res.stdout, res.stderr)
					}
					if args[0] == "uninstall" {
						p.sameTree("the same command again", want["uninstall"])
						p.succeeds("install", "--frozen")
						return
					}
					p.succeeds("uninstall", "./a/dep")
					if res.code == 0 {
						p.sameTree(args[0]+", then uninstall", want[args[0]])
					} else {
						p.sameTree(args[0]+", then uninstall", want["uninstall"])
					}
				})
			}
		}
	}
}

func TestUninstall_OfAnotherPackageSettlesAStoppedOne(t *testing.T) {
	t.Parallel()
	const slot = "apm_modules/_local/dep/.apm/agents/rb.agent.md"
	for _, tc := range []struct{ step, holds string }{
		{"apm_modules/_local/dep", ""},
		{"new apm_modules/_local/dep", ""},
		{"deployed files", ""},
		{"apm.lock.yaml", ""},
		{"backup of apm_modules", sharedAgentNewB},
		{"apm.yml", sharedAgentNewB},
	} {
		t.Run(tc.step, func(t *testing.T) {
			t.Parallel()
			p := newSharedSlotProject(t, "_local/dep")
			manifest := filepath.Join(p.dir, "apm.yml")
			writeCompileFile(t, p.dir, "apm.yml", readTestFile(t, manifest)+"  mcp:\n    - name: other\n      registry: false\n      transport: stdio\n      command: other\n")
			if tc.holds == "" {
				tc.holds = readTestFile(t, filepath.Join(p.dir, slot))
			}
			if res := p.run(tc.step, "uninstall", "./a/dep"); res.code != 9 {
				t.Fatalf("uninstall did not stop: exit %d\n%s", res.code, res.stdout)
			}
			p.succeeds("uninstall", "other")
			if got := readTestFile(t, filepath.Join(p.dir, slot)); got != tc.holds {
				t.Errorf("%s holds %q, want %q", slot, got, tc.holds)
			}
			for path := range p.tree() {
				if strings.Contains(path, ".apm-uninstall-") {
					t.Errorf("%s is left", path)
				}
			}
		})
	}
}

func (p sharedSlotProject) readOnlyCommandsLeaveIt() {
	p.Helper()
	before := p.tree()
	fresh := newSharedSlotProject(p.T, p.slot)
	for _, args := range [][]string{{"update", "--dry-run"}, {"deps", "list"}, {"deps", "tree"}, {"uninstall", "./a/dep", "--dry-run"}} {
		if got, want := p.run("", args...), fresh.run("", args...); got.code != want.code || strings.Contains(got.stdout, ".apm-uninstall-") && args[0] == "deps" {
			p.Errorf("%q after a stop: exit %d, want %d\n%s%s", args, got.code, want.code, got.stdout, got.stderr)
		}
	}
	p.sameTree("commands that only read", before)
	own := func(tree map[string]string) map[string]string {
		out := maps.Clone(tree)
		maps.DeleteFunc(out, func(path, _ string) bool { return !strings.HasPrefix(path, "apm_modules/.apm-uninstall-") })
		return out
	}
	p.run("", "install", "--frozen")
	if got := own(p.tree()); !mapsEqual(got, own(before)) {
		p.Errorf("a frozen install changed what the stopped uninstall left: %q", got)
	}
}

func TestUninstall_OldBackupOfASharedDirectoryStays(t *testing.T) {
	t.Parallel()
	const old = "apm_modules/_local/.dep.apm-uninstall-backup"
	for name, tc := range map[string]struct {
		missing bool
		says    string
	}{
		"beside a directory": {false, "Delete it if you do not need it, or move it out of apm_modules, and run the same command again."},
		"in place of one":    {true, "apm_modules/_local/dep is missing: rename " + old + " to apm_modules/_local/dep, and run the same command again."},
	} {
		t.Run(name, func(t *testing.T) {
			p := newSharedSlotProject(t, "_local/dep")
			writeCompileFile(t, p.dir, old+"/notes.md", "mine\n")
			if tc.missing {
				if err := os.RemoveAll(filepath.Join(p.dir, "apm_modules/_local/dep")); err != nil {
					t.Fatal(err)
				}
			}
			before := p.tree()
			res := p.run("", "uninstall", "./a/dep")
			if res.code != 1 || !strings.Contains(res.stdout, " x Error uninstalling packages: "+old+" is in the way.") || !strings.Contains(res.stdout, tc.says) {
				t.Errorf("exit %d, want 1 and what to do with %s\n%s", res.code, old, res.stdout)
			}
			p.sameTree("a refused uninstall", before)
		})
	}
}
