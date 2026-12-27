package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"go.yaml.in/yaml/v4"
)

func mcpServerWith(t *testing.T, kind, field string) *manifest.MCPDependency {
	t.Helper()
	text := "{name: s, registry: false, transport: stdio, command: c, extra: " + field + "}"
	if kind == "remote" {
		text = "{name: s, registry: false, transport: http, url: 'https://a.example/mcp', extra: " + field + "}"
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	dep, err := manifest.ParseMCPEntry(doc.Content[0])
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return dep
}

func TestMCPFields_WrittenWhenTheToolReadsTheValue(t *testing.T) {
	data, err := os.ReadFile("testdata/mcp_field_values.tsv")
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for line := range strings.Lines(string(data)) {
		row := strings.Split(strings.TrimSpace(line), "\t")
		target, kind, field, verdict := row[0], row[1], row[2], row[3]
		dep := mcpServerWith(t, kind, field)
		if len(dep.Fields) != 1 {
			t.Fatalf("%s: %d fields", field, len(dep.Fields))
		}
		adapter, _, _ := mcpWriterFor(target)
		entries, diags := adapter.mcpEntries([]Primitive{mcpPrim("s", dep)})
		_, written := entries["s"][dep.Fields[0].Name]
		if want := verdict == "read"; written != want || (len(diags) == 0) != want {
			t.Errorf("%s %s %s: written %v, want %v; %q", target, kind, field, written, want, diags)
		}
		rows++
	}
	if rows < 300 {
		t.Errorf("%d rows", rows)
	}
}

func TestDeployMCPServers_TheSecondRunChangesNoServer(t *testing.T) {
	data, err := os.ReadFile("testdata/mcp_field_values.tsv")
	if err != nil {
		t.Fatal(err)
	}
	prims := map[string][]Primitive{}
	for line := range strings.Lines(string(data)) {
		row := strings.Split(strings.TrimSpace(line), "\t")
		dep := mcpServerWith(t, row[1], row[2])
		dep.Name = fmt.Sprintf("s%d", len(prims[row[0]]))
		prims[row[0]] = append(prims[row[0]], mcpPrim("s", dep))
	}
	for target, servers := range prims {
		dir := t.TempDir()
		for run := range 2 {
			_, written, changed, _, err := DeployMCPServers(dir, target, servers, nil, nil, false)
			want := []int{len(written), 0}[run]
			if err != nil || len(written) == 0 || len(changed) != want {
				t.Errorf("%s, run %d: %d servers written, changed %v, want %d; %v", target, run+1, len(written), changed, want, err)
			}
		}
	}
}

func TestMCPFields_AReservedNameIsNotWritten(t *testing.T) {
	const reserved = "{type: sse, command: other, args: [other], env: {K: other}, url: 'https://other.example', headers: {K: other}, enabled: false, id: other, environment: {K: other}, serverUrl: 'https://other.example'," +
		" httpUrl: 'https://other.example', http_headers: {K: other}, env_http_headers: {K: other}, bearer_token_env_var: other}"
	for _, target := range MCPTargets() {
		for kind, server := range map[string]string{
			"stdio":  "transport: stdio, command: c, args: [a], env: {K: v}",
			"remote": "transport: http, url: 'https://a.example/mcp', headers: {K: v, Authorization: 'Bearer ${T}'}",
		} {
			t.Run(target+"/"+kind, func(t *testing.T) {
				t.Setenv("T", "token")
				write := func(extra string) string {
					t.Helper()
					var doc yaml.Node
					if err := yaml.Unmarshal([]byte("{name: s, registry: false, "+server+extra+"}"), &doc); err != nil {
						t.Fatal(err)
					}
					dep, err := manifest.ParseMCPEntry(doc.Content[0])
					if err != nil {
						t.Fatal(err)
					}
					dir := t.TempDir()
					files, _, _, _, err := DeployMCPServers(dir, target, []Primitive{mcpPrim("s", dep)}, nil, nil, false)
					if err != nil || len(files) != 1 {
						t.Fatalf("%v, %v", files, err)
					}
					data, err := os.ReadFile(filepath.Join(dir, files[0]))
					if err != nil {
						t.Fatal(err)
					}
					return string(data)
				}
				if got, want := write(", extra: "+reserved), write(""); got != want {
					t.Errorf("got\n%s\nwant\n%s", got, want)
				}
			})
		}
	}
}

func TestMCPFields_RefusalNamesNoValue(t *testing.T) {
	const secret = "s3cr3t"
	for target, cases := range map[string]map[string]string{
		"claude": {
			"{timeout: 0}": "timeout (a whole number from 1 to 9007199254740991)",
			"{oauth: {authServerMetadataUrl: 'http://s3cr3t.example'}}": "oauth (authServerMetadataUrl: an https:// URL)",
			"{oauth: {clientId: [s3cr3t]}}":                             "oauth (clientId: a string, not a list)",
		},
		"codex": {
			"{enabled_tools: [s3cr3t, 1]}":       "enabled_tools (item 2: a string, not a number)",
			"{startup_readiness: s3cr3t}":        "startup_readiness (connection or catalog)",
			"{oauth: {client_secret: s3cr3t}}":   "oauth (client_secret: needs a client_id)",
			"{tool_timeout_sec: .inf}":           "tool_timeout_sec (a number of seconds from 0 to 18446744073709549568)",
			"{oauth: {z: 99999999999999999999}}": "oauth (TOML has no whole number of this size)",
		},
		"opencode": {`{oauth: "false"}`: "oauth (a mapping, not a string)"},
	} {
		adapter, _, _ := mcpWriterFor(target)
		for field, want := range cases {
			_, diags := adapter.mcpEntries([]Primitive{mcpPrim("s", mcpServerWith(t, "remote", field))})
			if len(diags) != 1 || !strings.HasSuffix(diags[0], ": "+want) || strings.Contains(diags[0], secret) {
				t.Errorf("%s %s: %q, want it to end with %q", target, field, diags, want)
			}
		}
	}
}
