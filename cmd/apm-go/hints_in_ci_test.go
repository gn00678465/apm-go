package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const notInCINote = "where the environment variable CI is not set: with CI set, it is a frozen install, which does not do this."

func (b staleBox) runWith(t *testing.T, env []string, args ...string) (int, string) {
	t.Helper()
	res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), append([]string{"MCP_REGISTRY_ALLOW_HTTP=1"}, env...), args...)
	return res.code, res.stdout + res.stderr
}

func TestHintInCI_InstallMCPFromARegistry(t *testing.T) {
	srv := mcpRegistryServer(t, map[string]mockMCPServer{"acme/server": {Name: "acme/server", Remotes: []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}}}})
	for _, flags := range [][]string{nil, {"--target", "codex"}, {"--dev"}, {"--force"}} {
		for _, ci := range []string{"CI=1", "CI=true", "CI=0", "CI="} {
			t.Run(ci+" "+strings.Join(flags, " "), func(t *testing.T) {
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":            "name: p\nversion: 1.0.0\ntargets: [codex, copilot]\n",
					"proj/.codex/config.toml": "model = \"m\"\n",
				})
				inCI, env := ci == "CI=1" || ci == "CI=true", []string{ci}
				args, finish := append([]string{"install", "--mcp", "acme/server", "--registry", srv.URL}, flags...), []string{"install"}
				if len(flags) == 2 {
					finish = append(finish, flags...)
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
				needsNote := inCI && len(finish) != len(args)
				if strings.Contains(out, "Run 'apm-go "+strings.Join(finish, " ")+"' "+notInCINote) != needsNote {
					t.Errorf("the note about CI: want %v in:\n%s", needsNote, out)
				}
				release()
				if needsNote {
					b.runWith(t, env, finish...)
					if b.mcpServers(t, "codex")["acme/server"] != nil {
						t.Error("the frozen install wrote the server, so the note is wrong")
					}
					env = nil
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
