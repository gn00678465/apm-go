package gitops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func TestReusable_CheckoutWithNoRefNeedsTheLockedCommit(t *testing.T) {
	dir := t.TempDir()
	head := initRepoWithTag(t, dir, "v1", "")
	for _, ref := range []*manifest.DependencyReference{
		{RepoURL: "o/r"},
		{RepoURL: "o/r", VirtualPath: "a.prompt.md", VirtualType: "file"},
	} {
		if !Reusable(dir, ref, "", Pin{Commit: head}) {
			t.Errorf("%+v: a clean checkout at the locked commit is not reused", ref)
		}
		if Reusable(dir, ref, "", Pin{Commit: "0000000000000000000000000000000000000000"}) {
			t.Errorf("%+v: a checkout at another commit is reused", ref)
		}
		if Reusable(dir, ref, "", Pin{}) {
			t.Errorf("%+v: a checkout with no ref and no locked commit is reused", ref)
		}
		if Reusable(dir, ref, "", Pin{Commit: head, Refetch: true}) || Reusable(dir, ref, "v1", Pin{Refetch: true}) {
			t.Errorf("%+v: a checkout the install fetches again is reused", ref)
		}
	}
}

func TestReusable_SubdirectoryCopyNeedsTheLockedContentHash(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: s\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := lockfile.ComputePackageHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	ref := &manifest.DependencyReference{RepoURL: "o/r", VirtualPath: "skills/s", VirtualType: "subdirectory"}
	commit := "1111111111111111111111111111111111111111"
	if !Reusable(dir, ref, "", Pin{Commit: commit, ContentHash: hash}) {
		t.Error("a copy that hashes to the lock's content_hash is not reused")
	}
	if Reusable(dir, ref, "", Pin{ContentHash: hash}) {
		t.Error("a copy is reused with no locked commit")
	}
	if Reusable(dir, ref, "", Pin{Commit: commit}) {
		t.Error("a copy is reused with no locked content_hash")
	}
	if Reusable(dir, ref, "", Pin{Commit: commit, ContentHash: "sha256:00"}) {
		t.Error("a copy with other content is reused")
	}
	if Reusable(filepath.Join(dir, "missing"), ref, "", Pin{Commit: commit, ContentHash: hash}) {
		t.Error("a missing copy is reused")
	}
	if Reusable(dir, ref, "", Pin{Commit: commit, ContentHash: hash, Refetch: true}) {
		t.Error("a copy the install fetches again is reused")
	}
}
