package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func (b packBox) modes() map[string]fs.FileMode {
	b.t.Helper()
	modes := map[string]fs.FileMode{}
	err := filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil {
			modes[p] = info.Mode()
		}
		return err
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return modes
}

func (b packBox) chmod(rel string, mode fs.FileMode) {
	b.t.Helper()
	if err := os.Chmod(b.path(rel), mode); err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = os.Chmod(b.path(rel), mode|0o200) })
}

func TestPackAndAReadOnlyOutput(t *testing.T) {
	t.Parallel()
	const zipRel, tarRel = bundleDirRel + ".zip", bundleDirRel + ".tar.gz"
	dirArgs, zipArgs := []string{"pack"}, []string{"pack", "--archive"}
	tarArgs := []string{"pack", "--archive", "--archive-format", "tar.gz"}
	for name, tc := range map[string]struct {
		args, first []string
		output      string
		directory   bool
		refusedOn   string
		forceAlone  bool
	}{
		"claude's marketplace":            {args: dirArgs, first: dirArgs, output: guardClaude, refusedOn: "windows"},
		"codex's marketplace":             {args: dirArgs, first: dirArgs, output: guardCodex, refusedOn: "windows"},
		"claude's plugin manifest":        {args: dirArgs, first: dirArgs, output: claudePlugin, refusedOn: "windows", forceAlone: true},
		"copilot's plugin manifest":       {args: dirArgs, first: dirArgs, output: copilotPlugin, refusedOn: "windows", forceAlone: true},
		"the zip":                         {args: zipArgs, first: zipArgs, output: zipRel, refusedOn: "windows"},
		"the tar.gz":                      {args: tarArgs, first: tarArgs, output: tarRel, refusedOn: "windows"},
		"a file of the directory":         {args: dirArgs, first: dirArgs, output: bundleDirRel + "/agents/a.agent.md"},
		"a file of the directory, zip":    {args: zipArgs, first: dirArgs, output: bundleDirRel + "/agents/a.agent.md"},
		"the directory":                   {args: dirArgs, first: dirArgs, output: bundleDirRel, directory: true, refusedOn: "unix"},
		"a directory in it":               {args: dirArgs, first: dirArgs, output: bundleDirRel + "/agents", directory: true, refusedOn: "unix"},
		"a directory in it, with archive": {args: zipArgs, first: dirArgs, output: bundleDirRel + "/agents", directory: true, refusedOn: "unix"},
	} {
		for _, force := range []bool{false, true} {
			args := tc.args
			if force {
				args = append([]string{"pack", "--force"}, tc.args[1:]...)
			}
			t.Run(name+"/"+strings.Join(args, " "), func(t *testing.T) {
				t.Parallel()
				refused := (tc.refusedOn == "windows") == (runtime.GOOS == "windows") && tc.refusedOn != ""
				if refused && tc.refusedOn == "unix" && os.Geteuid() == 0 {
					t.Skip("root writes in a directory whatever its mode")
				}
				b := newEveryOutputBox(t)
				b.succeeds(tc.first...)
				b.write("one/apm.yml", "name: one\nversion: 1.0.0\ndescription: changed\n")
				b.write(".apm/agents/a.agent.md", "new text\n")
				mode := fs.FileMode(0o444)
				if tc.directory {
					mode = 0o555
				}
				b.chmod(tc.output, mode)
				before, modes := b.tree(), b.modes()
				res := b.run(args...)
				if !refused || tc.forceAlone && !force {
					if res.code != 0 {
						t.Fatalf("exit %d, want 0\n%s", res.code, res.text())
					}
					b.noScratch()
					return
				}
				if text := filepath.ToSlash(res.text()); res.code != 1 || !strings.Contains(text, tc.output) && !tc.directory || tc.directory && !strings.Contains(text, bundleDirRel) {
					t.Errorf("exit %d, want 1 and %s named\n%s", res.code, tc.output, text)
				}
				if after := b.tree(); !maps.Equal(after, before) {
					t.Errorf("pack changed something:\nbefore %v\nafter  %v", before, after)
				}
				if after := b.modes(); !maps.Equal(after, modes) {
					t.Errorf("pack changed a mode:\nbefore %v\nafter  %v", modes, after)
				}
			})
		}
	}
}
