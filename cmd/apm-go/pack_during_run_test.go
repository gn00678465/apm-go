package main

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

const everyOutputManifest = guardManifest + "targets: [claude, copilot]\ndependencies:\n  apm: []\n"

const (
	claudePlugin  = ".claude-plugin/plugin.json"
	copilotPlugin = ".github/plugin/plugin.json"
)

func newEveryOutputBox(t *testing.T) packBox {
	t.Helper()
	b := newPackBox(t, guardFiles(everyOutputManifest))
	b.write(".apm/agents/a.agent.md", "agent a\n")
	return b
}

func (b packBox) runWhile(step, place, file, content string, args ...string) childResult {
	b.t.Helper()
	return b.runWhileAll([]intrusion{{step, place, file, content}}, args...)
}

type intrusion struct{ step, place, file, content string }

func (b packBox) runWhileAll(all []intrusion, args ...string) childResult {
	b.t.Helper()
	var specs []string
	for _, i := range all {
		specs = append(specs, strings.Join([]string{i.step, i.place, i.file, i.content}, "|"))
	}
	res := mustRunChild(b.t, b.dir, b.home, []string{childIntrudeEnv + "=" + strings.Join(specs, "\x1f")}, args...)
	done, err := os.ReadFile(filepath.Join(b.home, childIntrudeEnv))
	for _, i := range all {
		if err != nil || !strings.Contains(string(done), i.step+" "+i.place+"\n") {
			b.t.Fatalf("pack never came to %s %s: %v\n%s", i.step, i.place, err, res.text())
		}
	}
	return res
}

func TestPackKeepsWhatChangesWhileItRuns(t *testing.T) {
	t.Parallel()
	const zipRel, tarRel = bundleDirRel + ".zip", bundleDirRel + ".tar.gz"
	dirArgs, zipArgs := []string{"pack"}, []string{"pack", "--archive"}
	tarArgs := []string{"pack", "--archive", "--archive-format", "tar.gz"}
	for name, tc := range map[string]struct {
		args              []string
		old               []string
		step, place, file string
	}{
		"a file added to the bundle":              {dirArgs, dirArgs, "move", bundleDirRel, bundleDirRel + "/late.txt"},
		"a file of the bundle edited":             {dirArgs, dirArgs, "move", bundleDirRel, bundleDirRel + "/agents/a.agent.md"},
		"a file added to the directory, archive":  {zipArgs, dirArgs, "move", bundleDirRel, bundleDirRel + "/late.txt"},
		"the bundle appears":                      {dirArgs, nil, "place", bundleDirRel, bundleDirRel + "/late.txt"},
		"a file in the bundle's place":            {dirArgs, nil, "move", bundleDirRel, bundleDirRel},
		"the zip changed":                         {zipArgs, zipArgs, "move", zipRel, zipRel},
		"the zip appears":                         {zipArgs, nil, "place", zipRel, zipRel},
		"the zip appears after the last look":     {zipArgs, zipArgs, "place", zipRel, zipRel},
		"the tar.gz changed":                      {tarArgs, tarArgs, "move", tarRel, tarRel},
		"the tar.gz appears":                      {tarArgs, nil, "place", tarRel, tarRel},
		"claude's marketplace edited":             {dirArgs, dirArgs, "move", guardClaude, guardClaude},
		"codex's marketplace edited":              {dirArgs, dirArgs, "move", guardCodex, guardCodex},
		"codex's marketplace edited, archive":     {zipArgs, zipArgs, "move", guardCodex, guardCodex},
		"codex's marketplace appears":             {dirArgs, nil, "place", guardCodex, guardCodex},
		"codex's marketplace appears before it":   {dirArgs, nil, "move", guardCodex, guardCodex},
		"claude's plugin manifest appears":        {dirArgs, nil, "place", claudePlugin, claudePlugin},
		"copilot's plugin manifest appears":       {dirArgs, nil, "place", copilotPlugin, copilotPlugin},
		"copilot's plugin manifest appears early": {zipArgs, nil, "move", copilotPlugin, copilotPlugin},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newEveryOutputBox(t)
			if tc.old != nil {
				b.succeeds(tc.old...)
				if tc.file == copilotPlugin || tc.file == claudePlugin {
					b.remove(tc.file)
				}
			}
			b.write("one/apm.yml", "name: one\nversion: 1.0.0\ndescription: changed\n")
			b.write(".apm/agents/a.agent.md", "new text\n")
			before := b.tree()
			res := b.runWhile(tc.step, tc.place, tc.file, "mine\n", tc.args...)
			after := b.tree()

			mine := 0
			for path, content := range after {
				if content == "file mine\n" {
					mine++
					delete(after, path)
					delete(before, path)
				}
			}
			if mine != 1 {
				t.Errorf("%d files hold the user's text, want one", mine)
			}
			if name == "the zip appears after the last look" {
				if res.code != 1 || !strings.Contains(res.text(), "old output") {
					t.Errorf("exit %d, want 1 and the place of the old output named\n%s", res.code, res.text())
				}
				return
			}
			for path, content := range after {
				if _, had := before[path]; !had && content == "directory" && strings.HasPrefix("/"+tc.file, path+"/") {
					delete(after, path)
				}
			}
			if !maps.Equal(after, before) {
				t.Errorf("pack changed another output:\nbefore %v\nafter  %v", before, after)
			}
			if res.code != 1 || !strings.Contains(res.text(), "--force") || !strings.Contains(res.text(), path.Base(tc.place)) {
				t.Errorf("exit %d, want 1, the place named and --force\n%s", res.code, res.text())
			}
		})
	}
}

func TestPackForceReplacesWhatAppearsWhileItRuns(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string][2]string{
		"the bundle":      {bundleDirRel, bundleDirRel + "/late.txt"},
		"a marketplace":   {guardCodex, guardCodex},
		"plugin manifest": {copilotPlugin, copilotPlugin},
	} {
		for _, step := range []string{"move", "place"} {
			t.Run(name+"/"+step, func(t *testing.T) {
				t.Parallel()
				b := newEveryOutputBox(t)
				res := b.runWhile(step, tc[0], tc[1], "mine\n", "pack", "--force")
				if res.code != 0 {
					t.Fatalf("exit %d\n%s", res.code, res.text())
				}
				for path, content := range b.tree() {
					if content == "file mine\n" {
						t.Errorf("%s stayed", path)
					}
				}
				b.noScratch()
			})
		}
	}
}

func TestPackWritesNothingWhenOneOutputCannotBeWritten(t *testing.T) {
	t.Parallel()
	bundleAndManifests := bundleOnlyManifest + "targets: [claude, copilot]\n"
	for name, tc := range map[string]struct {
		manifest string
		setup    func(b packBox)
		want     string
		args     []string
	}{
		"claude's parent is a file":         {bundleAndManifests, func(b packBox) { b.write(".claude-plugin", "mine") }, ".claude-plugin", nil},
		"copilot's parent is a file":        {bundleAndManifests, func(b packBox) { b.write(".github/plugin", "mine") }, "plugin", nil},
		"copilot's first parent is a file":  {everyOutputManifest, func(b packBox) { b.write(".github", "mine") }, ".github", nil},
		"claude's manifest is a directory":  {bundleAndManifests, func(b packBox) { b.write(claudePlugin+"/a", "mine") }, "plugin.json", nil},
		"copilot's manifest is a directory": {everyOutputManifest, func(b packBox) { b.write(copilotPlugin+"/a", "mine") }, "plugin.json", nil},
		"copilot's parent leads out": {everyOutputManifest, func(b packBox) {
			b.write(".github/x", "mine")
			linkDirectory(b.t, b.home, b.path(".github/plugin"))
		}, "plugin", nil},
		"claude's parent leads out":        {bundleAndManifests, func(b packBox) { linkDirectory(b.t, b.home, b.path(".claude-plugin")) }, ".claude-plugin", nil},
		"a marketplace's parent is a file": {everyOutputManifest, func(b packBox) { b.write("out", "mine") }, "out", []string{"--marketplace-path", "codex=out/market.json"}},
		"the output directory is a file":   {everyOutputManifest, func(b packBox) { b.write("build", "mine") }, "build", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, guardFiles(tc.manifest))
			b.write(".apm/agents/a.agent.md", "agent a\n")
			tc.setup(b)
			before := b.tree()
			for _, extra := range [][]string{nil, {"--force"}, {"--archive"}, {"--json"}} {
				args := append(append([]string{"pack"}, tc.args...), extra...)
				res := b.run(args...)
				if res.code != 1 || !strings.Contains(res.text(), tc.want) {
					t.Errorf("%v: exit %d, want 1 and %q named\n%s", args, res.code, tc.want, res.text())
				}
				if after := b.tree(); !maps.Equal(after, before) {
					t.Errorf("%v wrote something:\nbefore %v\nafter  %v", args, before, after)
				}
			}
			if name == "the output directory is a file" || strings.HasSuffix(name, "leads out") {
				return
			}
			res := b.run(append([]string{"pack", "--dry-run"}, tc.args...)...)
			if res.code != 0 || !strings.Contains(res.stdout, "would stop here") || !strings.Contains(res.stdout, tc.want) {
				t.Errorf("--dry-run: exit %d, want 0 and a warning that names %s\n%s", res.code, tc.want, res.text())
			}
		})
	}
}
