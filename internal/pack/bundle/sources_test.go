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

func TestAFailedBuildLeavesNothingAndGivesOnlyItsCause(t *testing.T) {
	gone := func(source string) func(t *testing.T, root string, b *Bundle) {
		return func(t *testing.T, root string, b *Bundle) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(source))); err != nil {
				t.Fatal(err)
			}
		}
	}
	blocked := func(name string) func(t *testing.T, root string, b *Bundle) {
		return func(t *testing.T, root string, b *Bundle) {
			b.fileMap.entries[name+"/x"] = fileEntry{Source: filepath.Join(root, "apm.yml")}
		}
	}
	for name, c := range map[string]struct {
		breaks func(t *testing.T, root string, b *Bundle)
		names  string
		format string
	}{
		"the first source is gone":  {breaks: gone(".apm/agents/a.agent.md"), names: "a.agent.md"},
		"a middle source is gone":   {breaks: gone(".apm/agents/b.agent.md"), names: "b.agent.md"},
		"the last source is gone":   {breaks: gone(".apm/agents/c.agent.md"), names: "c.agent.md"},
		"plugin.json is gone":       {breaks: gone("plugin.json"), names: "plugin.json"},
		"a file cannot be written":  {breaks: blocked("agents/a.agent.md"), names: "a.agent.md"},
		"hooks.json is blocked":     {breaks: blocked("hooks.json"), names: "hooks.json"},
		".mcp.json is blocked":      {breaks: blocked(".mcp.json"), names: ".mcp.json"},
		"plugin.json is blocked":    {breaks: blocked("plugin.json"), names: "plugin.json"},
		"apm.lock.yaml is blocked":  {breaks: blocked(lockName), names: lockName},
		"the archive has no writer": {breaks: func(*testing.T, string, *Bundle) {}, names: "rar", format: "rar"},
		"the first name is refused": {breaks: func(t *testing.T, root string, b *Bundle) {
			b.fileMap.entries["../x"] = fileEntry{Source: filepath.Join(root, "apm.yml")}
		}, names: "x"},
		"plugin.json is gone and there is no other source": {breaks: func(t *testing.T, root string, b *Bundle) {
			b.fileMap = NewFileMap()
			gone("plugin.json")(t, root, b)
		}, names: "plugin.json"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for rel, content := range map[string]string{
				"apm.yml":                "name: demo",
				"plugin.json":            `{"name": "demo"}`,
				"hooks.json":             `{"hooks": {}}`,
				".mcp.json":              `{"mcpServers": {"s": {"command": "c"}}}`,
				".apm/agents/a.agent.md": "a",
				".apm/agents/b.agent.md": "b",
				".apm/agents/c.agent.md": "c",
				"build/other.txt":        "of the user",
			} {
				mustWriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), content)
			}
			opts := baseOpts(t, root, filepath.Join(root, "build"))
			opts.Archive, opts.ArchiveFormat = true, c.format
			b, err := Prepare(&bytes.Buffer{}, opts)
			if err != nil {
				t.Fatal(err)
			}
			c.breaks(t, root, b)
			batch, err := rootfs.OpenBatch(root)
			if err != nil {
				t.Fatal(err)
			}
			defer batch.Close()
			if _, err := b.Write(&bytes.Buffer{}, batch); err == nil || !strings.Contains(err.Error(), c.names) {
				t.Errorf("err = %v, want one that names %s", err, c.names)
			}
			if err := batch.Undo(); err != nil {
				t.Errorf("Undo adds to the cause: %v", err)
			}
			left, err := os.ReadDir(filepath.Join(root, "build"))
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 1 || left[0].Name() != "other.txt" {
				t.Errorf("the output directory holds %v, want only other.txt", left)
			}
		})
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
