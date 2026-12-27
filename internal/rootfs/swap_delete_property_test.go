package rootfs

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type deleteBox struct {
	t        *testing.T
	dir      string
	rng      *rand.Rand
	mustStay map[string]bool
	n        int
}

func (d *deleteBox) must(err error) {
	d.t.Helper()
	if err != nil {
		d.t.Fatal(err)
	}
}

func (d *deleteBox) at(rel string) string { return filepath.Join(d.dir, filepath.FromSlash(rel)) }

func (d *deleteBox) write(rel, content string) {
	d.must(os.MkdirAll(filepath.Dir(d.at(rel)), 0o755))
	d.must(os.WriteFile(d.at(rel), []byte(content), 0o644))
}

func (d *deleteBox) mine(rel string) {
	if old, err := os.ReadFile(d.at(rel)); err == nil {
		delete(d.mustStay, string(old))
	}
	d.n++
	content := fmt.Sprintf("content of the user, number %d", d.n)
	d.mustStay[content] = true
	d.write(rel, content)
}

func (d *deleteBox) entries() (files map[string]string, dirs []string) {
	files = map[string]string{}
	d.must(filepath.WalkDir(d.dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(d.dir, p)
		rel = filepath.ToSlash(rel)
		switch {
		case err != nil:
		case e.IsDir():
			dirs = append(dirs, rel)
		case e.Type().IsRegular():
			var data []byte
			data, err = os.ReadFile(p)
			files[rel] = string(data)
		default:
			files[rel] = "a link"
		}
		return err
	}))
	return files, dirs
}

func inScratch(rel string) bool { return strings.Contains("/"+rel, "/.apm-") }

func (d *deleteBox) names(err error, rel string) bool {
	if err == nil {
		return false
	}
	text := filepath.ToSlash(err.Error()) + "\n"
	for p := rel; inScratch(p); p = path.Dir(p) {
		full := filepath.ToSlash(d.at(p))
		for _, end := range []string{" ", ":", "\n"} {
			if strings.Contains(text, full+end) {
				return true
			}
		}
	}
	return false
}

func (d *deleteBox) intrude() string {
	files, dirs := d.entries()
	var scratchFiles, scratchDirs []string
	for rel := range files {
		if inScratch(rel) && files[rel] != "a link" {
			scratchFiles = append(scratchFiles, rel)
		}
	}
	for _, rel := range dirs {
		if inScratch(rel) {
			scratchDirs = append(scratchDirs, rel)
		}
	}
	slices.Sort(scratchFiles)
	pick := func(from []string) string { return from[d.rng.IntN(len(from))] }
	switch kind := d.rng.IntN(5); {
	case kind == 0 && len(scratchDirs) > 0:
		moved, elsewhere := pick(scratchDirs), fmt.Sprintf("elsewhere-%d", d.n)
		d.must(os.Rename(d.at(moved), d.at(elsewhere)))
		createEscapeLink(d.t, d.at(moved), d.at(elsewhere))
		for rel, content := range files {
			if strings.HasPrefix(rel, moved+"/") {
				d.mustStay[content] = true
			}
		}
		return "a directory became a link"
	case kind <= 2 && len(scratchFiles) > 0:
		d.mine(pick(scratchFiles))
		return "a file was edited"
	case len(scratchDirs) > 0:
		d.mine(pick(scratchDirs) + "/late/note.txt")
		return "a file was added"
	}
	return "nothing to change"
}

func TestOnlyWhatPackWroteIsDeletedProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261227, 4))
	outcomes := map[string]int{}
	for i := range 400 {
		d := &deleteBox{t: t, dir: t.TempDir(), rng: rng, mustStay: map[string]bool{}}
		archive, finish, stuck := rng.IntN(2) == 0, rng.IntN(2) == 0, rng.IntN(4) == 0
		for rel, content := range map[string]string{"out/bundle/a": "old a", "out/bundle/sub/b": "old b", "out/bundle.zip": "old zip", "file.json": "old json"} {
			if rng.IntN(2) == 0 {
				d.write(rel, content)
				if !finish {
					d.mustStay[content] = true
				}
			}
		}

		b, err := OpenBatch(d.dir)
		d.must(err)
		d.must(b.MakeDirs("out"))
		out, err := b.Root().Sub("out")
		d.must(err)
		stage, err := out.MkdirTemp()
		d.must(err)
		swap := out.NewSwap(stage)
		b.Add(swap.Undo, swap.Finish)
		names := []string{"bundle/a", "bundle/sub/b", "bundle.zip"}
		for _, name := range names {
			d.write("out/"+stage+"/"+name, "new "+name)
		}
		d.must(swap.Built(names))
		_, err = swap.SetAside("bundle", false)
		d.must(err)
		placed := "bundle"
		if archive {
			placed = "bundle.zip"
			_, err = swap.SetAside(placed, true)
			d.must(err)
		}
		d.must(swap.Place(stage+"/"+placed, placed, false))
		d.must(b.ReplaceFile("file.json", []byte("new json"), nil))

		outcome, when := "nothing changed", rng.IntN(12)
		restore := SetReplaceHookForTest(func(step, at string) {
			switch {
			case step == "put back" && stuck:
				stuck = false
				outcome = "the old one could not go back"
				rel, err := filepath.Rel(d.dir, at)
				d.must(err)
				if filepath.Base(rel) == "bundle" {
					rel += "/late.txt"
				}
				d.mine(filepath.ToSlash(rel))
			case step == "delete":
				if when--; when == 0 {
					outcome = d.intrude()
				}
			}
		})
		if finish {
			err = errors.Join(b.Finish()...)
		} else {
			err = b.Undo()
		}
		restore()
		d.must(errors.Join(out.Close(), b.Close()))
		outcomes[outcome]++

		files, dirs := d.entries()
		say := func(format string, args ...any) {
			t.Fatalf("case %d (archive %v, finish %v, %s): %s\nfiles %v\ndirectories %v\nerror: %v", i, archive, finish, outcome, fmt.Sprintf(format, args...), files, dirs, err)
		}
		if outcome == "nothing changed" && err != nil {
			say("want no error")
		}
		for rel, content := range files {
			delete(d.mustStay, content)
			if inScratch(rel) && !d.names(err, rel) {
				say("the error does not name %s", rel)
			}
		}
		for _, rel := range dirs {
			held := slices.ContainsFunc(dirs, func(o string) bool { return strings.HasPrefix(o, rel+"/") })
			for file := range files {
				held = held || strings.HasPrefix(file, rel+"/")
			}
			if inScratch(rel) && !held && !d.names(err, rel) {
				say("the empty directory %s stayed", rel)
			}
		}
		if len(d.mustStay) > 0 {
			say("lost %v", d.mustStay)
		}
	}
	for _, want := range []string{"nothing changed", "the old one could not go back", "a directory became a link", "a file was edited", "a file was added"} {
		if outcomes[want] == 0 {
			t.Errorf("no case where %s: %v", want, outcomes)
		}
	}
}

func TestBuiltTakesOnlyTheNamesPackWrote(t *testing.T) {
	dir := t.TempDir()
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	stage, err := rw.MkdirTemp()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bundle/a", "bundle/note.txt"} {
		if err := rw.WriteFile(stage+"/"+name, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	swap := rw.NewSwap(stage)
	if err := swap.Built([]string{"bundle/a"}); err != nil {
		t.Fatal(err)
	}
	err = swap.Undo()
	note := filepath.Join(dir, stage, "bundle", "note.txt")
	if _, statErr := os.Stat(note); statErr != nil || err == nil || !strings.Contains(err.Error(), note) {
		t.Errorf("Undo = %v, want %s kept and named: %v", err, note, statErr)
	}
	if _, err := os.Stat(filepath.Join(dir, stage, "bundle", "a")); !os.IsNotExist(err) {
		t.Errorf("the file pack wrote stayed: %v", err)
	}
}

func TestUndoLeavesAFileInThePlaceOfADirectoryItMade(t *testing.T) {
	dir := t.TempDir()
	b, err := OpenBatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	made := filepath.Join(dir, "made")
	if err := errors.Join(b.MakeDirs("made"), os.Remove(made), os.WriteFile(made, []byte("mine"), 0o644), b.Undo()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(made); string(got) != "mine" {
		t.Errorf("made = %q, %v, want the user's file", got, err)
	}
}

func TestBuiltTakesANameInAnotherCaseOnlyWhenItIsTheSameFile(t *testing.T) {
	for _, names := range [][2]string{
		{"A.md", "a.md"},
		{"a.md", "A.md"},
		{"\u0130.md", "i.md"},
		{"i.md", "\u0130.md"},
		{"Agents/x.md", "agents/x.md"},
		{"agents/x.md", "Agents/x.md"},
		{"\u0130/x.md", "i/x.md"},
		{"i/x.md", "\u0130/x.md"},
	} {
		wrote, added := names[0], names[1]
		t.Run(fmt.Sprintf("pack wrote %+q, another program %+q", wrote, added), func(t *testing.T) {
			rw, err := OpenRootWriter(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer rw.Close()
			stage, err := rw.MkdirTemp()
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{added, wrote} {
				if err := rw.WriteFile(stage+"/"+name, []byte(name), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			there, err := rw.ReadFile(stage + "/" + added)
			if err != nil {
				t.Fatal(err)
			}
			same := string(there) == wrote
			swap := rw.NewSwap(stage)
			if err := swap.Built([]string{wrote}); err != nil {
				t.Fatal(err)
			}
			err = swap.Undo()
			if same {
				if _, statErr := rw.Lstat(stage); err != nil || !os.IsNotExist(statErr) {
					t.Errorf("one file under two names: Undo = %v, and the temporary directory: %v", err, statErr)
				}
				return
			}
			other := rw.Path(stage + "/" + added)
			if got, readErr := os.ReadFile(other); string(got) != added || err == nil || !strings.Contains(err.Error(), other) {
				t.Errorf("Undo = %v, want %s kept and named: %q, %v", err, other, got, readErr)
			}
			if _, err := rw.Lstat(stage + "/" + wrote); !os.IsNotExist(err) {
				t.Errorf("the file pack wrote stayed: %v", err)
			}
		})
	}
}

func TestFinishKeepsWhatIsAddedOnceTheOldOutputWasMoved(t *testing.T) {
	dir := t.TempDir()
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if err := rw.WriteFile("bundle/a", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	stage, err := rw.MkdirTemp()
	if err != nil {
		t.Fatal(err)
	}
	swap := rw.NewSwap(stage)
	old, err := swap.SetAside("bundle", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := rw.WriteFile(old+"/late.txt", []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = swap.Finish()
	late := rw.Path(old + "/late.txt")
	if got, readErr := os.ReadFile(late); string(got) != "mine" || err == nil || !strings.Contains(err.Error(), late) {
		t.Errorf("Finish = %v, want %s kept and named: %q, %v", err, late, got, readErr)
	}
	if _, err := os.Stat(rw.Path(old + "/a")); !os.IsNotExist(err) {
		t.Errorf("the old file stayed: %v", err)
	}
}

func TestFinishDeletesNothingThroughALinkInsideTheProject(t *testing.T) {
	dir := t.TempDir()
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if err := rw.WriteFile("bundle/sub/a", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	stage, err := rw.MkdirTemp()
	if err != nil {
		t.Fatal(err)
	}
	swap := rw.NewSwap(stage)
	old, err := swap.SetAside("bundle", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := rw.Rename(old+"/sub", "elsewhere"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.FromSlash("../../elsewhere"), rw.Path(old+"/sub")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if got, err := rw.ReadFile(old + "/sub/a"); string(got) != "old" {
		t.Fatalf("the link does not lead to the moved directory: %q, %v", got, err)
	}
	err = swap.Finish()
	if got, readErr := rw.ReadFile("elsewhere/a"); string(got) != "old" {
		t.Errorf("Finish deleted a file through the link: %v", readErr)
	}
	if link := rw.Path(old + "/sub"); err == nil || !strings.Contains(err.Error(), link) {
		t.Errorf("Finish = %v, want the link %s named", err, link)
	}
}
