package gitops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/manifest"
)

func pinnedSubdir(remote, dir, ref, commit string) *manifest.DependencyReference {
	return &manifest.DependencyReference{RepoURL: filepath.ToSlash(remote), Source: "git", Reference: ref, PinnedCommit: commit, VirtualPath: dir, VirtualType: "subdirectory", Alias: "pkg"}
}

func TestLoadPackage_PinnedCommitWinsOverWhatTheRefHasNow(t *testing.T) {
	remote := t.TempDir()
	c1, c2 := commitRefRemote(t, remote)
	for _, tc := range []struct{ name, ref, commit, want string }{
		{"no ref, moved", "", c1, "v1"}, {"no ref, not moved", "", c2, "v2"}, {"branch, moved", "main", c1, "v1"}, {"commit", c1, c1, "v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &RealPackageLoader{ModulesDir: filepath.Join(t.TempDir(), "apm_modules")}
			if _, err := r.LoadPackage(pinnedSubdir(remote, "pkg", tc.ref, tc.commit), tc.ref); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(r.ModulesDir, "pkg", "file.txt")); err != nil || string(got) != tc.want {
				t.Errorf("content = %q, %v, want %q", got, err, tc.want)
			}
			if got := r.SubdirCommit("pkg"); got != tc.commit {
				t.Errorf("recorded commit = %s, want %s", got, tc.commit)
			}
		})
	}
}

func TestLoadPackage_PinnedSubdirectoryThatIsASymlinkOutOfTheRepository(t *testing.T) {
	remote := t.TempDir()
	commitRefRemote(t, remote)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(remote, "link")); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	gitCmd(t, remote, "-c", "core.symlinks=true", "add", ".")
	gitCmd(t, remote, "commit", "-m", "link")
	commit := gitCmd(t, remote, "rev-parse", "HEAD")
	for _, dir := range []string{"link", "link/sub"} {
		r := &RealPackageLoader{ModulesDir: filepath.Join(t.TempDir(), "apm_modules")}
		_, err := r.LoadPackage(pinnedSubdir(remote, dir, commit, commit), commit)
		var link *archive.SymlinkError
		if err == nil || !errors.As(err, &link) && !strings.Contains(err.Error(), "not found in cloned repository") {
			t.Errorf("%s: %v", dir, err)
		}
		if _, err := os.Lstat(r.ModulesDir); !os.IsNotExist(err) {
			t.Errorf("%s: %s was made", dir, r.ModulesDir)
		}
	}
}
