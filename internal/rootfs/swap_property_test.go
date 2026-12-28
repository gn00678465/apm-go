package rootfs

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type undoBox struct {
	t        *testing.T
	dir      string
	mustStay map[string]bool
	at       map[string]string
	n        int
}

func (u *undoBox) write(rel, content string) {
	path := filepath.Join(u.dir, filepath.FromSlash(rel))
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
		u.t.Fatal(err)
	}
}

func (u *undoBox) mine(rel string) {
	if overwritten, ok := u.at[rel]; ok {
		delete(u.mustStay, overwritten)
	}
	u.n++
	u.at[rel] = fmt.Sprintf("mine %d", u.n)
	u.mustStay[u.at[rel]] = true
	u.write(rel, u.at[rel])
}

func (u *undoBox) movedAside() { clear(u.at) }

func (u *undoBox) replaceBoth() *Batch {
	b, err := OpenBatch(u.dir)
	if err != nil {
		u.t.Fatal(err)
	}
	if err := b.MakeDirs("out"); err != nil {
		u.t.Fatal(err)
	}
	out, err := b.Root().Sub("out")
	if err != nil {
		u.t.Fatal(err)
	}
	u.t.Cleanup(func() { b.Close(); out.Close() })
	stage, err := out.MkdirTemp()
	if err != nil {
		u.t.Fatal(err)
	}
	u.write("out/"+stage+"/bundle/a", "new a")
	u.write("out/"+stage+"/bundle/sub/b", "new b")
	swap := out.NewSwap(stage)
	b.Add(swap.Undo, swap.Finish)
	if _, err := swap.SetAside("bundle", false); err != nil {
		u.t.Fatal(err)
	}
	if err := swap.Place(stage+"/bundle", "bundle", false); err != nil {
		u.t.Fatal(err)
	}
	if err := b.ReplaceFile("file.json", []byte("new"), nil); err != nil {
		u.t.Fatal(err)
	}
	return b
}

func TestUndoNeverLosesContentPackDidNotWriteProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(12, 27))
	outcomes := map[string]int{}
	for i := range 300 {
		u := &undoBox{t: t, dir: t.TempDir(), mustStay: map[string]bool{}, at: map[string]string{}}
		for _, rel := range []string{"out/bundle/a", "file.json"} {
			if rng.IntN(2) == 0 {
				u.mine(rel)
			}
		}
		before := filesOf(t, u.dir)
		b := u.replaceBoth()
		u.movedAside()

		outcome := "nothing changed"
		for range rng.IntN(3) {
			outcome = "changed after it was placed"
			switch at := rng.IntN(5); at {
			case 4:
				if err := os.MkdirAll(filepath.Join(u.dir, "out", "bundle", "empty"), 0o755); err != nil {
					t.Fatal(err)
				}
			default:
				u.mine([]string{"out/bundle/late", "out/bundle/a", "out/bundle/sub/deep/c", "file.json"}[at])
			}
		}
		appears := rng.IntN(3) == 0
		restore := SetReplaceHookForTest(func(step, at string) {
			if step == "put back" && appears {
				appears, outcome = false, "appeared before the old one was back"
				u.movedAside()
				u.mine(map[bool]string{true: "out/bundle/late", false: "file.json"}[filepath.Base(at) == "bundle"])
			}
		})
		err := b.Undo()
		restore()
		outcomes[outcome]++

		after := filesOf(t, u.dir)
		if outcome == "nothing changed" {
			if err != nil || !maps.Equal(after, before) {
				t.Fatalf("case %d: err = %v, want everything as it was\nbefore %v\nafter  %v", i, err, before, after)
			}
			continue
		}
		if err == nil {
			t.Fatalf("case %d (%s): Undo does not say what it kept: %v", i, outcome, after)
		}
		for name, content := range after {
			delete(u.mustStay, content)
			if at := strings.Index(name, ".apm-"); at >= 0 {
				if spare, _, _ := strings.Cut(name[at:], "/"); !strings.Contains(err.Error(), spare) {
					t.Fatalf("case %d (%s): the error does not name %s: %v", i, outcome, name, err)
				}
			}
		}
		if len(u.mustStay) > 0 {
			t.Fatalf("case %d (%s): lost %v\nafter %v\n%v", i, outcome, u.mustStay, after, err)
		}
	}
	if len(outcomes) != 3 {
		t.Fatalf("outcomes = %v, want all three", outcomes)
	}
}

func TestReplaceFileTwiceKeepsWhatChangedInBetween(t *testing.T) {
	dir := t.TempDir()
	b, err := OpenBatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	refused := errors.New("refused")
	check := func(_ []byte, exists bool) error {
		if exists {
			return refused
		}
		return nil
	}
	for _, data := range []string{"one", "two"} {
		if err := b.ReplaceFile("out.json", []byte(data), check); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "out.json")
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.ReplaceFile("out.json", []byte("three"), check); !errors.Is(err, refused) {
		t.Errorf("err = %v, want the one of the check", err)
	}
	err = b.Undo()
	var files []string
	for name, content := range filesOf(t, dir) {
		if content == "directory" {
			continue
		}
		files = append(files, content)
		if err == nil || !strings.Contains(err.Error(), filepath.Base(name)) {
			t.Errorf("Undo = %v, want %s named", err, name)
		}
	}
	if len(files) != 1 || files[0] != "mine" {
		t.Errorf("files = %q, want the user's alone", files)
	}
}
