package main

import (
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func (b packBox) holding(content string) []string {
	b.t.Helper()
	var found []string
	for name, got := range b.tree() {
		if got == "file "+content {
			found = append(found, strings.TrimPrefix(name, "/"))
		}
	}
	return found
}

func TestPackThatStopsKeepsWhatChangedInTheOutputsItWrote(t *testing.T) {
	t.Parallel()
	const zipRel, tarRel = bundleDirRel + ".zip", bundleDirRel + ".tar.gz"
	dirArgs, zipArgs := []string{"pack"}, []string{"pack", "--archive"}
	tarArgs := []string{"pack", "--archive", "--archive-format", "tar.gz"}
	for name, tc := range map[string]struct {
		args         []string
		output, file string
	}{
		"a file added to the directory":     {dirArgs, bundleDirRel, bundleDirRel + "/late.txt"},
		"a file of the directory edited":    {dirArgs, bundleDirRel, bundleDirRel + "/agents/a.agent.md"},
		"the lock of the directory edited":  {dirArgs, bundleDirRel, bundleDirRel + "/apm.lock.yaml"},
		"a desktop file, which pack writes": {dirArgs, bundleDirRel, bundleDirRel + "/.DS_Store"},
		"the zip edited":                    {zipArgs, zipRel, zipRel},
		"the tar.gz edited":                 {tarArgs, tarRel, tarRel},
		"claude's marketplace edited":       {dirArgs, guardClaude, guardClaude},
		"codex's marketplace edited":        {zipArgs, guardCodex, guardCodex},
		"claude's plugin manifest edited":   {dirArgs, claudePlugin, claudePlugin},
	} {
		for _, hadOld := range []bool{false, true} {
			if hadOld && tc.output == claudePlugin {
				continue
			}
			t.Run(name+map[bool]string{false: "/first run", true: "/over an old output"}[hadOld], func(t *testing.T) {
				t.Parallel()
				b := newEveryOutputBox(t)
				if hadOld {
					b.succeeds(tc.args...)
					b.remove(copilotPlugin)
				}
				b.write("one/apm.yml", "name: one\nversion: 1.0.0\ndescription: changed\n")
				b.write(".apm/agents/a.agent.md", "new text\n")
				before := b.tree()
				res := b.runWhileAll([]intrusion{
					{"place", copilotPlugin, tc.file, "mine"},
					{"place", copilotPlugin, copilotPlugin, "theirs"},
				}, tc.args...)
				text := filepath.ToSlash(res.text())

				if res.code != 1 || strings.Contains(text, "wrote nothing") || !strings.Contains(text, "pack stopped") {
					t.Errorf("exit %d, want 1 and no claim that nothing was written\n%s", res.code, text)
				}
				if got := b.holding("theirs"); len(got) != 1 || got[0] != copilotPlugin {
					t.Errorf("the file that appeared is in %v", got)
				}
				mine := b.holding("mine")
				if len(mine) != 1 {
					t.Fatalf("the user's content is in %v, want one place\n%s", mine, text)
				}
				kept := tc.output
				if hadOld {
					for kept = mine[0]; !strings.HasPrefix(path.Base(kept), ".apm-"); kept = path.Dir(kept) {
						if kept == "." {
							t.Fatalf("the user's content is in %s, want it beside the old output", mine[0])
						}
					}
				} else if mine[0] != tc.file {
					t.Errorf("the user's content is in %s, want it to stay in %s", mine[0], tc.file)
				}
				if !strings.Contains(text, kept) {
					t.Errorf("the output does not name %s\n%s", kept, text)
				}
				after := b.tree()
				for name, content := range before {
					if after[name] != content {
						t.Errorf("%s = %q, want it as before: %q", name, after[name], content)
					}
				}
				for name, content := range after {
					if _, had := before[name]; !had && content != "directory" && name != "/"+copilotPlugin && !strings.HasPrefix(name, "/"+kept) {
						t.Errorf("%s stayed", name)
					}
				}
			})
		}
	}
}

func TestPackThatCannotPutAnOutputBackKeepsBoth(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ output, appears, oldFile string }{
		"directory":   {bundleDirRel, bundleDirRel + "/late.txt", "agents/a.agent.md"},
		"marketplace": {guardCodex, guardCodex, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newEveryOutputBox(t)
			b.succeeds("pack")
			b.remove(copilotPlugin)
			old := b.read(path.Join(tc.output, tc.oldFile))
			b.write("apm.yml", strings.Replace(b.read("apm.yml"), "category: tools", "category: others", 1))
			b.write(".apm/agents/a.agent.md", "new text\n")
			res := b.runWhileAll([]intrusion{
				{"place", copilotPlugin, copilotPlugin, "theirs"},
				{"put back", tc.output, tc.appears, "mine"},
			}, "pack")
			text := filepath.ToSlash(res.text())
			if res.code != 1 || strings.Contains(text, "wrote nothing") {
				t.Errorf("exit %d, want 1 and no claim that nothing was written\n%s", res.code, text)
			}
			if got := b.holding("mine"); len(got) != 1 || got[0] != tc.appears {
				t.Errorf("the file that appeared is in %v", got)
			}
			spares := 0
			for name, content := range b.tree() {
				if tc.oldFile != "" && content != "directory" || tc.oldFile == "" && content == "directory" {
					continue
				}
				if strings.HasPrefix(path.Base(name), "old-") || strings.HasPrefix(path.Base(name), "new-") || strings.HasPrefix(path.Base(name), ".apm-") && tc.oldFile == "" {
					spares++
					if !strings.Contains(text, strings.TrimPrefix(name, "/")) {
						t.Errorf("the output does not name %s\n%s", name, text)
					}
				}
			}
			if spares != 2 {
				t.Errorf("%d outputs are kept, want the old one and the new one\n%s", spares, text)
			}
			if got := b.holding(old); len(got) != 1 {
				t.Errorf("the old content is in %v, want one place", got)
			}
		})
	}
}
