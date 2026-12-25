package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
)

func TestBundleOwner_UninstallKeepsABundleFileAPackageAlsoRecords(t *testing.T) {
	const agent = ".claude/agents/rb.md"
	proj := sharedLocalProject(t, false)
	withSharedAgent(t, proj)
	if err := os.Remove(filepath.Join(proj, "b", "dep", ".apm", "agents", "rb.agent.md")); err != nil {
		t.Fatal(err)
	}
	const bundled = "BUNDLE\n"
	writeCompileFile(t, proj, agent, bundled)
	hash := lockfile.HashBytes([]byte(bundled))
	lock, err := os.ReadFile(filepath.Join(proj, "apm.lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, proj, "apm.lock.yaml", string(lock)+`local_deployed_files:
- `+agent+`
local_deployed_file_hashes:
  `+agent+`: `+hash+`
deployments:
- kind: project-relative
  target: claude
  value: `+agent+`
  runtime: null
  scope: project
  owners:
  - _local/dep
  - .
  - local-bundle
  active_owner: local-bundle
  content_hash: `+hash+`
`)
	mustRunCLI(t, "uninstall", "./a/dep")

	if got, err := os.ReadFile(filepath.Join(proj, filepath.FromSlash(agent))); err != nil || string(got) != bundled {
		t.Errorf("%s = %q, %v", agent, got, err)
	}
	data, err := os.ReadFile(filepath.Join(proj, "apm.lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	lf, err := lockfile.ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	if !lf.LocalBundleFiles[agent] || !slices.Contains(lf.LocalDeployedFiles, agent) || lf.LocalDeployedHashes[agent] != hash {
		t.Errorf("the lock no longer gives %s to the bundle:\n%s", agent, data)
	}
	mustRunCLI(t, "install", "--frozen")
}
