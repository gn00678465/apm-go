package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpdateDryRun_ExtraEntriesInAPackage(t *testing.T) {
	t.Parallel()
	const head = "name: proj\nversion: 1.0.0\ntargets: [claude]\n"
	apm := func(entry string) string { return head + "dependencies:\n  apm:\n" + entry }
	registry := func(t *testing.T, p *dryRunProject) string {
		archive := buildRegistryFixture(t)
		sum := sha256.Sum256(archive)
		srv := startE2EServer(t, archive, "sha256:"+hex.EncodeToString(sum[:]))
		writeTestFile(t, filepath.Join(p.home, ".apm", "config.json"), `{"experimental":{"registries":true}}`)
		return head + "registries:\n  local:\n    url: " + srv.URL + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n    - id: acme/sample\n      version: 1.0.0\n"
	}
	for _, kind := range []struct {
		name, entry, dir, row string
		reused                bool
	}{
		{name: "local", entry: "    - ./dep\n", dir: "_local/dep", row: " ~ ./dep (local files changed)"},
		{name: "local with an alias", entry: "    - path: ./dep\n      alias: other\n", dir: "other", row: "(local files changed)"},
		{name: "git without a ref", entry: "    - acme/remote\n", dir: "acme/remote", reused: true},
		{name: "git branch", entry: "    - acme/remote#main\n", dir: "acme/remote", reused: true},
		{name: "git tag", entry: "    - acme/remote#v1.0.0\n", dir: "acme/remote", reused: true},
		{name: "git semver", entry: "    - acme/remote#~1.0.0\n", dir: "acme/remote"},
		{name: "git semver with an alias", entry: "    - git: acme/remote\n      ref: ~1.0.0\n      alias: other\n", dir: "other"},
		{name: "subdirectory", entry: "    - git: acme/remote\n      path: sub/pkg\n", dir: "acme/remote/sub/pkg"},
		{name: "virtual file", entry: "    - git: acme/remote\n      path: one/x.prompt.md\n", dir: "acme/remote-x"},
		{name: "registry", dir: "acme/sample"},
	} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, dryRunLocalFiles())
			remote := filepath.Join(p.dir, "acme", "remote")
			subdirGitRepo(t, remote, map[string]string{
				"apm.yml":                        "name: remote\nversion: 1.0.0\n",
				".apm/agents/r.agent.md":         "---\nname: r\ndescription: d\n---\nr\n",
				"sub/pkg/apm.yml":                "name: pkg\nversion: 1.0.0\n",
				"sub/pkg/.apm/agents/q.agent.md": "---\nname: q\ndescription: d\n---\nq\n",
				"one/x.prompt.md":                "---\ndescription: d\n---\nx\n",
			})
			gitCmd(t, remote, "branch", "-M", "main")
			gitCmd(t, remote, "tag", "v1.0.0")
			manifest := apm(kind.entry)
			if kind.entry == "" {
				manifest = registry(t, p)
			}
			p.write(map[string]string{"apm.yml": manifest})
			p.install()
			p.dryRun(0, dryRunUpToDate)
			p.updateChangesNothing()

			module := filepath.Join(p.dir, "apm_modules", filepath.FromSlash(kind.dir))
			empty := filepath.Join(p.home, "empty")
			if err := os.MkdirAll(empty, 0o755); err != nil {
				t.Fatal(err)
			}
			link := func(name string, try func(target, link string) error) func() (string, bool) {
				return func() (string, bool) {
					at := filepath.Join(module, name)
					if err := try(empty, at); err != nil {
						t.Logf("%s: no such link here: %v", name, err)
						return at, false
					}
					return at, true
				}
			}
			file := func(rel string) func() (string, bool) {
				return func() (string, bool) {
					at := filepath.Join(module, filepath.FromSlash(rel))
					writeTestFile(t, at, "extra\n")
					return at, true
				}
			}
			for _, extra := range []struct {
				name string
				add  func() (string, bool)
				link bool
			}{
				{"bytecode", file("__pycache__/x.pyc"), false},
				{"pin", file(".apm-pin"), false},
				{"git directory", func() (string, bool) {
					at := filepath.Join(module, ".git")
					if _, err := os.Lstat(at); err == nil {
						return at, false
					}
					writeTestFile(t, filepath.Join(at, "extra"), "extra\n")
					return at, true
				}, false},
				{"empty directory", func() (string, bool) {
					at := filepath.Join(module, "hollow")
					return at, os.Mkdir(at, 0o755) == nil
				}, true},
				{"symlink", link("linked", os.Symlink), true},
				{"junction", link("joined", makeJunction), true},
			} {
				at, ok := extra.add()
				if !ok {
					continue
				}
				before := p.state()
				dry := p.run("update", "--dry-run")
				p.sameState("update --dry-run", before)
				if res := p.run("update"); res.code != 0 {
					t.Fatalf("%s: update exit = %d\n%s", extra.name, res.code, res.text())
				}
				_, err := os.Lstat(at)
				removed := os.IsNotExist(err)
				if said := dry.stdout != dryRunUpToDate; dry.code != 0 || said != removed {
					t.Errorf("%s: update removed it: %v, but update --dry-run (exit %d) printed:\n%s", extra.name, removed, dry.code, dry.text())
				}
				row := kind.row
				if row == "" {
					row = " ~ apm_modules/" + kind.dir + " (would be rewritten)"
				}
				if removed && !strings.Contains(dry.stdout, row) {
					t.Errorf("%s: update --dry-run printed %q, want the row %q", extra.name, dry.stdout, row)
				}
				if !removed && !(kind.reused && extra.link) {
					t.Errorf("%s: update kept %s", extra.name, at)
				}
				if !removed {
					if err := os.Remove(at); err != nil {
						t.Fatal(err)
					}
				}
			}
			p.dryRun(0, dryRunUpToDate)
		})
	}
}

func TestUpdateDryRun_DeployedFilesAreComparedByteForByte(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, dryRunLocalFiles())
	p.install()
	agent := filepath.Join(p.dir, ".claude", "agents", "own.md")
	data, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, agent, strings.ReplaceAll(string(data), "\n", "\r\n"))
	p.dryRun(0, dryRunPlan(" ~ .claude/agents/own.md (would be rewritten)"))
	p.agreesWithUpdate()

	for _, gone := range []struct{ dir, row string }{
		{".claude/skills/s", " ~ .claude/skills/s (would be rewritten)"},
		{".claude/agents", " ~ .claude/agents/a.md (would be rewritten)\n ~ .claude/agents/own.md (would be rewritten)"},
	} {
		if err := os.RemoveAll(filepath.Join(p.dir, filepath.FromSlash(gone.dir))); err != nil {
			t.Fatal(err)
		}
		p.dryRun(0, dryRunPlan(gone.row))
		p.agreesWithUpdate()
	}

	notes := filepath.Join(p.dir, ".claude", "skills", "s", "notes.md")
	mine := filepath.Join(p.dir, ".claude", "skills", "s", "mine.md")
	if err := os.Rename(notes, mine); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mine.md", notes); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	p.dryRun(0, dryRunPlan(" ~ .claude/skills/s (would be rewritten)"))
	p.agreesWithUpdate()
}

func makeJunction(target, link string) error {
	if runtime.GOOS != "windows" {
		return os.ErrInvalid
	}
	return runQuiet("cmd", "/c", "mklink", "/J", link, target)
}

func runQuiet(name string, args ...string) error { return exec.Command(name, args...).Run() }
