package lockfile

import (
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestHoldsDirectoryAlone(t *testing.T) {
	const a, b = "sha256:aa", "sha256:bb"
	for _, tc := range []struct {
		content, directory string
		want               bool
	}{{a, a, true}, {a, "", false}, {b, a, false}, {"", "", false}, {"", a, false}} {
		if got := (&LockedDep{ContentHash: tc.content, DirectoryHash: tc.directory}).HoldsDirectoryAlone(); got != tc.want {
			t.Errorf("content_hash %q and directory_hash %q: %v", tc.content, tc.directory, got)
		}
	}
}

func TestDirectoryHash_IsWrittenOnceAndCompared(t *testing.T) {
	const lock = "lockfile_version: '2'\ndependencies:\n- repo_url: acme/lib\n  virtual_path: sub\n  is_virtual: true\n  source: registry\n  content_hash: sha256:aa\n  directory_hash: sha256:aa\n"
	node, err := yamlcore.SafeLoad([]byte(lock))
	if err != nil {
		t.Fatal(err)
	}
	with, err := ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	out, err := WriteLockfile(with, node)
	if err != nil || strings.Count(string(out), "directory_hash: sha256:aa") != 1 {
		t.Errorf("%v\n%s", err, out)
	}
	without, err := ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	without.Dependencies[0].DirectoryHash = ""
	if IsSemanticEqual(with, without) {
		t.Error("a lock with the hash and one without it count as the same")
	}
	if out, err := WriteLockfile(without, node); err != nil || strings.Contains(string(out), "directory_hash") {
		t.Errorf("%v\n%s", err, out)
	}
}
