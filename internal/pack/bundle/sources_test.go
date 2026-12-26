package bundle

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/rootfs"
)

func TestWriteStopsAtASourceThatIsGone(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, src string){
		"moved away": func(t *testing.T, src string) {
			if err := os.Rename(src, src+".bak"); err != nil {
				t.Fatal(err)
			}
		},
		"a directory now": func(t *testing.T, src string) {
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			mustWriteFile(t, filepath.Join(src, "x"), "x")
		},
	} {
		for _, source := range []string{".apm/agents/b.agent.md", "plugin.json"} {
			for _, archive := range []bool{false, true} {
				t.Run(name+"/"+source, func(t *testing.T) {
					root := t.TempDir()
					mustWriteFile(t, filepath.Join(root, "plugin.json"), `{"name": "demo"}`)
					for _, agent := range []string{"a", "b"} {
						mustWriteFile(t, filepath.Join(root, ".apm", "agents", agent+".agent.md"), "agent "+agent)
					}
					opts := baseOpts(t, root, filepath.Join(root, "build"))
					opts.Archive = archive
					if _, err := Produce(&bytes.Buffer{}, opts); err != nil {
						t.Fatal(err)
					}
					before := outputTree(t, filepath.Join(root, "build"))
					b, err := Prepare(&bytes.Buffer{}, opts)
					if err != nil {
						t.Fatal(err)
					}
					change(t, filepath.Join(root, filepath.FromSlash(source)))
					batch, err := rootfs.OpenBatch(root)
					if err != nil {
						t.Fatal(err)
					}
					defer batch.Close()
					_, err = b.Write(&bytes.Buffer{}, batch)
					if err == nil || !strings.Contains(err.Error(), filepath.Base(source)) {
						t.Errorf("err = %v, want one that names %s", err, source)
					}
					if err := batch.Undo(); err != nil {
						t.Fatal(err)
					}
					if after := outputTree(t, filepath.Join(root, "build")); !maps.Equal(after, before) {
						t.Errorf("output = %v, want the old one %v", after, before)
					}
				})
			}
		}
	}
}

func TestResultHoldsTheFilesThatWereWritten(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".apm", "agents", "a.agent.md"), "agent a")
	mustWriteFile(t, filepath.Join(root, "hooks.json"), `{"hooks": {}}`)
	mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers": {"s": {"command": "c"}}}`)
	opts := baseOpts(t, root, filepath.Join(root, "build"))
	result, err := Produce(&bytes.Buffer{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	written := outputTree(t, result.BundleDir)
	delete(written, lockName)
	if got, want := slices.Sorted(slices.Values(result.Files)), slices.Sorted(maps.Keys(written)); !slices.Equal(got, want) {
		t.Errorf("Files = %v, want what is on disk %v", got, want)
	}
}
