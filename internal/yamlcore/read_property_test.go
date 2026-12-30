package yamlcore

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestEditRejectsInvalidBytesWithoutChangingReadOnlyInput(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	path := filepath.Join(t.TempDir(), "apm.yml")
	for range 100 {
		data := []byte("\ufeffname: 中文\n# comment\n")
		at := rng.Intn(len(data) + 1)
		for _, bad := range [][]byte{nil, {0xff}, {0xfe}, {0xc0, 0xaf}, {0}} {
			input := bytes.Join([][]byte{data[:at], data[at:]}, bad)
			if err := os.WriteFile(path, input, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFile(path, true)
			if (err != nil) != (bad != nil) || err == nil && !bytes.Equal(got, input) {
				t.Fatalf("edit %q: got %q, %v", input, got, err)
			}
			if got, err := ReadFile(path, false); err != nil || !bytes.Equal(got, input) {
				t.Fatalf("read %q: got %q, %v", input, got, err)
			}
		}
	}
}
