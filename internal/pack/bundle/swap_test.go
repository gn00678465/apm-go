package bundle

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/rootfs"
)

func outputTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		tree[filepath.ToSlash(strings.TrimPrefix(p, dir+string(filepath.Separator)))] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestReplacePutsTheOldOutputBackWhenTheNewOneCannotTakeItsPlace(t *testing.T) {
	for name, archive := range map[string]bool{"directory": false, "archive": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mustWriteFile(t, filepath.Join(dir, "demo-1.0.0", "agents", "a.md"), "old")
			mustWriteFile(t, filepath.Join(dir, "demo-1.0.0.zip", "in-a-directory"), "old")
			before := outputTree(t, dir)
			rw, err := rootfs.OpenRootWriter(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer rw.Close()
			stage, err := rw.MkdirTemp()
			if err != nil {
				t.Fatal(err)
			}

			b := &Bundle{opts: ProduceOptions{Archive: archive, Force: true}, rel: "demo-1.0.0"}
			s := &swap{Swap: rw.NewSwap(stage), rw: rw, stage: stage}
			if err := b.replace(s); err == nil {
				t.Fatal("replace found a new output in an empty staging directory")
			}
			if err := s.Undo(); err != nil {
				t.Fatal(err)
			}
			if after := outputTree(t, dir); !maps.Equal(after, before) {
				t.Errorf("output = %v, want the old one %v", after, before)
			}
			if _, err := os.Stat(filepath.Join(dir, stage)); !os.IsNotExist(err) {
				t.Errorf("the staging directory stayed: %v", err)
			}
		})
	}
}
