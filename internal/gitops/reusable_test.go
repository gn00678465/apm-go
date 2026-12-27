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
	for _, ref := range []*manifest.DependencyReference{
		{RepoURL: "o/r", VirtualPath: "skills/s", VirtualType: "subdirectory"},
		{RepoURL: "o/r", VirtualPath: ".github/prompts/a.prompt.md", VirtualType: "file"},
	} {
		t.Run(ref.VirtualType, func(t *testing.T) { checkContentHashReuse(t, ref) })
	}
}

func checkContentHashReuse(t *testing.T, ref *manifest.DependencyReference) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: s\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := lockfile.ComputePackageHash(dir)
	if err != nil {
		t.Fatal(err)
	}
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

func TestReusable_PathWithoutVirtualTypeIsJudgedAsACheckout(t *testing.T) {
	dir := t.TempDir()
	head := initRepoWithTag(t, dir, "v1", "")
	ref := &manifest.DependencyReference{RepoURL: "o/r", VirtualPath: "a.prompt.md"}
	if !Reusable(dir, ref, "", Pin{Commit: head}) {
		t.Error("a clean checkout at the locked commit is not reused")
	}
}

func TestLoadPackage_VirtualFileTakesOnlyThatFile(t *testing.T) {
	_, remoteDir := chdirToFakeRemote(t)
	files := map[string]string{
		"apm.yml":        "name: remote\nversion: 2.0.0\n",
		"other.agent.md": "other\n",
		"x.prompt.md":    "---\ndescription: Say hi\n---\nHi.\n",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(remoteDir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	head := initRepoWithTag(t, remoteDir, "v1", "")
	branch := gitCmd(t, remoteDir, "rev-parse", "--abbrev-ref", "HEAD")
	ref := &manifest.DependencyReference{RepoURL: "remote", VirtualPath: "x.prompt.md", VirtualType: "file"}
	r := &RealPackageLoader{ModulesDir: t.TempDir()}
	m, err := r.LoadPackage(ref, "")
	if err != nil {
		t.Fatalf("LoadPackage: %v", err)
	}
	if m.Name != "remote-x" || m.Version != "1.0.0" {
		t.Errorf("manifest = %s %s, want remote-x 1.0.0", m.Name, m.Version)
	}
	dir := filepath.Join(r.ModulesDir, filepath.FromSlash(ref.ModuleDir()))
	var got []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	if want := []string{".apm/prompts/x.prompt.md", "apm.yml"}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("package directory holds %q, want %q", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".apm", "prompts", "x.prompt.md")); string(b) != files["x.prompt.md"] {
		t.Errorf("x.prompt.md = %q, want the source", b)
	}
	if c := r.SubdirCommit(ref.ModuleDir()); c != head {
		t.Errorf("recorded commit = %q, want %q", c, head)
	}
	if b := r.VirtualBranch(ref.ModuleDir()); b != branch {
		t.Errorf("recorded branch = %q, want %q", b, branch)
	}
}

func TestReusable_LockedPinJudgesTheCommitAndNotTheRefName(t *testing.T) {
	dir := t.TempDir()
	first := initRepoWithTag(t, dir, "v1", "")
	gitCmd(t, dir, "commit", "--allow-empty", "-m", "second")
	second := gitCmd(t, dir, "rev-parse", "HEAD")
	ref := &manifest.DependencyReference{RepoURL: "o/r"}
	for _, name := range []string{"main", "v1", first[:8], ""} {
		if !Reusable(dir, ref, name, Pin{Commit: second, Locked: true}) {
			t.Errorf("%q: a clean checkout at the locked commit is not reused", name)
		}
		if Reusable(dir, ref, name, Pin{Commit: first, Locked: true}) {
			t.Errorf("%q: a checkout at another commit is reused", name)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "edited"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if Reusable(dir, ref, "main", Pin{Commit: second, Locked: true}) {
		t.Error("an edited checkout is reused")
	}
}
