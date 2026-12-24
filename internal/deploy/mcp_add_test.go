package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestAddMCPServers_LeavesAFileItCannotRead(t *testing.T) {
	bundle := []Primitive{{Name: "db", Type: TypeMCP, MCP: &manifest.MCPDependency{Name: "db", Transport: "stdio", Command: "one"}}}
	for target, f := range addMCPFiles {
		contents := map[string]string{
			"list of servers": `{"` + f.top + `": [{"name": "mine"}], "own": 1}`,
			"cut short":       `{"` + f.top + `": {"mine": {"command"`,
		}
		if target == "codex" {
			contents = map[string]string{
				"list of servers": "[[" + f.top + "]]\nname = \"mine\"\n",
				"cut short":       "[" + f.top + ".mine]\ncommand = \"x",
			}
		}
		for name, content := range contents {
			t.Run(target+"/"+name, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, filepath.FromSlash(f.path))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				for _, force := range []bool{false, true} {
					added, err := AddMCPServers(dir, target, bundle, force)
					if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") || added.File != "" {
						t.Errorf("force %v: added %+v, error %v", force, added, err)
					}
					if got, _ := os.ReadFile(path); string(got) != content {
						t.Errorf("force %v: the file is now\n%s", force, got)
					}
				}
			})
		}
	}
}
