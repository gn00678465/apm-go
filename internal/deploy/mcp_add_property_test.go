package deploy

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	toml "github.com/pelletier/go-toml/v2"
)

const addMCPSeed = 20261223

var addMCPFiles = map[string]struct{ path, top string }{
	"claude":      {".mcp.json", "mcpServers"},
	"codex":       {".codex/config.toml", "mcp_servers"},
	"copilot":     {".github/mcp-config.json", "mcpServers"},
	"antigravity": {".agents/mcp_config.json", "mcpServers"},
	"opencode":    {"opencode.json", "mcp"},
}

func readAddedServers(t *testing.T, dir, target string) (map[string]any, []byte) {
	t.Helper()
	f := addMCPFiles[target]
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.path)))
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if target == "codex" {
		err = toml.Unmarshal(data, &doc)
	} else {
		err = json.Unmarshal(data, &doc)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	servers, _ := doc[f.top].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	return servers, data
}

func addMCPServer(rng *rand.Rand, name string) Primitive {
	pick := func(from ...string) string { return from[rng.Intn(len(from))] }
	dep := &manifest.MCPDependency{Name: name, Transport: "stdio", Command: pick("one", "two")}
	switch rng.Intn(6) {
	case 0:
		dep = &manifest.MCPDependency{Name: name, Transport: "http", URL: pick("https://a.example/mcp", "https://b.example/mcp"), Headers: map[string]string{"X": "1"}}
	case 1:
		dep = &manifest.MCPDependency{Name: name, Transport: "sse", URL: "https://a.example/sse"}
	case 2:
		dep.Args = &[]string{"${input:secret}"}
	case 3:
		dep.Args = &[]string{pick("a", "b")}
		dep.Env = map[string]string{"K": pick("v", "w")}
	}
	return Primitive{Name: name, Type: TypeMCP, MCP: dep}
}

func TestAddMCPServers_Property(t *testing.T) {
	for _, target := range slices.Sorted(maps.Keys(addMCPFiles)) {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(addMCPSeed))
			base := t.TempDir()
			seen := map[string]int{}
			for iter := range 40 {
				ctx := fmt.Sprintf("seed %d iter %d", addMCPSeed, iter)
				dir, alone := filepath.Join(base, fmt.Sprint(iter)), filepath.Join(base, fmt.Sprint(iter, "-alone"))
				for _, d := range []string{dir, alone} {
					if err := os.MkdirAll(d, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				var user, bundle []Primitive
				for _, name := range []string{"db", "x y", "io.example/demo", "own"} {
					if rng.Intn(3) > 0 {
						user = append(user, addMCPServer(rng, name))
					}
					if name != "own" && rng.Intn(4) > 0 {
						bundle = append(bundle, addMCPServer(rng, name))
					}
				}
				writer := Adapters[target].(MCPTarget)
				if _, _, _, err := writer.WriteMCP(user, dir); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := writer.WriteMCP(bundle, alone); err != nil {
					t.Fatal(err)
				}
				before, beforeBytes := readAddedServers(t, dir, target)
				bundled, _ := readAddedServers(t, alone, target)

				var kept []string
				want := maps.Clone(before)
				changes := false
				for _, p := range bundle {
					entry, usable := bundled[p.Name]
					current, exists := before[p.Name]
					switch {
					case !usable:
						seen["not usable"]++
					case !exists:
						want[p.Name] = entry
						changes = true
						seen["new"]++
					case reflect.DeepEqual(current, entry):
						seen["same"]++
					default:
						kept = append(kept, p.Name)
						seen["kept"]++
					}
				}
				added, err := AddMCPServers(dir, target, bundle, false)
				if err != nil {
					t.Fatalf("%s: %v", ctx, err)
				}
				after, afterBytes := readAddedServers(t, dir, target)
				if !slices.Equal(added.Kept, kept) || !reflect.DeepEqual(after, want) {
					t.Fatalf("%s: kept %q, want %q\nservers %v\nwant    %v", ctx, added.Kept, kept, after, want)
				}
				if !changes && string(afterBytes) != string(beforeBytes) {
					t.Fatalf("%s: the file was written again:\n%s\n---\n%s", ctx, beforeBytes, afterBytes)
				}

				maps.Copy(want, bundled)
				for range 2 {
					added, err = AddMCPServers(dir, target, bundle, true)
					if err != nil {
						t.Fatalf("%s: --force: %v", ctx, err)
					}
					after, _ = readAddedServers(t, dir, target)
					if len(added.Kept) > 0 || !reflect.DeepEqual(after, want) {
						t.Fatalf("%s: --force kept %q\nservers %v\nwant    %v", ctx, added.Kept, after, want)
					}
				}
			}
			for _, kind := range []string{"not usable", "new", "same", "kept"} {
				if seen[kind] == 0 && (kind != "not usable" || target != "copilot") {
					t.Errorf("no case of %q", kind)
				}
			}
		})
	}
}
