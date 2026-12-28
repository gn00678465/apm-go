package bundle

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProduceNeverReplacesContentItDidNotWriteProperty(t *testing.T) {
	desktop := []string{".DS_Store", "agents/.DS_Store", "Thumbs.db", "agents/desktop.ini"}
	rng := rand.New(rand.NewPCG(100, 26))
	stopped, replaced := 0, 0
	for i := range 90 {
		root := t.TempDir()
		for _, name := range []string{"a", "b", "c"} {
			mustWriteFile(t, filepath.Join(root, ".apm", "agents", name+".md"), "agent "+name)
		}
		opts := baseOpts(t, root, filepath.Join(root, "build"))
		opts.Archive = i%2 == 1
		dirOpts := opts
		dirOpts.Archive = false
		if _, err := Produce(&bytes.Buffer{}, dirOpts); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "build", "demo-1.0.0")
		written := outputTree(t, dir)
		names := slices.Sorted(maps.Keys(written))

		for range rng.IntN(4) {
			name := names[rng.IntN(len(names))]
			switch rng.IntN(5) {
			case 0:
				mustWriteFile(t, filepath.Join(dir, "agents", fmt.Sprintf("mine-%d.md", rng.IntN(3))), "mine")
			case 1:
				if name != lockName {
					mustWriteFile(t, filepath.Join(dir, name), "edited")
				}
			case 2:
				if name != lockName {
					if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
						t.Fatal(err)
					}
				}
			case 3:
				mustWriteFile(t, filepath.Join(dir, name), written[name])
			case 4:
				mustWriteFile(t, filepath.Join(dir, desktop[rng.IntN(len(desktop))]), "junk")
			}
		}

		before := outputTree(t, filepath.Join(root, "build"))
		mine := false
		for name, content := range outputTree(t, dir) {
			if slices.Contains(desktop, name) {
				continue
			}
			if original, known := written[name]; !known || original != content {
				mine = true
			}
		}
		_, err := Produce(&bytes.Buffer{}, opts)
		after := outputTree(t, filepath.Join(root, "build"))
		if mine {
			stopped++
			if err == nil || !maps.Equal(after, before) {
				t.Fatalf("case %d: err = %v, want a stop that changes nothing\nbefore %v\nafter  %v", i, err, before, after)
			}
			continue
		}
		replaced++
		if err != nil {
			t.Fatalf("case %d: %v, want pack to replace its own bundle\n%v", i, err, before)
		}
	}
	if stopped == 0 || replaced == 0 {
		t.Fatalf("stopped %d, replaced %d: both outcomes must occur", stopped, replaced)
	}
}

func TestArchiveWithBytesPutIntoItIsNotOneItWroteProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(27, 12))
	for _, format := range []string{"zip", "tar.gz"} {
		root := t.TempDir()
		for _, name := range []string{"a", "b"} {
			mustWriteFile(t, filepath.Join(root, ".apm", "agents", name+".md"), "agent "+name)
		}
		opts := baseOpts(t, root, filepath.Join(root, "build"))
		opts.Archive, opts.ArchiveFormat = true, format
		b, err := Prepare(&bytes.Buffer{}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Produce(&bytes.Buffer{}, opts); err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(root, "build", "demo-1.0.0."+format)
		written, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		if occupied, err := b.Occupied(); err != nil || len(occupied) != 0 {
			t.Fatalf("%s: %v, %v, want pack to know its own archive", format, occupied, err)
		}
		for range 400 {
			at, extra := rng.IntN(len(written)+1), make([]byte, 1+rng.IntN(8))
			for i := range extra {
				extra[i] = byte(rng.Uint32())
			}
			mustWriteFile(t, archive, string(slices.Concat(written[:at], extra, written[at:])))
			if occupied, err := b.Occupied(); err != nil || len(occupied) != 1 {
				t.Fatalf("%s with %x at %d of %d: %v, %v, want it named", format, extra, at, len(written), occupied, err)
			}
		}
	}
}
