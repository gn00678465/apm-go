package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPackedMarketplaceInstallsWhatItsAuthorDeclared(t *testing.T) {
	root := remotesOn(t, "https://github.com/")
	remoteRepo(t, root+"/a", "acme/demo", "right")
	sha := gitCmd(t, filepath.Join(root, "a", "acme", "demo.git"), "rev-parse", "v1.0.0")
	for _, tt := range []struct{ style, more, text string }{
		{"url", "", "right"},
		{"url", "      subdir: plugins/x.y\n", "right sub"},
		{"github", "", "right"},
		{"github", "      subdir: plugins/x.y\n", "right sub"},
	} {
		t.Run(tt.style+strings.TrimSpace(tt.more), func(t *testing.T) {
			author := chdirTemp(t)
			writeTestFile(t, "apm.yml", "name: shop\nversion: 1.0.0\nmarketplace:\n  owner: {name: o}\n  outputs: [claude]\n  packages:\n    - name: demo\n      description: d\n      source: acme/demo\n      ref: "+sha+"\n"+tt.more)
			wantRun(t, 0, "pack", "--claude-source-style", tt.style)
			wantRun(t, 0, "marketplace", "add", author, "--name", "shop")

			chdirTemp(t)
			writeDeclaring(t, "", "")
			wantRun(t, 0, "install", "demo@shop")
			wantDemoText(t, tt.text)
			if row := readLock(t).Dependencies[0]; row.ResolvedCommit != sha || row.RepoURL != "acme/demo" {
				t.Errorf("the lock records %s at %s, want acme/demo at %s", row.RepoURL, row.ResolvedCommit, sha)
			}
			wantRun(t, 0, "marketplace", "remove", "shop", "--yes")
		})
	}
}
