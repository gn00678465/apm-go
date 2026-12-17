package rootfs

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestRelContainmentProperty(t *testing.T) {
	dir := t.TempDir()
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()

	rng := rand.New(rand.NewPCG(4, 40))
	for i := 0; i < 300; i++ {
		depth := 1 + rng.IntN(4)
		parts := make([]string, 0, depth)
		for j := 0; j < depth; j++ {
			parts = append(parts, string([]byte{byte('a' + rng.IntN(26)), byte('a' + rng.IntN(26))}))
		}
		p := filepath.Join(parts...)
		got, err := rw.Rel(filepath.Join(dir, p))
		if err != nil || got != p {
			t.Fatalf("case %d: Rel(%q) = (%q, %v), want (%q, nil)", i, filepath.Join(dir, p), got, err, p)
		}
		escaped := filepath.Join(dir, "..", p)
		if _, err := rw.Rel(escaped); err == nil {
			t.Fatalf("case %d: Rel(%q) accepted escaped path outside root", i, escaped)
		}
	}
}

func TestRelRefusesExactParentProperty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "root")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rw, err := OpenRootWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	for _, p := range []string{filepath.Dir(dir), filepath.Join(dir, ".."), filepath.Join(dir, "x", "..", "..")} {
		if _, err := rw.Rel(p); err == nil {
			t.Errorf("Rel(%q) accepted the root's parent directory", p)
		}
	}
}
