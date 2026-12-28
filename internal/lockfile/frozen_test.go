package lockfile

import (
	"os"
	"strings"
	"testing"
)

func TestIsTruthyCI(t *testing.T) {
	tests := []struct {
		val  string
		want bool
	}{
		{"true", true},
		{"TRUE", true},
		{"True", true},
		{"1", true},
		{"yes", true},
		{"anything", true},
		{"", false},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{"False", false},
	}
	for _, tt := range tests {
		t.Run(tt.val, func(t *testing.T) {
			if got := IsTruthyCI(tt.val); got != tt.want {
				t.Errorf("IsTruthyCI(%q) = %v, want %v", tt.val, got, tt.want)
			}
		})
	}
}

func TestInstallNote_NamesTheHTTPSettingOnlyWhenItIsNeeded(t *testing.T) {
	const note = " Set the environment variable MCP_REGISTRY_ALLOW_HTTP to 1 first: 'apm-go install' asks an MCP registry whose URL is http://, which it refuses otherwise."
	server := func(registry string) string {
		return "name: p\nversion: 1.0.0\ndependencies:\n  mcp:\n    - {name: acme/server, registry: " + registry + "}\n"
	}
	const noField = "name: p\nversion: 1.0.0\ndevDependencies:\n  mcp:\n    - acme/server\n"
	for _, c := range []struct {
		name, manifest, allow, url string
		want                       bool
	}{
		{"http", server("'http://a.example'"), "", "", true},
		{"HTTP", server("'HTTP://a.example'"), "", "", true},
		{"HtTp and spaces", server("' HtTp://a.example/ '"), "", "", true},
		{"a password and a query", server("'http://user:secret@a.example/?token=secret'"), "", "", true},
		{"https", server("'https://a.example'"), "", "", false},
		{"https over MCP_REGISTRY_URL", server("'https://a.example'"), "", "http://b.example", false},
		{"allowed", server("'http://a.example'"), "1", "", false},
		{"a server of apm.yml", strings.Replace(server("false"), "}", ", transport: stdio, command: run}", 1), "", "http://b.example", false},
		{"MCP_REGISTRY_URL is http", noField, "", "http://b.example", true},
		{"MCP_REGISTRY_URL is https", noField, "", "https://b.example", false},
		{"the default registry", noField, "", "", false},
		{"both kinds", server("'https://a.example'") + "    - {name: acme/other, registry: 'http://a.example'}\n", "", "", true},
		{"no server", "name: p\nversion: 1.0.0\n", "", "http://b.example", false},
		{"apm.yml that is no YAML", "a: [", "", "http://b.example", false},
		{"no apm.yml", "", "", "http://b.example", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("CI", "")
			t.Setenv("MCP_REGISTRY_ALLOW_HTTP", c.allow)
			t.Setenv("MCP_REGISTRY_URL", c.url)
			if c.manifest != "" {
				if err := os.WriteFile("apm.yml", []byte(c.manifest), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := ""
			if c.want {
				want = note
			}
			if got := InstallNote("apm-go install"); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}
