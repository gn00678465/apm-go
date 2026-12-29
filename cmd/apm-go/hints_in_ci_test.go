package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const notInCINote = "where the environment variable CI is not set: with CI set, it is a frozen install, which does not do this."

const (
	allowHTTP   = "MCP_REGISTRY_ALLOW_HTTP=1"
	httpNote    = " Set the environment variable MCP_REGISTRY_ALLOW_HTTP to 1 first: "
	httpNoteEnd = " asks an MCP registry whose URL is http://, which it refuses otherwise."
)

var hintedCommand = regexp.MustCompile(`then run 'apm-go ([^']+)'`)

func (b staleBox) runWith(t *testing.T, env []string, args ...string) (int, string) {
	t.Helper()
	res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), env, args...)
	return res.code, res.stdout + res.stderr
}

func TestHintInCI_InstallMCPFromARegistry(t *testing.T) {
	srv := mcpRegistryServer(t, map[string]mockMCPServer{"acme/server": {Name: "acme/server", Remotes: []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}}}})
	for _, flags := range [][]string{nil, {"--target", "codex"}, {"--target", " copilot,, codex "}, {"--dev"}, {"--force"}} {
		for _, ci := range []string{"CI=1", "CI=true", "CI=0", "CI="} {
			t.Run(ci+" "+strings.Join(flags, " "), func(t *testing.T) {
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":            "name: p\nversion: 1.0.0\ntargets: [codex, copilot]\n",
					"proj/.codex/config.toml": "model = \"m\"\n",
				})
				inCI, env := ci == "CI=1" || ci == "CI=true", []string{ci}
				args, finish := append([]string{"install", "--mcp", "acme/server", "--registry", srv.URL}, flags...), []string{"install"}
				if len(flags) == 2 {
					finish = append(finish, "--target", strings.Trim(strings.ReplaceAll(strings.ReplaceAll(flags[1], " ", ""), ",,", ","), ","))
				}
				hint := "Fix the cause, then run 'apm-go " + strings.Join(finish, " ") + "'."
				if len(flags) == 1 && flags[0] == "--force" {
					hint, finish = "run the same command again.", args
				}
				release := holdUnwritable(t, b.path(".codex/config.toml"), true)
				code, out := b.runWith(t, env, args...)
				if code != 1 || !strings.Contains(out, hint) {
					t.Errorf("exit %d, no %q in:\n%s", code, hint, out)
				}
				if hinted := hintedCommand.FindStringSubmatch(out); hinted != nil {
					finish = strings.Fields(hinted[1])
				}
				needsNote := inCI && len(finish) != len(args)
				if strings.Contains(out, "Run 'apm-go "+strings.Join(finish, " ")+"' "+notInCINote) != needsNote {
					t.Errorf("the note about CI: want %v in:\n%s", needsNote, out)
				}
				note := httpNote + "'apm-go " + strings.Join(finish, " ") + "'" + httpNoteEnd
				if sameCommand := len(finish) == len(args); strings.Contains(out, note) == sameCommand {
					t.Errorf("the note about http://: want %v in:\n%s", !sameCommand, out)
				} else if !sameCommand {
					release()
					if code, out := b.runWith(t, []string{"CI="}, finish...); code != 1 || !strings.Contains(out, "Insecure MCP registry URL") {
						t.Errorf("%v without the setting: exit %d, so the note is wrong:\n%s", finish, code, out)
					}
					env = append(env, allowHTTP)
				}
				release()
				if needsNote {
					b.runWith(t, env, finish...)
					if b.mcpServers(t, "codex")["acme/server"] != nil {
						t.Error("the frozen install wrote the server, so the note is wrong")
					}
					env = []string{allowHTTP}
				}
				if code, out := b.runWith(t, env, finish...); code != 0 {
					t.Errorf("%v: exit %d\n%s", finish, code, out)
				}
				if server, _ := b.mcpServers(t, "codex")["acme/server"].(map[string]any); server["url"] != "https://a.example/mcp" {
					t.Errorf("codex has %v", server)
				}
			})
		}
	}
}

func TestHintInCI_HooksOfAConfigThatWasNoJSON(t *testing.T) {
	const config = ".claude/settings.json"
	hook := func(command string) string {
		return `{"hooks":{"Stop":[{"type":"command","command":"echo ` + command + `"}]}}`
	}
	for _, ci := range []bool{true, false} {
		for name, c := range map[string]struct {
			args       []string
			has, hasNo string
		}{
			"update":    {[]string{"update"}, "echo two", "echo one"},
			"uninstall": {[]string{"uninstall", "../kit"}, "", "echo one"},
		} {
			t.Run(name, func(t *testing.T) {
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":                 "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../kit\n    - ../other\n",
					"kit/apm.yml":                  "name: kit\nversion: 1.0.0\n",
					"kit/.apm/hooks/h.json":        hook("one"),
					"other/apm.yml":                "name: other\nversion: 1.0.0\n",
					"other/.apm/agents/o.agent.md": summaryAgentFile("o", "o"),
				})
				b.run(t, "install")
				good := b.read(t, config)
				b.write(t, map[string]string{"kit/.apm/hooks/h.json": hook("two"), "proj/" + config: good + "}"})
				var env []string
				if ci {
					env = []string{"CI=1"}
				}
				_, out := b.runWith(t, env, c.args...)
				if !strings.Contains(out, config+" is not valid JSON") || strings.Contains(out, notInCINote) != ci {
					t.Errorf("CI %v:\n%s", ci, out)
				}
				b.write(t, map[string]string{"proj/" + config: good})
				if ci {
					b.runWith(t, env, "install")
					if got := b.read(t, config); got != good {
						t.Errorf("the frozen install changed the hooks, so the note is wrong:\n%s", got)
					}
				}
				b.run(t, "install")
				got := "<none>"
				if pathExists(b.path(config)) {
					got = b.read(t, config)
				}
				if !strings.Contains(got, c.has) || strings.Contains(got, c.hasNo) {
					t.Errorf("after install:\n%s", got)
				}
			})
		}
	}
}

func TestHintInCI_Uninstall(t *testing.T) {
	t.Run("an entry with no row of its own", func(t *testing.T) {
		p := sharedPackageProject(t, "git")
		writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop"))
		wantRun(t, 0, "install")
		writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop")+pluginEntry("dup@shop"))
		t.Setenv("CI", "1")
		wantIn(t, wantRun(t, 0, "uninstall", "demo@shop"), "Run 'apm-go install' to settle it.", notInCINote)
	})
	t.Run("two rows for one name", func(t *testing.T) {
		server, _ := declaringProject(t)
		writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
		wantRun(t, 0, "install")
		server.catalogs["acme/cat-a"] = otherFromGit
		wantRun(t, 0, "update", "demo@shop")
		t.Setenv("CI", "1")
		wantIn(t, wantRun(t, 1, "uninstall", "demo@shop"), "Run 'apm-go install' to regenerate apm.lock.yaml, then retry.", notInCINote)
	})
	t.Run("files that were not handed over", func(t *testing.T) {
		say := func() string { return captureStdout(t, func() { warnReintegrationSkipped(errors.New("reason")) }) }
		if out := say(); strings.Contains(out, notInCINote) {
			t.Errorf("outside CI: %s", out)
		}
		t.Setenv("CI", "1")
		wantIn(t, say(), "Run 'apm-go install' to rebuild integrated files.", notInCINote)
	})
}

func TestHintInCI_FrozenInstall(t *testing.T) {
	files := map[string]string{
		"proj/apm.yml":                 "name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - ../kit\n  mcp:\n    - {name: s, registry: false, transport: stdio, command: run}\n",
		"kit/apm.yml":                  "name: kit\nversion: 1.0.0\n",
		"kit/.apm/agents/one.agent.md": summaryAgentFile("one", "one"),
	}
	const mine = `{"mcpServers": {"s": {"command": "mine"}}}`
	for _, c := range []struct {
		name, config string
		unwritable   bool
		code         int
		finish       []string
		hint         string
	}{
		{"a server of the user's", mine, false, 0, []string{"install", "--force"}, "a server with other content is there; run 'apm-go install --force' to overwrite it"},
		{"a file that cannot be written", "{}", true, 1, []string{"install"}, "The other files are installed. Fix the cause, then run 'apm-go install'."},
		{"a file that cannot be written, two targets", "{}", true, 1, []string{"install", "--target", "claude, codex"}, "The other files are installed. Fix the cause, then run 'apm-go install --target claude,codex'."},
		{"a file that cannot be written, one target", "{}", true, 1, []string{"install", "--target", "claude"}, "The other files are installed. Fix the cause, then run 'apm-go install --target claude'."},
	} {
		for _, ci := range []bool{true, false} {
			t.Run(c.name, func(t *testing.T) {
				b := newStaleBox(t, files)
				if c.config == mine {
					b.write(t, map[string]string{"proj/.mcp.json": mine})
				}
				b.run(t, "install")
				if err := os.Remove(b.path(".claude/agents/one.md")); err != nil {
					t.Fatal(err)
				}
				b.write(t, map[string]string{"proj/.mcp.json": c.config})
				release := func() {}
				if c.unwritable {
					release = holdUnwritable(t, b.path(".mcp.json"), true)
				}
				frozen := []string{"install", "--frozen"}
				var env []string
				if ci {
					frozen, env = []string{"install"}, []string{"CI=1"}
				}
				if len(c.finish) == 3 {
					frozen = append(frozen, c.finish[1:]...)
				}
				code, out := b.runWith(t, env, frozen...)
				finish := c.finish
				if hinted := hintedCommand.FindStringSubmatch(out); hinted != nil {
					finish = strings.Fields(hinted[1])
				}
				note := "Run 'apm-go " + strings.Join(finish, " ") + "' " + notInCINote
				if code != c.code || !strings.Contains(out, c.hint) || strings.Contains(out, note) != ci {
					t.Errorf("CI %v, exit %d:\n%s", ci, code, out)
				}
				release()
				b.runWith(t, env, frozen...)
				if got := b.read(t, ".mcp.json"); c.unwritable {
					if !strings.Contains(got, `"run"`) {
						t.Errorf("the frozen install did not restore the missing server:\n%s", got)
					}
				} else if got != c.config {
					t.Errorf("the frozen install overwrote the user's server:\n%s", got)
				}
				if code, out := b.try(t, finish...); code != 0 {
					t.Errorf("%v: exit %d\n%s", finish, code, out)
				}
				if got := b.read(t, ".mcp.json"); !strings.Contains(got, `"run"`) {
					t.Errorf("%v left:\n%s", finish, got)
				}
			})
		}
	}
}

func TestHintInCI_AScriptOfTheUsers(t *testing.T) {
	const script = ".claude/hooks/kit/.apm/hooks/x.sh"
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":          "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../kit\n",
		"proj/" + script:        "mine\n",
		"kit/apm.yml":           "name: kit\nversion: 1.0.0\n",
		"kit/.apm/hooks/h.json": `{"hooks":{"Stop":[{"type":"command","command":"sh ${CLAUDE_PLUGIN_ROOT}/.apm/hooks/x.sh"}]}}`,
		"kit/.apm/hooks/x.sh":   "kit\n",
	})
	ci := []string{"CI=1"}
	_, out := b.runWith(t, ci, "update")
	wantIn(t, out, "run 'apm-go install --force' to overwrite it", "Run 'apm-go install --force' "+notInCINote)
	b.runWith(t, ci, "install", "--force")
	if got := b.read(t, script); got != "mine\n" {
		t.Errorf("the frozen install wrote the script, so the note is wrong: %s", got)
	}
	if out := b.run(t, "install"); strings.Contains(out, notInCINote) {
		t.Errorf("the note about CI outside CI:\n%s", out)
	}
	b.run(t, "install", "--force")
	if got := b.read(t, script); got != "kit\n" {
		t.Errorf("--force left %s", got)
	}
}

func TestHintInCI_LockThatOnlyAnOrdinaryInstallWrites(t *testing.T) {
	project := func(t *testing.T) staleBox {
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml":                 "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../kit\n",
			"kit/apm.yml":                  "name: kit\nversion: 1.0.0\n",
			"kit/.apm/agents/one.agent.md": summaryAgentFile("one", "one"),
		})
		b.run(t, "install")
		return b
	}
	ci := []string{"CI=1"}
	t.Run("a row with no parent", func(t *testing.T) {
		b := project(t)
		b.write(t, map[string]string{"proj/apm.lock.yaml": strings.Replace(b.read(t, "apm.lock.yaml"), "deployments:", "- repo_url: _local/x\n  name: x\n  source: local\n  local_path: ../x\n  depth: 2\n  resolved_by: _local/gone\ndeployments:", 1)})
		const label = "(could not place in tree; run apm-go install to resolve)"
		if out := b.run(t, "deps", "tree"); !strings.Contains(out, label) || strings.Contains(out, notInCINote) {
			t.Errorf("outside CI:\n%s", out)
		}
		b.runWith(t, ci, "install")
		_, out := b.runWith(t, ci, "deps", "tree")
		wantIn(t, out, label+" Run 'apm-go install' "+notInCINote)
		b.run(t, "install")
		if out := b.run(t, "deps", "tree"); strings.Contains(out, label) {
			t.Errorf("after install:\n%s", out)
		}
	})
	t.Run("a path an earlier release wrote", func(t *testing.T) {
		b := project(t)
		b.write(t, map[string]string{"proj/apm.lock.yaml": strings.Replace(b.read(t, "apm.lock.yaml"), "  local_path: ", "  virtual_path: /x\n  local_path: ", 1)})
		const hint = "or delete apm.lock.yaml, then run 'apm-go install'"
		if _, out := b.try(t, "install"); !strings.Contains(out, hint) || strings.Contains(out, notInCINote) {
			t.Errorf("outside CI:\n%s", out)
		}
		_, out := b.runWith(t, ci, "install")
		wantIn(t, out, hint+". Run 'apm-go install' "+notInCINote)
		if err := os.Remove(b.path("apm.lock.yaml")); err != nil {
			t.Fatal(err)
		}
		if code, out := b.runWith(t, ci, "install"); code != 1 {
			t.Errorf("the frozen install wrote the lock, so the note is wrong:\n%s", out)
		}
		b.run(t, "install")
	})
	t.Run("a local package that cannot be copied", func(t *testing.T) {
		sharedLocalProject(t, false)
		for _, p := range []string{"b/dep/apm.yml", "b/dep/.apm/skills/sb/SKILL.md"} {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("CI", "1")
		wantIn(t, wantRun(t, 1, "uninstall", "./a/dep"), "run 'apm-go install', and retry. Run 'apm-go install' "+notInCINote)
	})
}

func TestHintInCI_FrozenErrors(t *testing.T) {
	const run = "Run 'apm-go install' "
	inAndOutsideCI := func(t *testing.T, hint string, frozen func(args ...string) string) {
		t.Helper()
		if out := frozen("install", "--frozen"); !strings.Contains(out, hint) || strings.Contains(out, notInCINote) {
			t.Errorf("outside CI:\n%s", out)
		}
		t.Setenv("CI", "1")
		if out := frozen("install"); !strings.Contains(out, hint) || !strings.Contains(out, run+notInCINote) {
			t.Errorf("in CI:\n%s", out)
		}
		t.Setenv("CI", "")
	}
	inProcess := func(t *testing.T) func(args ...string) string {
		return func(args ...string) string { t.Helper(); return wantRun(t, 1, args...) }
	}
	kit := map[string]string{
		"proj/apm.yml":          "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../kit\n",
		"kit/apm.yml":           "name: kit\nversion: 1.0.0\n",
		"kit/.apm/hooks/h.json": `{"hooks":{"Stop":[{"type":"command","command":"echo one"}]}}`,
	}
	t.Run("apm.yml and the lock differ", func(t *testing.T) {
		b := newStaleBox(t, kit)
		b.run(t, "install")
		t.Chdir(b.path("."))
		b.write(t, map[string]string{"proj/apm.yml": b.read(t, "apm.yml") + "    - acme/unlocked\n"})
		inAndOutsideCI(t, "Tip: rerun 'apm-go install' without --frozen", inProcess(t))
	})
	t.Run("a tag named like a commit", func(t *testing.T) {
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml":       "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - git: https://127.0.0.1/o/tag.git\n      ref: 6dd92d3\n",
			"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies:\n" + frozenTagDep,
		})
		t.Chdir(b.path("."))
		inAndOutsideCI(t, "then run 'apm-go install' without --frozen to regenerate apm.lock.yaml.", inProcess(t))
	})
	t.Run("a catalog that names another package", func(t *testing.T) {
		declaringProject(t)
		catalog := localCatalogDir(t, "from a")
		for rel, content := range demoPackage("from b") {
			writeTestFile(t, filepath.Join(catalog, "newer", filepath.FromSlash(rel)), content)
		}
		writeDeclaring(t, declareShop(catalog), demoObjectEntry)
		wantRun(t, 0, "install")
		writeTestFile(t, filepath.Join(catalog, "marketplace.json"), strings.Replace(demoFromLocal, "./demo", "./newer", 1))
		inAndOutsideCI(t, "Run 'apm-go install' without --frozen to lock the catalog's selection", inProcess(t))
	})
	t.Run("a marketplace that moved", func(t *testing.T) {
		declaringProject(t)
		writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
		wantRun(t, 0, "install")
		writeDeclaring(t, declareShop("acme/cat-b"), demoObjectEntry)
		inAndOutsideCI(t, "Run 'apm-go install' without --frozen to re-resolve it", inProcess(t))
	})
	t.Run("a hook that is gone", func(t *testing.T) {
		b := newStaleBox(t, kit)
		b.run(t, "install")
		b.write(t, map[string]string{"proj/.claude/settings.json": "{}"})
		t.Chdir(b.path("."))
		const hint = "an ordinary 'apm-go install' adds the package's own hooks again and keeps a changed one as yours"
		inAndOutsideCI(t, hint, inProcess(t))
		if out := wantRun(t, 1, "audit"); strings.Contains(out, notInCINote) {
			t.Errorf("audit outside CI:\n%s", out)
		}
		t.Setenv("CI", "1")
		wantIn(t, wantRun(t, 1, "audit"), hint+". "+run+notInCINote)
	})
	t.Run("hooks the lock does not have", func(t *testing.T) {
		b := newStaleBox(t, kit)
		b.run(t, "install")
		if err := os.RemoveAll(b.path(".claude")); err != nil {
			t.Fatal(err)
		}
		b.write(t, map[string]string{"proj/apm_modules/_local/kit/.apm/hooks/h.json": strings.Replace(kit["kit/.apm/hooks/h.json"], "one", "two", 1)})
		t.Chdir(b.path("."))
		inAndOutsideCI(t, "an ordinary 'apm-go install' writes them and the lock again", inProcess(t))
	})
}

func TestHintNamesTheHTTPSetting_InAProjectThatHasSuchARegistry(t *testing.T) {
	srv := mcpRegistryServer(t, map[string]mockMCPServer{"acme/server": {Name: "acme/server", Remotes: []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}}}})
	const config = ".claude/settings.json"
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":          "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../kit\n  mcp:\n    - {name: acme/server, registry: '" + srv.URL + "'}\n",
		"kit/apm.yml":           "name: kit\nversion: 1.0.0\n",
		"kit/.apm/hooks/h.json": `{"hooks":{"Stop":[{"type":"command","command":"echo one"}]}}`,
	})
	allow := []string{allowHTTP}
	if code, out := b.runWith(t, allow, "install"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	const note = httpNote + "'apm-go install'" + httpNoteEnd
	inBoth := func(t *testing.T, args ...string) {
		t.Helper()
		if _, out := b.runWith(t, allow, args...); strings.Contains(out, "MCP_REGISTRY_ALLOW_HTTP") {
			t.Errorf("%v with the setting:\n%s", args, out)
		}
		if _, out := b.runWith(t, nil, args...); !strings.Contains(out, note) {
			t.Errorf("%v without the setting:\n%s", args, out)
		}
	}
	good, manifest, lock := b.read(t, config), b.read(t, "apm.yml"), b.read(t, "apm.lock.yaml")
	b.write(t, map[string]string{"proj/" + config: "{}"})
	inBoth(t, "audit")
	inBoth(t, "install", "--frozen")
	b.write(t, map[string]string{"proj/" + config: good, "proj/apm.yml": strings.Replace(manifest, "    - ../kit\n", "    - ../kit\n    - acme/unlocked\n", 1)})
	inBoth(t, "install", "--frozen")
	b.write(t, map[string]string{"proj/apm.yml": manifest, "proj/apm.lock.yaml": strings.Replace(lock, "  local_path: ", "  virtual_path: /x\n  local_path: ", 1)})
	inBoth(t, "install", "--frozen")
	b.write(t, map[string]string{"proj/apm.lock.yaml": lock, "proj/" + config: good + "}"})
	if _, out := b.runWith(t, nil, "uninstall", "../kit"); !strings.Contains(out, note) {
		t.Errorf("uninstall:\n%s", out)
	}
	b.write(t, map[string]string{"proj/" + config: good})
	if code, out := b.runWith(t, nil, "install"); code != 1 || !strings.Contains(out, "Insecure MCP registry URL") {
		t.Errorf("install without the setting: exit %d, so the note is wrong:\n%s", code, out)
	}
	if code, out := b.runWith(t, allow, "install"); code != 0 || pathExists(b.path(config)) {
		t.Errorf("install with the setting: exit %d, and the hooks are still there:\n%s", code, out)
	}
}
