package rootfs

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func filesOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := filepath.ToSlash(strings.TrimPrefix(p, dir))
		if d.IsDir() {
			files[name] = "directory"
			return nil
		}
		data, err := os.ReadFile(p)
		files[name] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestBatchUndoLeavesEverythingAsItWas(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.json"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := filesOf(t, dir)
	b, err := OpenBatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, rel := range []string{"old.json", "new/deep/file.json", "old.json"} {
		if err := b.ReplaceFile(rel, []byte("new "+rel), nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := filesOf(t, dir); got["/old.json"] != "new old.json" || got["/new/deep/file.json"] != "new new/deep/file.json" {
		t.Fatalf("files = %v", got)
	}
	refused := errors.New("refused")
	if err := b.ReplaceFile("other/last.json", []byte("x"), func([]byte, bool) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the one of the check", err)
	}
	if err := b.Undo(); err != nil {
		t.Fatal(err)
	}
	if after := filesOf(t, dir); !maps.Equal(after, before) {
		t.Errorf("files = %v, want %v", after, before)
	}
}

func TestBatchNeverReplacesWhatAppearsInTheFreePlace(t *testing.T) {
	for _, before := range []string{"", "old"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "out.json")
		if before != "" {
			if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		b, err := OpenBatch(dir)
		if err != nil {
			t.Fatal(err)
		}
		restore := SetReplaceHookForTest(func(step, at string) {
			if step == "place" {
				if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
					t.Error(err)
				}
			}
		})
		err = b.ReplaceFile("out.json", []byte("new"), func([]byte, bool) error { return nil })
		restore()
		if err == nil {
			t.Error("ReplaceFile replaced a file that appeared")
		}
		err = errors.Join(err, b.Undo())
		if got, _ := os.ReadFile(path); string(got) != "mine" {
			t.Errorf("out.json = %q, want the one that appeared", got)
		}
		if before != "" {
			kept := false
			for name, content := range filesOf(t, dir) {
				kept = kept || content == before && strings.Contains(err.Error(), filepath.Base(name))
			}
			if !kept {
				t.Errorf("the error does not name where the old file is: %v", err)
			}
		}
		b.Close()
	}
}

func TestCheckWritableNamesWhatIsInTheWay(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "dir", "plugin.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	for rel, ok := range map[string]bool{"file": true, "new/a.json": true, "dir/a.json": true, "file/a.json": false, "dir/plugin.json": false} {
		if err := rw.CheckWritable(rel); (err == nil) != ok {
			t.Errorf("CheckWritable(%s) = %v, want ok %v", rel, err, ok)
		}
	}
	if left := filesOf(t, dir); len(left) != 4 {
		t.Errorf("CheckWritable changed the directory: %v", left)
	}
}
