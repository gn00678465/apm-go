package main

import (
	"maps"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPackKeepsTheOldOutputThatAnotherProgramHoldsOpen(t *testing.T) {
	for share, mode := range map[string]uint32{
		"for reading alone":       windows.FILE_SHARE_READ,
		"with deletion allowed":   windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE,
		"for reading and writing": windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE,
	} {
		for _, args := range [][]string{{"pack"}, {"pack", "--force"}, {"pack", "--archive"}} {
			t.Run(share+"/"+strings.Join(args, " "), func(t *testing.T) {
				b := newBundlePackBox(t)
				b.succeeds("pack")
				b.write(".apm/agents/a.agent.md", "new text\n")
				before := b.tree()
				name, err := windows.UTF16PtrFromString(b.path("build/demo-1.0.0/plugin.json"))
				if err != nil {
					t.Fatal(err)
				}
				h, err := windows.CreateFile(name, windows.GENERIC_READ, mode, nil, windows.OPEN_EXISTING, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				res := b.run(args...)
				windows.CloseHandle(h)
				t.Logf("exit %d\n%s", res.code, res.text())
				if res.code != 1 || !strings.Contains(res.text(), "demo-1.0.0") {
					t.Errorf("exit %d, want 1 and the directory named\n%s", res.code, res.text())
				}
				if after := b.tree(); !maps.Equal(after, before) {
					t.Errorf("the old output changed:\nbefore %v\nafter  %v", before, after)
				}
				b.succeeds(args...)
				b.noScratch()
			})
		}
	}
}
