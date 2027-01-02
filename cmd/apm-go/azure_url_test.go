package main

import (
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestAzureDevOpsURLMarketplaceEntry(t *testing.T) {
	for _, remote := range []string{"https://dev.azure.com/acme/proj/_git/in", "https://acme.visualstudio.com:8443/proj/_git/in", "git@ssh.dev.azure.com:v3/acme/proj/in"} {
		ref, err := manifest.ParseDepString(remote + "/sub#main")
		if err != nil {
			t.Fatal(err)
		}
		entry := newPackageFor(ref.ToCanonical("github.com"), ref, true).entry(nil)
		parsed, err := manifest.ParseDepDict(entry, 0)
		if err != nil || parsed.RepoURL != "acme/proj/in" || parsed.VirtualPath != "sub" || parsed.Reference != "main" || parsed.CloneURL("") != remote || parsed.ModuleDir() != "acme/proj/in/sub" {
			t.Fatalf("%s: %+v %v", remote, parsed, err)
		}
	}
}
