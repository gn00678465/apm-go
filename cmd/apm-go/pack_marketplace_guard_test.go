package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	guardClaude = ".claude-plugin/marketplace.json"
	guardCodex  = ".agents/plugins/marketplace.json"
)

const guardManifest = `name: demo
version: 1.0.0
description: demo market
marketplace:
  owner:
    name: me
  outputs:
    claude: {}
    codex: {}
  packages:
    - name: one
      source: ./one
      version: 1.0.0
      category: tools
      description: first
    - name: two
      source: ./two
      version: 1.0.0
      category: tools
      description: second
`

func guardFiles(manifest string) map[string]string {
	return map[string]string{
		"apm.yml":                manifest,
		"one/apm.yml":            "name: one\nversion: 1.0.0\n",
		"two/apm.yml":            "name: two\nversion: 1.0.0\n",
		".apm/agents/a.agent.md": "agent a\n",
	}
}

func withoutPackageTwo(manifest string) string {
	head, _, _ := strings.Cut(manifest, "    - name: two\n")
	return head
}

func (b packBox) editJSON(rel string, edit func(doc map[string]any)) {
	b.t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(b.read(rel)), &doc); err != nil {
		b.t.Fatal(err)
	}
	edit(doc)
	data, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		b.t.Fatal(err)
	}
	b.write(rel, string(data)+"\n")
}

func guardPlugin(doc map[string]any, i int) map[string]any {
	return doc["plugins"].([]any)[i].(map[string]any)
}

func TestPackStopsBeforeItReplacesAHandWrittenMarketplace(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file  string
		setup func(b packBox, file string)
		names []string
	}{
		"not JSON":         {guardClaude, func(b packBox, f string) { b.write(f, "my notes\n") }, nil},
		"not an object":    {guardClaude, func(b packBox, f string) { b.write(f, "[1, 2]\n") }, nil},
		"another name":     {guardClaude, func(b packBox, f string) { b.editJSON(f, func(d map[string]any) { d["name"] = "mine" }) }, []string{`"mine"`}},
		"a key at the top": {guardClaude, func(b packBox, f string) { b.editJSON(f, func(d map[string]any) { d["$schema"] = "x" }) }, []string{"$schema"}},
		"a key of the owner": {guardClaude, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) { d["owner"].(map[string]any)["phone"] = "1" })
		}, []string{"owner.phone"}},
		"a key of a plugin": {guardClaude, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) { guardPlugin(d, 0)["strict"] = false })
		}, []string{"plugins.one.strict"}},
		"a key pack writes, not in apm.yml": {guardClaude, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) { guardPlugin(d, 0)["homepage"] = "https://example.com" })
		}, []string{"plugins.one.homepage"}},
		"a plugin of the user's": {guardClaude, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) {
				d["plugins"] = append(d["plugins"].([]any), map[string]any{"name": "extra", "source": "./extra"})
			})
		}, []string{"plugins.extra"}},
		"codex, a key of the policy": {guardCodex, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) { guardPlugin(d, 0)["policy"].(map[string]any)["note"] = "n" })
		}, []string{"plugins.one.policy.note"}},
		"codex, a plugin of the user's": {guardCodex, func(b packBox, f string) {
			b.editJSON(f, func(d map[string]any) {
				d["plugins"] = append(d["plugins"].([]any), map[string]any{"name": "extra", "source": "./extra"})
			})
		}, []string{"plugins.extra"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(guardManifest+"dependencies:\n  apm: []\n"))
			b.succeeds("pack")
			fresh := b.tree()
			tc.setup(b, tc.file)
			b.write("one/apm.yml", "name: one\nversion: 1.0.0\ndescription: changed\n")
			b.write(".apm/agents/a.agent.md", "new text\n")
			names := append([]string{"marketplace.json"}, tc.names...)
			b.stops(names, "pack")
			b.stops(names, "pack", "--json")
			b.stops(names, "pack", "--check-versions")
			b.stops(names, "pack", "--strict-metadata", "--offline")
			b.succeeds("pack", "-m", "none")

			before := b.tree()
			for _, args := range [][]string{{"pack", "--dry-run"}, {"pack", "--check-clean"}} {
				res := b.run(args...)
				if want := map[string]int{"--dry-run": 0, "--check-clean": 4}[args[1]]; res.code != want {
					t.Errorf("%v: exit %d, want %d\n%s", args, res.code, want, res.text())
				}
				for _, want := range append([]string{" ! ", "--force"}, names...) {
					if !strings.Contains(res.stdout, want) {
						t.Errorf("%v does not say %q:\n%s", args, want, res.text())
					}
				}
			}
			for path, content := range b.tree() {
				if before[path] != content {
					t.Errorf("a read-only run changed %s", path)
				}
			}

			b.succeeds("pack", "--force")
			if got := "file " + b.read(tc.file); got != fresh["/"+tc.file] {
				t.Errorf("--force wrote %s, want what a first pack writes", got)
			}
		})
	}
}

func TestPackReplacesItsOwnMarketplace(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(b packBox){
		"unchanged": func(b packBox) {},
		"other values": func(b packBox) {
			b.write("apm.yml", strings.Replace(guardManifest, "description: first", "description: other", 1))
		},
		"a field taken out of apm.yml": func(b packBox) {
			b.write("apm.yml", strings.Replace(guardManifest, "      description: first\n", "", 1))
		},
		"another plugin": func(b packBox) {
			b.write("three/apm.yml", "name: three\nversion: 1.0.0\n")
			b.write("apm.yml", guardManifest+"    - name: three\n      source: ./three\n      version: 1.0.0\n      category: tools\n")
		},
		"laid out by a formatter": func(b packBox) {
			b.editJSON(guardClaude, func(map[string]any) {})
			b.editJSON(guardCodex, func(map[string]any) {})
		},
		"an empty file": func(b packBox) { b.write(guardClaude, "\n") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(guardManifest))
			b.succeeds("pack")
			setup(b)
			res := b.succeeds("pack")
			if strings.Contains(res.text(), "no longer") {
				t.Errorf("pack names a removed plugin:\n%s", res.text())
			}
			after := b.tree()
			b.remove(".claude-plugin")
			b.remove(".agents")
			b.succeeds("pack")
			for _, f := range []string{guardClaude, guardCodex} {
				if after["/"+f] != "file "+b.read(f) {
					t.Errorf("%s is not what a first pack writes: %s", f, after["/"+f])
				}
			}
		})
	}
}

func TestPackNamesThePluginsItDropsFromItsOwnMarketplace(t *testing.T) {
	t.Parallel()
	for name, crlf := range map[string]bool{"as written": false, "checked out with CRLF": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(guardManifest))
			b.succeeds("pack")
			if crlf {
				for _, f := range []string{guardClaude, guardCodex} {
					b.write(f, strings.ReplaceAll(b.read(f), "\n", "\r\n"))
				}
			}
			b.write("apm.yml", withoutPackageTwo(guardManifest))

			res := b.succeeds("pack", "--dry-run", "--json")
			var report struct {
				Warnings []string `json:"warnings"`
			}
			if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Warnings) != 2 || !strings.Contains(report.Warnings[0], "two") {
				t.Errorf("warnings = %q, want one per output that names two", report.Warnings)
			}

			res = b.succeeds("pack")
			lines := 0
			for _, line := range strings.Split(res.stdout, "\n") {
				if strings.HasPrefix(line, " ! ") && strings.Contains(line, "two") && strings.Contains(line, "marketplace.json") {
					lines++
				}
			}
			if lines != 2 {
				t.Errorf("%d warning lines name the plugin two, want one per output:\n%s", lines, res.text())
			}
			if strings.Contains(b.read(guardClaude), "two") || strings.Contains(b.read(guardCodex), "two") {
				t.Error("the plugin stayed in the output")
			}
		})
	}
}

func TestPackJudgesTheMarketplaceAtItsConfiguredPath(t *testing.T) {
	t.Parallel()
	b := newPackBox(t, guardFiles(guardManifest))
	b.write("out/market.json", "mine\n")
	args := []string{"pack", "--marketplace-path", "codex=out/market.json"}
	b.stops([]string{"market.json"}, args...)
	b.succeeds(append(args, "-m", "claude")...)
	b.succeeds("pack")
	if got := b.read("out/market.json"); got != "mine\n" {
		t.Errorf("market.json = %q", got)
	}
}

func TestPackWritesNoOutputWhenAnotherMustStop(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(b packBox){
		"the bundle":          func(b packBox) { b.write("build/demo-1.0.0/NOTES.md", "mine") },
		"a marketplace":       func(b packBox) { b.write(guardCodex, "mine") },
		"both, both named":    func(b packBox) { b.write("build/demo-1.0.0/NOTES.md", "mine"); b.write(guardCodex, "mine") },
		"marketplace invalid": func(b packBox) { b.write("one/apm.yml", "name: one\n"); b.write(guardCodex, "[]") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(guardManifest+"targets: [claude]\ndependencies:\n  apm: []\n"))
			setup(b)
			var names []string
			if b.exists("build") {
				names = append(names, "NOTES.md")
			}
			if b.exists(guardCodex) {
				names = append(names, "marketplace.json")
			}
			b.stops(names, "pack")
			b.succeeds("pack", "--force")
			if !b.exists(guardClaude) || !b.exists("build/demo-1.0.0/plugin.json") {
				t.Error("--force did not write every output")
			}
		})
	}
}

func TestPackStopsAtAHandWrittenValueInAPluginSource(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"commit", "note", "sha"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(guardManifest))
			b.succeeds("pack")
			b.editJSON(guardCodex, func(d map[string]any) {
				guardPlugin(d, 0)["source"].(map[string]any)[key] = "0123456789012345678901234567890123456789"
			})
			b.stops([]string{"plugins.one.source." + key}, "pack")
			b.succeeds("pack", "--force")
			b.succeeds("pack")
		})
	}
}
