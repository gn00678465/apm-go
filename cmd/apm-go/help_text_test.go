package main

import (
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/mcpregistry"
)

func TestInstallHelp_RegistryFlagNamesItsDefault(t *testing.T) {
	usage := installCmd().Flags().Lookup("registry").Usage
	if want := "default: $MCP_REGISTRY_URL, then " + mcpregistry.DefaultBaseURL; !strings.Contains(usage, want) {
		t.Errorf("--registry help = %q, want it to hold %q", usage, want)
	}
}
