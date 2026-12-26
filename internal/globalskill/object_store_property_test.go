package globalskill

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type modelFile struct {
	body string
	exec bool
}

type treeModel struct {
	files map[string]modelFile
	dirs  map[string]bool
}

func (m treeModel) clone() treeModel {
	return treeModel{files: maps.Clone(m.files), dirs: maps.Clone(m.dirs)}
}

func (m treeModel) expected() map[string]string {
	out := map[string]string{}
	addParents := func(rel string) {
		for d := path.Dir(rel); d != "."; d = path.Dir(d) {
			out[d+"/"] = ""
		}
	}
	for rel, f := range m.files {
		out[rel] = f.body
		addParents(rel)
	}
	for d := range m.dirs {
		out[d+"/"] = ""
		addParents(d)
	}
	return out
}

func (m treeModel) taken(rel string) bool {
	for existing := range m.expected() {
		e := existing
		if len(e) > 0 && e[len(e)-1] == '/' {
			e = e[:len(e)-1]
		}
		if e == rel || len(e) > len(rel) && e[:len(rel)+1] == rel+"/" || len(rel) > len(e) && rel[:len(e)+1] == e+"/" {
			return true
		}
	}
	return false
}

func randomName(rng *rand.Rand) string {
	names := []string{"a", "b", "c", "a.b", "a-b", "b_c", "d0", "SKILL.md", "x.md"}
	return names[rng.IntN(len(names))]
}

func randomBody(rng *rand.Rand) string {
	alphabet := []string{"a", "b", "\n", "\r\n", "\r", "\x00", "é", " ", "#"}
	n := rng.IntN(12)
	out := ""
	for range n {
		out += alphabet[rng.IntN(len(alphabet))]
	}
	return out
}

func randomPath(rng *rand.Rand) string {
	depth := 1 + rng.IntN(3)
	parts := make([]string, depth)
	for i := range parts {
		parts[i] = randomName(rng)
	}
	return path.Join(parts...)
}

func randomModel(rng *rand.Rand) treeModel {
	m := treeModel{files: map[string]modelFile{"SKILL.md": {body: randomBody(rng)}}, dirs: map[string]bool{}}
	for range rng.IntN(8) {
		rel := randomPath(rng)
		if m.taken(rel) {
			continue
		}
		if rng.IntN(5) == 0 {
			m.dirs[rel] = true
			continue
		}
		m.files[rel] = modelFile{body: randomBody(rng), exec: runtime.GOOS != "windows" && rng.IntN(4) == 0}
	}
	return m
}

func mutate(rng *rand.Rand, m treeModel) (treeModel, string) {
	out := m.clone()
	rels := slices.Sorted(maps.Keys(out.files))
	switch rng.IntN(5) {
	case 0:
		rel := rels[rng.IntN(len(rels))]
		f := out.files[rel]
		f.body += "z"
		out.files[rel] = f
		return out, "a file gained a byte"
	case 1:
		rel := rels[rng.IntN(len(rels))]
		if rel == "SKILL.md" {
			break
		}
		renamed := rel + "2"
		if out.taken(renamed) {
			break
		}
		out.files[renamed] = out.files[rel]
		delete(out.files, rel)
		return out, "a file was renamed"
	case 2:
		rel := "empty-" + randomName(rng)
		if out.taken(rel) {
			break
		}
		out.dirs[rel] = true
		return out, "an empty directory was added"
	case 3:
		if runtime.GOOS == "windows" {
			break
		}
		rel := rels[rng.IntN(len(rels))]
		f := out.files[rel]
		f.exec = !f.exec
		out.files[rel] = f
		return out, "a file's executable bit flipped"
	}
	rel := "split-" + randomName(rng)
	if out.taken(rel) || out.taken(rel+"x") {
		out.files["SKILL.md"] = modelFile{body: out.files["SKILL.md"].body + "\n"}
		return out, "SKILL.md gained a newline"
	}
	out.files[rel] = modelFile{body: "ab"}
	out.files[rel+"x"] = modelFile{body: ""}
	return out, "two files were added"
}

func materialize(t *testing.T, rng *rand.Rand, dir string, m treeModel, shuffle bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var steps []string
	for rel := range m.files {
		steps = append(steps, "f"+rel)
	}
	for rel := range m.dirs {
		steps = append(steps, "d"+rel)
	}
	slices.Sort(steps)
	if shuffle {
		rng.Shuffle(len(steps), func(i, j int) { steps[i], steps[j] = steps[j], steps[i] })
	}
	for _, step := range steps {
		rel := step[1:]
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if step[0] == 'd' {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		f := m.files[rel]
		mode := os.FileMode(0o644)
		if f.exec {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(f.body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if shuffle {
			when := time.Unix(int64(rng.IntN(2_000_000_000)), 0)
			if err := os.Chtimes(p, when, when); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestHashTree_Property_SameTreeSameDigest(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261215, 1))
	base := t.TempDir()
	for i := range 150 {
		m := randomModel(rng)
		a := filepath.Join(base, fmt.Sprintf("%d-a", i))
		b := filepath.Join(base, fmt.Sprintf("%d-b", i))
		materialize(t, rng, a, m, false)
		materialize(t, rng, b, m, true)
		da, err := projector.HashTree(a)
		if err != nil {
			t.Fatal(err)
		}
		db, err := projector.HashTree(b)
		if err != nil {
			t.Fatal(err)
		}
		if da != db {
			t.Fatalf("law: one tree has one digest; tree %v built in two orders with other mtimes hashed %s and %s", m.expected(), da, db)
		}
		again, err := projector.HashTree(a)
		if err != nil || again != da {
			t.Fatalf("law: hashing is repeatable; %s then %s, %v", da, again, err)
		}
	}
}

func TestHashTree_Property_DifferentTreesDifferentDigests(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261215, 2))
	base := t.TempDir()
	for i := range 150 {
		m := randomModel(rng)
		changed, how := mutate(rng, m)
		if reflect.DeepEqual(changed, m) {
			continue
		}
		a := filepath.Join(base, fmt.Sprintf("%d-a", i))
		b := filepath.Join(base, fmt.Sprintf("%d-b", i))
		materialize(t, rng, a, m, true)
		materialize(t, rng, b, changed, true)
		da, err := projector.HashTree(a)
		if err != nil {
			t.Fatal(err)
		}
		db, err := projector.HashTree(b)
		if err != nil {
			t.Fatal(err)
		}
		if da == db {
			t.Fatalf("law: different trees have different digests; %s, yet both hash %s:\n%v\n%v", how, da, m.expected(), changed.expected())
		}
	}
}

type storedObject struct {
	files map[string]string
	times map[string]time.Time
	modes map[string]os.FileMode
}

func snapshotObject(t *testing.T, dir string) storedObject {
	t.Helper()
	obj := storedObject{files: readTree(t, dir), times: map[string]time.Time{}, modes: map[string]os.FileMode{}}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		obj.times[p] = info.ModTime()
		obj.modes[p] = info.Mode()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestObjectStore_Property_StoredObjectsNeverChange(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261215, 3))
	p := testPaths(t)
	s := NewObjectStore(p)
	pool := make([]treeModel, 6)
	for i := range pool {
		pool[i] = randomModel(rng)
	}
	pool[5] = pool[0].clone()
	ids := []SkillID{"alpha", "beta"}
	stored := map[string]storedObject{}
	modelOf := map[string]treeModel{}
	srcBase := t.TempDir()
	for step := range 60 {
		id := ids[rng.IntN(len(ids))]
		m := pool[rng.IntN(len(pool))]
		src := filepath.Join(srcBase, fmt.Sprint(step))
		materialize(t, rng, src, m, true)
		rev, _, err := s.Ingest(id, src)
		if err != nil {
			t.Fatalf("step %d: Ingest: %v", step, err)
		}
		dir := p.ObjectDir(id, rev)
		key := string(id) + "/" + string(rev)
		if got := readTree(t, dir); !reflect.DeepEqual(got, m.expected()) {
			t.Fatalf("step %d: law: an object holds its source tree; %s holds %v, want %v", step, key, got, m.expected())
		}
		if prev, ok := modelOf[key]; ok && !reflect.DeepEqual(prev.expected(), m.expected()) {
			t.Fatalf("step %d: law: one rev names one tree; %s was %v and is now claimed by %v", step, key, prev.expected(), m.expected())
		}
		if runtime.GOOS != "windows" {
			for rel, f := range m.files {
				info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
				if err != nil || (info.Mode().Perm()&0o111 != 0) != f.exec {
					t.Fatalf("step %d: law: an object keeps the executable bit; %s/%s: %v, %v", step, key, rel, info, err)
				}
			}
		}
		if _, ok := stored[key]; !ok {
			stored[key] = snapshotObject(t, dir)
			modelOf[key] = m
		}
		for k, want := range stored {
			got := snapshotObject(t, filepath.Join(p.ObjectsDir(), filepath.FromSlash(k)))
			if !reflect.DeepEqual(got.files, want.files) || !reflect.DeepEqual(got.modes, want.modes) || !reflect.DeepEqual(got.times, want.times) {
				t.Fatalf("step %d: law: a stored object is never modified in place; %s changed", step, k)
			}
		}
		if left := stagingLeftovers(t, p); len(left) != 0 {
			t.Fatalf("step %d: staging/ still holds %v", step, left)
		}
	}
	if len(stored) < 3 {
		t.Fatalf("the history stored only %d objects; it does not exercise the store", len(stored))
	}
}
