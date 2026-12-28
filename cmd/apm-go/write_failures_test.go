package main

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

var lockNotes = regexp.MustCompile(`"(lock|sum) sha256:[^"]*",?\s*`)

const writeFailTargets = "[claude, codex, copilot, antigravity, opencode]"

func writeFailKit(targets, v string) map[string]string {
	return map[string]string{
		"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: " + targets + "\ndependencies:\n  apm:\n    - ../kit\n  mcp:\n" +
			"    - {name: db, registry: false, transport: stdio, command: run-" + v + "}\n",
		"proj/.apm/hooks/own.json":                `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo own ` + v + `"}]}]}}`,
		"kit/apm.yml":                             "name: kit\nversion: 1.0.0\ndescription: " + v + "\n",
		"kit/.apm/agents/a.agent.md":              "---\nname: a\ndescription: d\n---\nagent " + v + "\n",
		"kit/.apm/instructions/r.instructions.md": "---\napplyTo: \"**/*.go\"\n---\nrule " + v + "\n",
		"kit/.apm/prompts/c.prompt.md":            "---\ndescription: d\n---\ncommand " + v + "\n",
		"kit/.apm/skills/s/SKILL.md":              "---\nname: s\ndescription: d\n---\nskill " + v + "\n",
		"kit/.apm/skills/s/a.md":                  "a " + v + "\n",
		"kit/.apm/skills/s/sub/z.md":              "z " + v + "\n",
		"kit/.apm/hooks/h.json":                   `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/scripts/run.sh ` + v + `"}]}]}}`,
		"kit/scripts/run.sh":                      "echo " + v + "\n",
	}
}

func (b staleBox) try(t *testing.T, args ...string) (int, string) {
	t.Helper()
	res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), nil, args...)
	return res.code, res.stdout + res.stderr
}

func (b staleBox) deployedTree(t *testing.T) map[string]string {
	t.Helper()
	tree := map[string]string{}
	for _, f := range b.files(t) {
		if f != "apm.lock.yaml" && !strings.HasPrefix(f, "apm_modules/") && !strings.HasPrefix(f, ".apm/") {
			tree[f] = b.read(t, f)
		}
	}
	return tree
}

func hashesIn(lock *lockfile.Lockfile) map[string]string {
	out := maps.Clone(lock.LocalDeployedHashes)
	if out == nil {
		out = map[string]string{}
	}
	for _, d := range lock.Dependencies {
		maps.Copy(out, d.DeployedHashes)
	}
	return out
}

func writeFailPlaces(tree map[string]string) []string {
	var out []string
	for _, f := range slices.Sorted(maps.Keys(tree)) {
		if f == "apm.yml" || f == ".gitignore" {
			continue
		}
		if runtime.GOOS != "windows" && (f == ".mcp.json" || f == "opencode.json") {
			continue
		}
		out = append(out, f)
	}
	return out
}

func keepsOldHook(unwritten, f, content string) bool {
	return path.Base(unwritten) == "run.sh" && path.Ext(f) == ".json" && strings.Contains(content, "scripts/run.sh")
}

func withoutLockNotes(tree map[string]string) map[string]string {
	out := maps.Clone(tree)
	for f, content := range out {
		if path.Base(f) == "apm-hooks.json" {
			out[f] = lockNotes.ReplaceAllString(content, "")
		}
	}
	return out
}

func isReplaced(f string) bool {
	return slices.Contains(slices.Concat(deploy.MCPConfigPaths(), deploy.HookFilePaths()), f)
}

func TestWriteFailure_EveryPlace(t *testing.T) {
	t.Parallel()
	for _, target := range deploy.MCPTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			testWriteFailurePlaces(t, "["+target+"]")
		})
	}
}

func testWriteFailurePlaces(t *testing.T, targets string) {
	t.Helper()
	boxes := map[string]map[string]string{}
	hashes := map[string]map[string]string{}
	installed := t.TempDir()
	made := newStaleBox(t, writeFailKit(targets, "v1"))
	made.run(t, "install")
	if err := os.CopyFS(installed, os.DirFS(made.root)); err != nil {
		t.Fatal(err)
	}
	boxes["v1"], hashes["v1"] = made.deployedTree(t), hashesIn(made.lock(t))
	made.write(t, writeFailKit(targets, "v2"))
	made.run(t, "install")
	boxes["v2"], hashes["v2"] = made.deployedTree(t), hashesIn(made.lock(t))
	for i, f := range writeFailPlaces(boxes["v1"]) {
		command := []string{"install", "update"}[i%2]
		t.Run(command+"/"+f, func(t *testing.T) {
			t.Parallel()
			b := staleBox{t.TempDir()}
			if err := os.CopyFS(b.root, os.DirFS(installed)); err != nil {
				t.Fatal(err)
			}
			b.write(t, writeFailKit(targets, "v2"))
			changes := boxes["v1"][f] != boxes["v2"][f]
			release := holdUnwritable(t, b.path(f), isReplaced(f))

			wantCode, line := 0, "\n  - "+f+": "
			if changes {
				wantCode = 1
			}
			before := b.deployedTree(t)
			if code, out := b.try(t, "update", "--dry-run"); code != wantCode || strings.Contains(out, line) != changes {
				t.Errorf("update --dry-run: exit %d, want %d and %s named: %v\n%s", code, wantCode, f, changes, out)
			}
			if after := b.deployedTree(t); !maps.Equal(after, before) {
				t.Errorf("update --dry-run changed the project")
			}

			code, out := b.try(t, command)
			if _, config := deploy.HookConfigTarget(f); config && runtime.GOOS != "windows" {
				line = "\n  - " + path.Dir(f) + "/apm-hooks.json: "
			}
			if code != wantCode || strings.Contains(out, line) != changes {
				t.Errorf("%s: exit %d, want %d and %s named: %v\n%s", command, code, wantCode, f, changes, out)
			}
			if changes && (strings.Contains(out, " + Installed ") || strings.Contains(out, "No changes") || strings.Contains(out, "up to date")) {
				t.Errorf("%s says it succeeded:\n%s", command, out)
			}
			got := b.deployedTree(t)
			for p, content := range boxes["v1"] {
				if content != boxes["v2"][p] && got[p] == content && strings.Contains(out, " written to "+p+":") {
					t.Errorf("%s says it wrote %s:\n%s", command, p, out)
				}
			}
			for p, want := range boxes["v2"] {
				held := p == f || runtime.GOOS != "windows" && isReplaced(f) && isReplaced(p) && filepath.Dir(p) == filepath.Dir(f)
				if held {
					want = boxes["v1"][p]
				}
				if isReplaced(f) && isReplaced(p) && p != f && filepath.Dir(p) == filepath.Dir(f) {
					continue
				}
				if keepsOldHook(f, p, want) {
					if old := strings.Contains(got[p], "scripts/run.sh v1") || strings.Contains(got[p], `scripts/run.sh\" v1`); !old {
						t.Errorf("%s lost the hook whose script was not written:\n%s", p, got[p])
					}
					continue
				}
				if got[p] != want {
					t.Errorf("%s holds %q, want %q", p, got[p], want)
				}
			}
			for p, hash := range hashesIn(b.lock(t)) {
				want := hashes["v2"][p]
				if p == f || keepsOldHook(f, p, boxes["v1"][p]) {
					want = hashes["v1"][p]
				}
				if hash != want {
					t.Errorf("the lock records %s as %s, want %s", p, hash, want)
				}
			}

			release()
			b.run(t, command)
			if got, want := withoutLockNotes(b.deployedTree(t)), withoutLockNotes(boxes["v2"]); !maps.Equal(got, want) {
				t.Errorf("the rerun left %v, want %v", got, want)
			}
			b.run(t, "install", "--frozen")
		})
	}
}

func TestWriteFailure_FirstInstallAndFrozen(t *testing.T) {
	t.Parallel()
	const skill = ".claude/skills/s"
	for _, args := range [][]string{{"install"}, {"install", "../kit"}, {"install", "--frozen"}, {"update"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, writeFailKit(writeFailTargets, "v1"))
			b.run(t, "install")
			want := b.deployedTree(t)
			locked := b.read(t, "apm.lock.yaml")
			if slices.Contains(args, "../kit") {
				b.write(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: " + writeFailTargets + "\n"})
			}
			manifest := b.read(t, "apm.yml")
			for _, dir := range []string{".claude", ".codex", ".github", ".agents", ".opencode"} {
				if err := os.RemoveAll(b.path(dir)); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Contains(args, "--frozen") {
				if err := os.Remove(b.path("apm.lock.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(b.path(".claude/skills"), 0o755); err != nil {
				t.Fatal(err)
			}
			release := holdUncreatable(t, b.path(".claude/skills"))

			code, out := b.try(t, args...)
			if code != 1 || !strings.Contains(out, "1 file could not be written:\n  - "+skill+": ") {
				t.Errorf("exit %d\n%s", code, out)
			}
			for _, claim := range []string{" + Installed ", "Frozen install", "Updated apm.yml"} {
				if strings.Contains(out, claim) {
					t.Errorf("%q is printed:\n%s", claim, out)
				}
			}
			if got := b.read(t, "apm.yml"); got != manifest {
				t.Errorf("apm.yml changed:\n%s", got)
			}
			got := b.deployedTree(t)
			for p := range want {
				if slices.Contains(args, "../kit") && slices.Contains(deploy.MCPConfigPaths(), p) {
					continue
				}
				if _, there := got[p]; there == strings.HasPrefix(p, skill+"/") {
					t.Errorf("%s on disk: %v", p, there)
				}
			}
			if slices.Contains(args, "--frozen") {
				if got := b.read(t, "apm.lock.yaml"); got != locked {
					t.Errorf("the lock changed:\n%s", got)
				}
			} else {
				for p := range hashesIn(b.lock(t)) {
					if strings.HasPrefix(p, skill+"/") {
						t.Errorf("the lock records %s, which was not written", p)
					}
				}
			}

			release()
			b.run(t, args...)
			b.run(t, "install", "--frozen")
			if got := b.deployedTree(t); got[skill+"/sub/z.md"] != "z v1\n" {
				t.Errorf("the rerun left %v", got)
			}
		})
	}
}

func TestWriteFailure_UninstallKeepsTheServerInTheLock(t *testing.T) {
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [codex]\n" + mcpDeclare("db", "other"),
	})
	b.run(t, "install")
	manifest, lock := b.read(t, "apm.yml"), b.read(t, "apm.lock.yaml")
	release := holdUnwritable(t, b.path(".codex/config.toml"), true)
	code, out := b.try(t, "uninstall", "db")
	if code != 1 || !strings.Contains(out, " x Uninstall incomplete: write .codex/config.toml: ") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if got := b.read(t, "apm.yml"); got != manifest {
		t.Errorf("apm.yml changed:\n%s", got)
	}
	if got := b.read(t, "apm.lock.yaml"); got != lock {
		t.Errorf("apm.lock.yaml changed:\n%s", got)
	}
	release()
	b.run(t, "uninstall", "db")
	if got := b.mcpServers(t, "codex"); got["db"] != nil || got["other"] == nil {
		t.Errorf("servers after the rerun: %v", got)
	}
}

func TestWriteFailure_InstallMCPAndBundle(t *testing.T) {
	t.Parallel()
	head := map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [codex, copilot]\n" + mcpDeclare("old")}
	t.Run("install --mcp", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, head)
		b.run(t, "install")
		release := holdUnwritable(t, b.path(".codex/config.toml"), true)
		args := []string{"install", "--mcp", "db", "--", "run"}
		code, out := b.try(t, args...)
		if code != 1 || !strings.Contains(out, "\n  - .codex/config.toml: ") || strings.Contains(out, "Added MCP server") {
			t.Errorf("exit %d\n%s", code, out)
		}
		if b.mcpServers(t, "copilot")["db"] == nil {
			t.Error("copilot did not get the server")
		}
		if got := b.lock(t).MCPTargetServers; !slices.Contains(got["copilot"], "db") || slices.Contains(got["codex"], "db") {
			t.Errorf("mcp_target_servers: %v", got)
		}
		release()
		b.run(t, args...)
		if b.mcpServers(t, "codex")["db"] == nil {
			t.Error("codex did not get the server on the rerun")
		}
	})
	t.Run("bundle", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml":            "name: p\nversion: 1.0.0\ntargets: [codex, copilot]\n",
			"proj/.codex/config.toml": "model = \"m\"\n",
			"proj/.codex/agents/mine": "",
			"b/plugin.json":           `{"name": "kit", "version": "1.0.0"}`,
			"b/agents/rev.agent.md":   "---\nname: rev\ndescription: d\n---\nbody\n",
			"b/.mcp.json":             `{"mcpServers": {"db": {"type": "stdio", "command": "run"}}}`,
		})
		release := holdUnwritable(t, b.path(".codex/config.toml"), true)
		code, out := b.try(t, "install", "../b")
		if code != 1 || !strings.Contains(out, ".codex/config.toml") || strings.Contains(out, " + Installed ") {
			t.Errorf("exit %d\n%s", code, out)
		}
		if got := b.lock(t).LocalDeployedFiles; len(got) == 0 {
			t.Error("the lock records none of the files that were written")
		}
		release()
		b.run(t, "install", "../b")
		if b.mcpServers(t, "codex")["db"] == nil || b.mcpServers(t, "copilot")["db"] == nil {
			t.Error("the rerun did not write the server")
		}
	})
}

func TestWriteFailure_ConfigLinkedOutOfTheProjectIsAWarning(t *testing.T) {
	t.Parallel()
	for target, file := range map[string]string{"claude": ".mcp.json", "codex": ".codex/config.toml", "opencode": "opencode.json"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":          "name: p\nversion: 1.0.0\ntargets: [" + target + ", copilot]\n" + mcpDeclare("db"),
				"proj/" + file + ".dir": "",
				"mine":                  "",
			})
			if err := os.Symlink(filepath.Join(b.root, "mine"), b.path(file)); err != nil {
				t.Skipf("symlinks are not available: %v", err)
			}
			for _, args := range [][]string{{"install"}, {"update", "--dry-run"}, {"update"}} {
				code, out := b.try(t, args...)
				if code != 0 || strings.Contains(out, "could not be written") {
					t.Errorf("%v: exit %d\n%s", args, code, out)
				}
				if args[0] == "install" && !strings.Contains(out, " ! write mcp config for "+target+" failed: ") {
					t.Errorf("no warning:\n%s", out)
				}
			}
			if got, err := os.ReadFile(filepath.Join(b.root, "mine")); err != nil || len(got) != 0 {
				t.Errorf("the file outside the project was changed: %q %v", got, err)
			}
			if b.mcpServers(t, "copilot")["db"] == nil {
				t.Error("copilot did not get the server")
			}
		})
	}
}
