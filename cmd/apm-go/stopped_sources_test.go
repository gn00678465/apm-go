package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (p *dryRunProject) catalog(plugin string) {
	p.t.Helper()
	p.write(map[string]string{"mk/marketplace.json": `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"demo","source":"./` + plugin + `"}]}`})
}

func newSourcesProject(t *testing.T) *dryRunProject {
	t.Helper()
	p := newDryRunProject(t, map[string]string{
		"apm.yml":                         "name: proj\nversion: 1.0.0\ntargets: [claude, codex]\nmarketplaces:\n  - name: mk\n    source: MK\ndependencies:\n  apm:\n    - ./par\n    - ./kit\n    - name: demo\n      marketplace: mk\n",
		"par/apm.yml":                     "name: par\nversion: 1.0.0\n",
		"par/.apm/hooks/par.json":         hookSourceText("Stop", "echo par"),
		"kit/apm.yml":                     "name: kit\nversion: 1.0.0\n",
		"kit/.apm/hooks/kit.json":         hookSourceText("Stop", "bash ${PLUGIN_ROOT}/scripts/run.sh first"),
		"kit/scripts/run.sh":              "echo first\n",
		"kit/scripts/gone.sh":             "echo gone\n",
		".claude/settings.json":           userSettings,
		"mk/one/apm.yml":                  "name: one\nversion: 1.0.0\n",
		"mk/one/.apm/skills/one/SKILL.md": testSkillFile("one", "one"),
		"mk/two/apm.yml":                  "name: two\nversion: 1.0.0\n",
		"mk/two/.apm/skills/two/SKILL.md": testSkillFile("two", "two"),
	})
	p.write(map[string]string{"apm.yml": strings.Replace(readTestFile(t, filepath.Join(p.dir, "apm.yml")), "MK", filepath.ToSlash(filepath.Join(p.dir, "mk")), 1)})
	p.catalog("one")
	p.install()
	p.catalog("two")
	p.write(map[string]string{
		"kit/.apm/hooks/kit.json": hookSourceText("Stop", "bash ${PLUGIN_ROOT}/scripts/run.sh second"),
		"kit/scripts/run.sh":      "echo second\n",
		"kit/scripts/new.sh":      "echo new\n",
	})
	if err := os.Remove(filepath.Join(p.dir, "kit", "scripts", "gone.sh")); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *dryRunProject) stopAt(step string, args ...string) {
	p.t.Helper()
	res, err := runChild(p.dir, p.home, append([]string{childStopEnv + "=" + step}, p.env...), args...)
	if err != nil {
		p.t.Fatal(err)
	}
	if res.code != 9 {
		p.t.Fatalf("%v did not stop at %q: exit %d\n%s", args, step, res.code, res.text())
	}
	if err := errors.Join(os.RemoveAll(p.tmp), os.Mkdir(p.tmp, 0o755)); err != nil {
		p.t.Fatal(err)
	}
}

func TestStopped_MarketplacePluginsAndHooksConverge(t *testing.T) {
	t.Parallel()
	const lock = "apm.lock.yaml"
	for _, tc := range []struct {
		stopped []string
		at      []string
		next    [][]string
	}{
		{[]string{"update"}, []string{"new apm_modules/_local/kit", "new apm_modules/_local/two", lock}, [][]string{{"update"}, {"install"}}},
		{[]string{"install"}, []string{lock}, [][]string{{"install"}, {"update"}}},
		{[]string{"uninstall", "./kit", "demo@mk"}, []string{"deployed files", lock, "apm.yml"}, [][]string{nil}},
	} {
		for _, next := range tc.next {
			if next == nil {
				next = tc.stopped
			}
			for _, at := range tc.at {
				t.Run(strings.Join(tc.stopped, " ")+" at "+at+", then "+strings.Join(next, " "), func(t *testing.T) {
					t.Parallel()
					whole := newSourcesProject(t)
					whole.must(next...)

					p := newSourcesProject(t)
					p.stopAt(at, tc.stopped...)
					unlocked := at == "apm.yml"
					if unlocked {
						kept := filepath.Join(p.dir, "apm_modules", "_local", "one")
						if _, err := os.Stat(kept); err != nil {
							t.Errorf("nothing is left of the plugin the lock no longer names, so this proves nothing: %v", err)
						}
						if err := os.RemoveAll(kept); err != nil {
							t.Fatal(err)
						}
					}
					if next[0] == "update" {
						stopped := p.state()
						if res := p.run("update", "--dry-run"); res.code != 0 || strings.Contains(res.text(), " ! ") {
							t.Errorf("update --dry-run after the stop: exit %d\n%s", res.code, res.text())
						}
						p.sameState("update --dry-run", stopped)
					}
					res := p.run(next...)
					if res.code != 0 || !unlocked && strings.Contains(res.text(), " ! ") {
						t.Errorf("%v after the stop: exit %d\n%s", next, res.code, res.text())
					}
					sameResult(t, "the run after the stop", p.result(), whole.result())
					settled := p.result()
					once := next
					if next[0] == "uninstall" {
						once = []string{"install"}
					}
					p.must(once...)
					if !maps.Equal(p.result(), settled) {
						sameResult(t, "one more run", p.result(), settled)
					}
					p.must("install", "--frozen")
					p.noTemporaryFiles("the runs after the stop")
				})
			}
		}
	}
}
