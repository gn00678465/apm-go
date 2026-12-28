package lockfile

import (
	"cmp"
	"os"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

// IsCIEnvironment checks if CI env var is truthy per req-lk-018.
func IsCIEnvironment() bool {
	val, ok := os.LookupEnv("CI")
	if !ok {
		return false
	}
	return IsTruthyCI(val)
}

func InstallNote(command string) string {
	var note string
	if IsCIEnvironment() {
		note = " Run '" + command + "' where the environment variable CI is not set: with CI set, it is a frozen install, which does not do this."
	}
	if refusesHTTPRegistry() {
		note += " Set the environment variable MCP_REGISTRY_ALLOW_HTTP to 1 first: '" + command + "' asks an MCP registry whose URL is http://, which it refuses otherwise."
	}
	return note
}

func refusesHTTPRegistry() bool {
	if os.Getenv("MCP_REGISTRY_ALLOW_HTTP") != "" {
		return false
	}
	data, err := os.ReadFile("apm.yml")
	if err != nil {
		return false
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return false
	}
	m, _, err := manifest.ParseManifestQuietly(node)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(slices.Concat(m.MCPServers, m.MCPDevServers), func(server *manifest.MCPDependency) bool {
		if server.Registry == false {
			return false
		}
		registry, _ := server.Registry.(string)
		scheme, _, _ := strings.Cut(strings.TrimSpace(cmp.Or(registry, os.Getenv("MCP_REGISTRY_URL"))), "://")
		return strings.EqualFold(scheme, "http")
	})
}

func EndWithInstallNote(text, command string) string {
	if note := InstallNote(command); note != "" {
		return text + "." + note
	}
	return text
}

// IsTruthyCI returns true if the CI env var value is truthy.
// Truthy = present AND NOT any of: "", "0", "false" (case-insensitive).
func IsTruthyCI(val string) bool {
	if val == "" || val == "0" || strings.EqualFold(val, "false") {
		return false
	}
	return true
}
