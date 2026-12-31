package gitops

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

// RealPackageLoader implements resolver.PackageLoader via git clone.
type RealPackageLoader struct {
	ModulesDir  string
	DefaultHost string
	Lock        *lockfile.Lockfile

	subdirCommits   map[string]string
	virtualBranches map[string]string
	pins            map[string]Pin
	latest          map[string]string
	place           func(dir string, write func(into string) error) error
}

func (r *RealPackageLoader) PlaceWith(place func(dir string, write func(into string) error) error) {
	r.place = place
}

func (r *RealPackageLoader) replaceDir(dir string, write func(into string) error) error {
	if r.place != nil {
		return r.place(dir, write)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove stale %s: %w", dir, err)
	}
	return write(dir)
}

type Pin struct {
	Commit      string
	ContentHash string
	Refetch     bool
	Head        string
	Latest      bool
	Locked      bool
	Checkout    string
	Take        func() error
}

func (r *RealPackageLoader) PinCheckout(dir string, pin Pin) {
	if r.pins == nil {
		r.pins = make(map[string]Pin)
	}
	r.pins[path.Clean(filepath.ToSlash(dir))] = pin
}

func Reusable(installDir string, ref *manifest.DependencyReference, resolvedRef string, pin Pin) bool {
	if pin.Refetch {
		return false
	}
	if isVirtualRef(ref) {
		if pin.Commit == "" || pin.ContentHash == "" {
			return false
		}
		hash, err := lockfile.ComputePackageHash(installDir)
		return err == nil && hash == pin.ContentHash
	}
	if resolvedRef == "" || pin.Locked {
		resolvedRef = pin.Commit
	}
	if !checkoutMatchesRef(installDir, resolvedRef) {
		return false
	}
	if pin.Head == "" {
		return true
	}
	head, err := ResolveCommit(installDir)
	return err == nil && head == pin.Head
}

func UnchangedClone(dir string, remotes []string) bool {
	for _, path := range []string{dir, filepath.Join(dir, ".git")} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return false
		}
	}
	read := func(args ...string) (string, bool) {
		cmd := gitCommand(args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	origin, ok := read("config", "--local", "--get-all", "remote.origin.url")
	if !ok || !slices.Contains(remotes, origin) {
		return false
	}
	fetched, err := os.ReadFile(filepath.Join(dir, ".git", "shallow"))
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	added, ok := read(append([]string{"rev-list", "-n", "1", "--all", "--not", "--remotes=origin"}, strings.Fields(string(fetched))...)...)
	if !ok || added != "" {
		return false
	}
	changed, ok := read("status", "--porcelain", "--ignored", "--untracked-files=all")
	if !ok || changed != "" {
		return false
	}
	files, ok := read("ls-files", "-v")
	return ok && !slices.ContainsFunc(strings.Split(files, "\n"), func(file string) bool {
		return file != "" && !strings.HasPrefix(file, "H ")
	})
}

func isVirtualRef(ref *manifest.DependencyReference) bool {
	return ref.VirtualPath != "" && (ref.VirtualType == "subdirectory" || ref.VirtualType == "file")
}

func (r *RealPackageLoader) SubdirCommit(dir string) string {
	return r.subdirCommits[path.Clean(filepath.ToSlash(dir))]
}

func (r *RealPackageLoader) VirtualBranch(dir string) string {
	return r.virtualBranches[path.Clean(filepath.ToSlash(dir))]
}

func (r *RealPackageLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	// A dependency carrying LocalSourcePath is materialized by COPYING the
	// local directory into apm_modules (mirrors Python's local-dependency
	// model: apm_modules/_local/<name>/), never git-cloned -- the source may
	// be a plain (non-git) directory, and its absolute path could never be a
	// valid clone DESTINATION under apm_modules. ref.RepoURL already holds the
	// sanitized, contained apm_modules key (set by cmd/apm-go's normalizeLocalDep).
	if ref.LocalSourcePath != "" {
		return r.materializeLocalCopy(ref)
	}
	if ref.IsLocal {
		return r.loadLocalPackage(ref.LocalPath)
	}

	installDir, err := r.installPath(ref)
	if err != nil {
		return nil, err
	}
	// Before the stale checkout is removed or a clone written: both follow a
	// symlinked parent out of ModulesDir.
	if err := archive.CheckPackageDir(r.ModulesDir, installDir, ref.Alias); err != nil {
		return nil, err
	}

	pin := r.pins[path.Clean(filepath.ToSlash(ref.ModuleDir()))]
	checkout := installDir
	if pin.Checkout != "" {
		checkout = pin.Checkout
	}
	if info, statErr := os.Stat(checkout); statErr == nil && info.IsDir() {
		reusable := Reusable(checkout, ref, resolvedRef, pin)
		if reusable && pin.Latest && !IsCommitRef(resolvedRef) {
			if reusable, err = r.atLatest(checkout, ref, resolvedRef); err != nil {
				return nil, err
			}
		}
		if reusable && pin.Take != nil {
			if err := pin.Take(); err != nil {
				return nil, err
			}
		}
		if reusable {
			if isVirtualRef(ref) {
				r.recordSubdirCommit(installDir, pin.Commit)
				return r.parseSubManifest(installDir)
			}
			return parseModuleManifest(installDir)
		}
	}

	want := cloneTarget{ref: resolvedRef}
	if pin.Locked {
		want.commit = pin.Commit
	}
	if ref.PinnedCommit != "" {
		want.commit = ref.PinnedCommit
	}
	m, err := r.fetch(ref, installDir, want)
	if err != nil && ref.SchemeUnknown {
		overSSH := *ref
		overSSH.Scheme = "ssh"
		m, sshErr := r.fetch(&overSSH, installDir, want)
		var missing *MissingCommitError
		if sshErr == nil || errors.As(sshErr, &missing) {
			return m, sshErr
		}
	}
	return m, err
}

func (r *RealPackageLoader) fetch(ref *manifest.DependencyReference, installDir string, want cloneTarget) (*manifest.Manifest, error) {
	cloneURL := r.resolveCloneURL(ref)
	if err := validateCloneURL(cloneURL); err != nil {
		return nil, err
	}

	insecureHTTP := ref.IsInsecure() && ref.HTTPApproved
	if ref.VirtualPath != "" && ref.VirtualType == "file" {
		return r.cloneAndExtractFile(cloneURL, installDir, want, ref, insecureHTTP)
	}
	if isVirtualRef(ref) {
		return r.cloneAndExtractSubdir(cloneURL, installDir, want, ref.RepoURL, ref.VirtualPath, insecureHTTP)
	}

	if err := r.replaceDir(installDir, func(into string) error {
		if err := r.cloneTo(cloneURL, into, want, ref.RepoURL, insecureHTTP); err != nil {
			return fmt.Errorf("clone %s: %w%s", SafeURL(cloneURL), err, nestedRepositoryHint(ref))
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return parseModuleManifest(installDir)
}

func nestedRepositoryHint(ref *manifest.DependencyReference) string {
	parts := strings.Split(ref.RepoURL, "/")
	if len(parts) < 3 || ref.ArtifactoryPrefix != "" || manifest.IsAzureDevOpsHost(ref.Host) {
		return ""
	}
	repository := *ref
	repository.RepoURL = strings.Join(parts[:2], "/")
	return fmt.Sprintf("\nif %s is a directory of a repository and not a repository, name both in apm.yml, for example 'git: %s' with 'path: %s'",
		ref.RepoURL, strings.TrimSuffix(SafeURL(repository.CloneURL("github.com")), ".git"), strings.Join(parts[2:], "/"))
}

// cloneAndExtractSubdir clones the full repo into a temp directory, then
// moves only the VirtualPath subdirectory into installDir. This mirrors the
// Oracle's download_subdirectory_package (github_downloader.py:1363):
// clone to temp, locate subdir, copy contents to target, delete temp.
func (r *RealPackageLoader) cloneAndExtractSubdir(cloneURL, installDir string, want cloneTarget, repo, virtualPath string, insecureHTTP bool) (*manifest.Manifest, error) {
	tmpDir, err := os.MkdirTemp("", "apm-subdir-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir for subdirectory clone: %w", err)
	}
	defer RemoveTemp(tmpDir)

	tmpClone := filepath.Join(tmpDir, "repo")
	if err := r.cloneTo(cloneURL, tmpClone, want, repo, insecureHTTP); err != nil {
		return nil, fmt.Errorf("clone %s: %w", SafeURL(cloneURL), err)
	}

	commit, err := ResolveCommit(tmpClone)
	if err != nil {
		return nil, err
	}

	// The package root while the subdirectory is taken out is the clone, as
	// in the Oracle (deps/github_downloader.py:1656-1670): a symlink may lead
	// elsewhere in the repository, and is copied as what it points at.
	rel, err := archive.ResolveIn(tmpClone, virtualPath)
	if err != nil {
		return nil, fmt.Errorf("subdirectory %q: %w", virtualPath, err)
	}
	subdir := filepath.Join(tmpClone, filepath.FromSlash(rel))
	info, err := os.Stat(subdir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("subdirectory %q not found in cloned repository", virtualPath)
	}
	if err := archive.CheckTree(tmpClone, virtualPath); err != nil {
		return nil, fmt.Errorf("subdirectory %q: %w", virtualPath, err)
	}

	if err := r.replaceDir(installDir, func(into string) error {
		created := absentDirs(into)
		if err := os.MkdirAll(into, 0755); err != nil {
			return fmt.Errorf("create install dir: %w", err)
		}
		if err := copyDirContents(subdir, into); err != nil {
			err = errors.Join(err, os.RemoveAll(into))
			for _, dir := range created {
				_ = os.Remove(dir)
			}
			return fmt.Errorf("extract subdirectory %q: %w", virtualPath, err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	r.recordSubdirCommit(installDir, commit)
	return r.parseSubManifest(installDir)
}

func (r *RealPackageLoader) cloneAndExtractFile(cloneURL, installDir string, want cloneTarget, ref *manifest.DependencyReference, insecureHTTP bool) (*manifest.Manifest, error) {
	tmpDir, err := os.MkdirTemp("", "apm-file-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir for virtual file clone: %w", err)
	}
	defer RemoveTemp(tmpDir)

	tmpClone := filepath.Join(tmpDir, "repo")
	if err := r.cloneTo(cloneURL, tmpClone, want, ref.RepoURL, insecureHTTP); err != nil {
		return nil, fmt.Errorf("clone %s: %w", SafeURL(cloneURL), err)
	}
	commit, err := ResolveCommit(tmpClone)
	if err != nil {
		return nil, err
	}

	rel, err := archive.ResolveIn(tmpClone, ref.VirtualPath)
	if err != nil {
		return nil, fmt.Errorf("virtual file %q: %w", ref.VirtualPath, err)
	}
	info, err := os.Stat(filepath.Join(tmpClone, filepath.FromSlash(rel)))
	if err != nil {
		return nil, fmt.Errorf("virtual file %q not found in cloned repository", ref.VirtualPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("virtual file %q is not a regular file", ref.VirtualPath)
	}
	content, err := os.ReadFile(filepath.Join(tmpClone, filepath.FromSlash(rel)))
	if err != nil {
		return nil, fmt.Errorf("virtual file %q: %w", ref.VirtualPath, err)
	}

	if err := r.replaceDir(installDir, func(into string) error {
		created := absentDirs(into)
		if err := writeVirtualPackage(into, ref, content); err != nil {
			err = errors.Join(err, os.RemoveAll(into))
			for _, dir := range created {
				_ = os.Remove(dir)
			}
			return fmt.Errorf("write virtual file package %q: %w", ref.VirtualPath, err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	r.recordSubdirCommit(installDir, commit)
	if key, err := filepath.Rel(r.ModulesDir, installDir); err == nil {
		if r.virtualBranches == nil {
			r.virtualBranches = make(map[string]string)
		}
		r.virtualBranches[filepath.ToSlash(key)] = CheckedOutBranch(tmpClone)
	}
	return r.parseSubManifest(installDir)
}

func writeVirtualPackage(installDir string, ref *manifest.DependencyReference, content []byte) error {
	file := filepath.Join(installDir, filepath.FromSlash(manifest.VirtualFileAPMPath(ref.VirtualPath)))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, content, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(installDir, "apm.yml"), manifest.VirtualPackageManifest(ref.RepoURL, ref.VirtualPath, content), 0o644)
}

func (r *RealPackageLoader) recordSubdirCommit(installDir, commit string) {
	if key, err := filepath.Rel(r.ModulesDir, installDir); err == nil {
		if r.subdirCommits == nil {
			r.subdirCommits = make(map[string]string)
		}
		r.subdirCommits[filepath.ToSlash(key)] = commit
	}
}

// copyDirContents copies src into dst, a symlink as what it points at: src
// has passed archive.CheckTree, so each one stays in the repository and none
// loops.
func copyDirContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		srcPath, dstPath := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		info, err := os.Stat(srcPath)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := os.MkdirAll(dstPath, 0755); err != nil {
				return err
			}
			if err := copyDirContents(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dstPath, data, info.Mode().Perm()|0o600); err != nil {
			return err
		}
	}
	return nil
}

// checkoutMatchesRef reports whether installDir's current HEAD already
// equals resolvedRef AND the working tree is clean, resolved LOCALLY (no
// network) inside the existing checkout. resolvedRef may be a tag, branch,
// or commit SHA -- all resolve the same way via `git rev-parse <ref>^{commit}`
// (the ^{commit} peel handles annotated tags, which otherwise resolve to
// their own tag-object SHA rather than the commit they point at). Any
// failure (ref not found locally, not a git repo, dirty worktree, etc.) is
// treated as a mismatch: fail-safe, not fail-open. A dirty/modified working
// tree is treated as a mismatch even at the right commit, since req-lk-007
// requires the skip to never change the observable post-install result
// versus a fresh install.
func checkoutMatchesRef(installDir, resolvedRef string) bool {
	if resolvedRef == "" || !pinsAutocrlfFalse(installDir) {
		return false
	}
	// An apm-go before issue #124 cloned a commit ref that is not 40
	// characters with `--branch <ref>`, which leaves HEAD on a local branch
	// of exactly that name; the ref names a commit now. The comparison is
	// exact because git matched --branch against the remote's ref name
	// exactly. A checkout on another branch, such as a frozen install's
	// commit over a `ref: main` clone, is judged by its commit as before.
	if IsCommitRef(resolvedRef) && CheckedOutBranch(installDir) == resolvedRef {
		return false
	}
	head, err := ResolveCommit(installDir)
	if err != nil {
		return false
	}
	resolved, err := resolveRefLocally(installDir, resolvedRef)
	if err != nil {
		return false
	}
	if head != resolved {
		return false
	}
	return worktreeClean(installDir)
}

func resolveRefLocally(repoDir, ref string) (string, error) {
	cmd := gitCommand("rev-parse", ref+"^{commit}")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("rev-parse %s in %s: %w", ref, repoDir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// worktreeClean reports whether repoDir has no uncommitted, untracked, or
// ignored changes. A fresh clone never contains an ignored file (nothing
// generates them at clone time), so the presence of one means some other
// process added content this checkout wouldn't otherwise have -- --ignored
// surfaces that (plain `git status --porcelain` omits ignored files).
func worktreeClean(repoDir string) bool {
	cmd := gitCommand("status", "--porcelain", "--ignored")
	cmd.Dir = repoDir
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return len(strings.TrimSpace(string(out))) == 0
}

func (r *RealPackageLoader) installPath(ref *manifest.DependencyReference) (string, error) {
	return installPathIn(r.ModulesDir, ref)
}

func installPathIn(modulesDir string, ref *manifest.DependencyReference) (string, error) {
	key := ref.ModuleDir()
	// RepoURL/VirtualPath are only charset-validated at manifest-parse time
	// and do not reject ".." segments -- guard against a crafted dependency
	// resolving outside ModulesDir, or landing on an unrelated sibling
	// directory still technically inside it, before this path is used for a
	// destructive os.RemoveAll (req-lk-007's stale-checkout repair).
	if !archive.ContainedKey(modulesDir, key) {
		return "", fmt.Errorf("refusing to resolve install path for %q outside %s", key, modulesDir)
	}
	safe := strings.ReplaceAll(key, "/", string(filepath.Separator))
	return filepath.Join(modulesDir, safe), nil
}

func (r *RealPackageLoader) CloneURL(ref *manifest.DependencyReference) string {
	return r.resolveCloneURL(ref)
}

func (r *RealPackageLoader) resolveCloneURL(ref *manifest.DependencyReference) string {
	// Local filesystem git repo (git: ./path or git: ../path)
	if ref.Owner == "" && ref.Repo == "" && ref.RepoURL != "" {
		return ref.RepoURL
	}
	return ref.CloneURL(r.defaultHost())
}

func (r *RealPackageLoader) defaultHost() string {
	if r.DefaultHost != "" {
		return r.DefaultHost
	}
	return "github.com"
}

type cloneTarget struct {
	ref    string
	commit string
}

type MissingCommitError struct {
	Ref, Repo, URL, Reason string
}

func (e *MissingCommitError) Error() string {
	return fmt.Sprintf("Could not resolve commit '%s' in repository %s: %s", e.Ref, e.Repo, e.Reason)
}

func (r *RealPackageLoader) cloneTo(url, dir string, want cloneTarget, repo string, insecureHTTP bool) error {
	if want.commit == "" {
		return r.cloneRepo(url, dir, want.ref, repo, insecureHTTP)
	}
	if !IsCommitRef(want.ref) {
		if r.cloneRepo(url, dir, want.ref, repo, insecureHTTP) == nil && headIs(dir, want.commit) {
			return nil
		}
		if err := errors.Join(Interrupted(), RemoveTemp(dir)); err != nil {
			return err
		}
	}
	return r.cloneRepoAtCommit(url, dir, want.commit, repo, insecureHTTP)
}

func headIs(dir, ref string) bool {
	head, err := ResolveCommit(dir)
	if err != nil {
		return false
	}
	commit, err := resolveRefLocally(dir, ref)
	return err == nil && commit == head
}

// cloneRepo clones url into dir at ref. repo is the dependency's repository
// path, which the Oracle names when a commit ref does not resolve.
// insecureHTTP lets this clone, and no other git command, use http.
func (r *RealPackageLoader) cloneRepo(url, dir, ref, repo string, insecureHTTP bool) error {
	if IsCommitRef(ref) {
		return r.cloneRepoAtCommit(url, dir, ref, repo, insecureHTTP)
	}

	args := []string{"-c", autocrlfOff, "clone", "-c", autocrlfOff, "--depth", "1"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	// "--" terminates option parsing: url and dir can never be mistaken for
	// git options even if a crafted value begins with "-".
	args = append(args, "--", url, dir)

	if err := ValidateURLRewriteSafety(url); err != nil {
		return err
	}
	cmd := cloneCommandFor(url, insecureHTTP, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s\n%s", err, SanitizeGitOutput(string(out)))
	}
	return nil
}

// cloneRepoAtCommit is the Oracle's commit path (deps/git_reference_resolver.py:
// 559-571, utils/git_env.py:1479-1501): a full clone, `rev-parse --verify
// <ref>^{commit}` in it, then a detached checkout of the full commit. A name
// in refs comes before a commit prefix there, so a tag of that name wins and
// a branch other than the default one does not; a ref that resolves to
// nothing fails, and is not tried as a branch. The short ref is never given
// to checkout, whose DWIM would make a local branch of origin/<ref>.
func (r *RealPackageLoader) cloneRepoAtCommit(url, dir, ref, repo string, insecureHTTP bool) error {
	if err := ValidateURLRewriteSafety(url); err != nil {
		return err
	}
	cloneCmd := cloneCommandFor(url, insecureHTTP, "-c", autocrlfOff, "clone", "-c", autocrlfOff, "--", url, dir)
	if out, err := cloneCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s\n%s", err, SanitizeGitOutput(string(out)))
	}
	revParse := gitCommand("rev-parse", "--verify", ref+"^{commit}")
	revParse.Dir = dir
	var stderr strings.Builder
	revParse.Stderr = &stderr
	out, err := revParse.Output()
	if err != nil {
		missing := &MissingCommitError{Ref: ref, Repo: repo, URL: SafeURL(url), Reason: strings.TrimSpace(SanitizeGitOutput(stderr.String()))}
		return errors.Join(missing, RemoveTemp(dir))
	}
	checkoutCmd := gitCommand("-c", autocrlfOff, "checkout", "--detach", strings.TrimSpace(string(out)))
	checkoutCmd.Dir = dir
	if out, err := checkoutCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s\n%s", err, SanitizeGitOutput(string(out)))
	}
	return nil
}

// IsCommitRef reports whether ref names a commit for the Oracle: 7 to 40 hex
// characters in either case (deps/git_reference_resolver.py:553,
// models/dependency/types.py:65-67).
func IsCommitRef(ref string) bool {
	if len(ref) < 7 || len(ref) > 40 {
		return false
	}
	for _, c := range ref {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ResolveCommit returns the HEAD commit SHA of a cloned repo.
func ResolveCommit(repoDir string) (string, error) {
	cmd := gitCommand("rev-parse", "HEAD")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("rev-parse HEAD in %s: %w", repoDir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CheckedOutBranch is the branch checked out in repoDir, "" when HEAD is
// detached or git cannot tell. A clone with no ref checks out the remote's
// default branch, which the Oracle names in the install header.
func CheckedOutBranch(repoDir string) string {
	cmd := gitCommand("symbolic-ref", "--short", "-q", "HEAD")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (r *RealPackageLoader) loadLocalPackage(path string) (*manifest.Manifest, error) {
	return r.parseSubManifest(path)
}

// materializeLocalCopy vendors a local-directory dependency into apm_modules
// by copying it, then parses its sub-manifest -- the Go equivalent of Python's
// _copy_local_package (apm_modules/_local/<name>/). The destination is
// installPath(ref), whose apm_modules key (ref.RepoURL, e.g. "_local/foo-ab12")
// is guarded by archive.ContainedKey exactly like every other dependency, so a
// crafted key can never escape ModulesDir. The clone SOURCE guard is moot here
// (no git clone happens); the source directory is user-trusted (it came from
// the user's own apm.yml/CLI arg). A symlink under it is copied as what it
// points at when that stays inside the package, and fails the copy otherwise
// (copyTreeDereferencing); a failed copy leaves no installDir behind.
func (r *RealPackageLoader) materializeLocalCopy(ref *manifest.DependencyReference) (*manifest.Manifest, error) {
	installDir, err := r.installPath(ref)
	if err != nil {
		return nil, err
	}
	// The copy reads the source checked here, symlinks resolved: a declared
	// path through the destination link would read whatever is left once
	// RemoveAll has removed that link.
	src, err := checkLocalCopy(r.ModulesDir, ref)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("Local package path does not exist: %s", ref.LocalDeclaredPath)
	}
	if err != nil {
		return nil, fmt.Errorf("local dependency source %s: %w", ref.LocalSourcePath, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("local dependency source %s is not a directory", ref.LocalSourcePath)
	}
	// The Oracle refuses the copy before it cleans the destination
	// (install/phases/local_content.py:253-266).
	if !hasLocalPackageMarker(src) {
		return nil, fmt.Errorf("Local package is not a valid APM package (no apm.yml, SKILL.md, or plugin.json): %s", ref.LocalDeclaredPath)
	}

	writeAll := func(into string) error {
		created := absentDirs(filepath.Dir(into))
		if err := os.MkdirAll(filepath.Dir(into), 0o755); err != nil {
			return err
		}
		if err := copyTreeDereferencing(src, into, src, nil); err != nil {
			err = errors.Join(err, os.RemoveAll(into))
			for _, dir := range created {
				_ = os.Remove(dir)
			}
			return fmt.Errorf("copy local dependency %s: %w", ref.LocalSourcePath, err)
		}
		return nil
	}
	if r.place != nil {
		cleanStaleLocalCopyStagesInDir(filepath.Dir(installDir))
		if err := r.place(installDir, writeAll); err != nil {
			return nil, err
		}
	} else {
		var ownerNames []string
		writeStaged := func(into string) error {
			created := absentDirs(filepath.Dir(into))
			if err := os.MkdirAll(filepath.Dir(into), 0o755); err != nil {
				return err
			}
			skipped, err := copyTreeSkipping(src, into, src, localCopyStageOwnerFile, nil)
			if err != nil {
				err = errors.Join(err, os.RemoveAll(into))
				for _, dir := range created {
					_ = os.Remove(dir)
				}
				return fmt.Errorf("copy local dependency %s: %w", ref.LocalSourcePath, err)
			}
			ownerNames = skipped
			return nil
		}
		finishOwner := func(into string) error {
			for _, name := range ownerNames {
				if err := copyEntryDereferencing(filepath.Join(src, name), filepath.Join(into, name), src, nil); err != nil {
					return fmt.Errorf("copy local dependency %s: %w", ref.LocalSourcePath, err)
				}
			}
			return nil
		}
		if err := stageLocalCopy(installDir, writeStaged, finishOwner); err != nil {
			return nil, err
		}
	}

	return r.parseSubManifest(installDir)
}

// CheckLocalCopy refuses a copy of the local dependency ref into modulesDir
// that would remove or write outside its own copy: the copy step removes the
// destination and then writes the source into it. Install and update run it
// for every direct local dependency before anything is written, so a refusal
// leaves earlier copies as they were; the loader runs it again for the paths
// that skip that check. It is a no-op for a dependency that is not copied.
//
// Refused, in this order: a destination that, every symlink on it resolved,
// the last one included, is not below modulesDir (a symlinked
// apm_modules/_local, or apm_modules/_local/<name> linked outside: the
// Oracle refuses both, issue #86); a source that holds the project (the
// working directory); a source and destination where one holds the other.
//
// Deliberate deviation from the Oracle, which copies a source holding the
// project into itself until "[Errno 36] File name too long", exits 1 and
// leaves .claude/ behind.
//
// The directory an alias names is refused when the copy is made, where the
// Oracle refuses it (models/dependency/materialization.py:117-129), so this
// check leaves that refusal to the resolve.
func CheckLocalCopy(modulesDir string, ref *manifest.DependencyReference) error {
	if ref.LocalSourcePath == "" {
		return nil
	}
	_, err := checkLocalCopy(modulesDir, ref)
	var outside *archive.ContainmentError
	if errors.As(err, &outside) && outside.Alias != "" {
		return nil
	}
	return err
}

// checkLocalCopy is CheckLocalCopy that also returns the source it checked,
// with symlinks resolved.
func checkLocalCopy(modulesDir string, ref *manifest.DependencyReference) (string, error) {
	declared := ref.LocalDeclaredPath
	if declared == "" {
		declared = ref.LocalSourcePath
	}
	modules := filepath.ToSlash(filepath.Clean(modulesDir))
	dest, err := installPathIn(modulesDir, ref)
	if err != nil {
		return "", err
	}
	if err := archive.CheckPackageDir(modulesDir, dest, ref.Alias); err != nil {
		var outside *archive.ContainmentError
		if errors.As(err, &outside) && outside.Alias != "" {
			return "", err
		}
		if errors.As(err, &outside) {
			return "", fmt.Errorf("local dependency %s would be copied to %s, which resolves to %s outside %s/; refusing to replace it",
				declared, filepath.ToSlash(dest), outside.Resolved, modules)
		}
		return "", fmt.Errorf("local dependency %s: %w", declared, err)
	}
	// The overlap is judged on the destination with its last component not
	// resolved: a link there that stays inside modulesDir is removed, not
	// written through.
	destParent, err := archive.RealPath(filepath.Dir(dest))
	if err != nil {
		return "", fmt.Errorf("local dependency %s: %w", declared, err)
	}
	destReal := filepath.Join(destParent, filepath.Base(dest))
	src, err := archive.RealPath(ref.LocalSourcePath)
	if err != nil {
		return "", fmt.Errorf("local dependency source %s: %w", ref.LocalSourcePath, err)
	}
	project, err := archive.RealPath(".")
	if err != nil {
		return "", fmt.Errorf("local dependency %s: %w", declared, err)
	}
	if archive.Within(src, project) {
		return "", fmt.Errorf("local dependency %s is the project directory or one of its parent directories; it cannot be copied into %s/", declared, modules)
	}
	if archive.Within(src, destReal) || archive.Within(destReal, src) {
		return "", fmt.Errorf("local dependency %s overlaps its copy %s; a package cannot be copied into or over itself", declared, filepath.ToSlash(dest))
	}
	return src, nil
}

// absentDirs lists dir and each parent above it that does not exist yet,
// deepest first: the directories os.MkdirAll(dir) would create.
func absentDirs(dir string) []string {
	var absent []string
	for ; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) || filepath.Dir(dir) == dir {
			return absent
		}
		absent = append(absent, dir)
	}
}

func CheckLocalLink(dir, name string) error {
	root, err := archive.RealPath(dir)
	if err != nil {
		return err
	}
	_, err = resolveLocalLink(filepath.Join(root, name), root)
	return err
}

func resolveLocalLink(srcPath, pkgRoot string) (string, error) {
	resolved, err := realpathStrict(srcPath)
	if err != nil {
		// pathlib turns ELOOP into RuntimeError("Symlink loop from %r"),
		// which the Oracle does not catch: it is the whole reason.
		var pe *os.PathError
		if errors.As(err, &pe) && errors.Is(pe.Err, syscall.ELOOP) {
			return "", fmt.Errorf("Symlink loop from %s", manifest.PyRepr(pe.Path))
		}
		return "", fmt.Errorf("Symlink '%s' has a broken or unresolvable target: %s. Remove the dangling symlink or restore its target. Local install aborted.", srcPath, pyOSError(err))
	}
	if !archive.Within(pkgRoot, resolved) {
		return "", fmt.Errorf("Symlink '%s' resolves to '%s', which escapes the package root '%s'. Only in-package symlinks are dereferenced. Remove the symlink or replace it with a real file copy. Local install aborted.", srcPath, resolved, pkgRoot)
	}
	return resolved, nil
}

// copyTreeDereferencing copies srcDir to dstDir the way Oracle 0.33.0 copies a
// local package (install/phases/local_content.py:91-181): a symlink is resolved
// and its target copied as a regular file or directory when it lies inside
// pkgRoot; a dangling symlink, one that resolves outside pkgRoot (its target is
// not read), or one back to a directory already entered on the current path
// (visited, per branch as in the Oracle) fails the copy. Every failure reading
// the package carries the Oracle's reason, Python's own OSError and
// RuntimeError texts included. Devices, pipes and sockets are skipped: reading
// a FIFO would block.
func copyTreeDereferencing(srcDir, dstDir, pkgRoot string, visited []string) error {
	_, err := copyTreeSkipping(srcDir, dstDir, pkgRoot, "", visited)
	return err
}

func copyTreeSkipping(srcDir, dstDir, pkgRoot, skipTop string, visited []string) ([]string, error) {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return nil, fmt.Errorf("Cannot read package directory '%s': %s. Check that the package directory has read permissions. Local install aborted.", srcDir, pyOSError(err))
	}
	var skipped []string
	for _, e := range entries {
		if skipTop != "" && strings.EqualFold(e.Name(), skipTop) {
			skipped = append(skipped, e.Name())
			continue
		}
		srcPath := filepath.Join(srcDir, e.Name())
		dstPath := filepath.Join(dstDir, e.Name())
		if err := copyEntryDereferencing(srcPath, dstPath, pkgRoot, visited); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

func copyEntryDereferencing(srcPath, dstPath, pkgRoot string, visited []string) error {
	info, err := os.Lstat(srcPath)
	if err != nil {
		return errors.New(pyOSError(err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := resolveLocalLink(srcPath, pkgRoot)
		if err != nil {
			return err
		}
		if info, err = os.Stat(resolved); err != nil {
			return errors.New(pyOSError(err))
		}
		if info.IsDir() {
			if slices.Contains(visited, resolved) {
				return fmt.Errorf("Circular symlink detected: '%s' resolves to '%s', which was already visited during this install. Break the cycle by replacing one symlink with a real directory copy. Local install aborted.", srcPath, resolved)
			}
			return copyTreeDereferencing(resolved, dstPath, pkgRoot, append(slices.Clip(visited), resolved))
		}
		srcPath = resolved
	}
	if info.IsDir() {
		return copyTreeDereferencing(srcPath, dstPath, pkgRoot, visited)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return errors.New(pyOSError(err))
	}
	return os.WriteFile(dstPath, data, info.Mode().Perm()|0o600)
}

// pyOSError is str(OSError) as Python 3.12 prints err:
// "[Errno <n>] <strerror>: <repr(filename)>". Go's text for a Linux errno is
// glibc's strerror with a lowercase first letter; the two differ only for
// errno 41, 58 and 133, which no path operation returns.
func pyOSError(err error) string {
	var pe *os.PathError
	var errno syscall.Errno
	if !errors.As(err, &pe) || !errors.As(pe.Err, &errno) {
		return err.Error()
	}
	text := errno.Error()
	return fmt.Sprintf("[Errno %d] %s%s: %s", int(errno), strings.ToUpper(text[:1]), text[1:], manifest.PyRepr(pe.Path))
}

// parseModuleManifest is parseSubManifest for a git checkout, which keeps the
// symlinks of the repository: an apm.yml that is a symlink leaving the
// package fails, so the declared dependencies and MCP servers come from the
// package only (issue #89).
func parseModuleManifest(dir string) (*manifest.Manifest, error) {
	rel, err := archive.ResolveIn(dir, "apm.yml")
	if err != nil {
		return nil, err
	}
	return parseManifestFile(filepath.Join(dir, filepath.FromSlash(rel)))
}

func (r *RealPackageLoader) parseSubManifest(dir string) (*manifest.Manifest, error) {
	return parseManifestFile(filepath.Join(dir, "apm.yml"))
}

func parseManifestFile(apmYml string) (*manifest.Manifest, error) {
	data, err := os.ReadFile(apmYml)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", apmYml, err)
	}

	m, _, err := manifest.ParseManifest(node)
	if err != nil {
		return nil, fmt.Errorf("validate %s: %w", apmYml, err)
	}
	return m, nil
}

// localPackageMarkers are the files whose presence makes a local directory a
// package to the Oracle: an apm.yml, a SKILL.md, or a plugin manifest at one
// of the places find_plugin_json looks (utils/helpers.py:105-129).
var localPackageMarkers = []string{"apm.yml", "SKILL.md", "plugin.json", ".github/plugin/plugin.json", ".claude-plugin/plugin.json", ".cursor-plugin/plugin.json"}

func hasLocalPackageMarker(dir string) bool {
	for _, rel := range localPackageMarkers {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			return true
		}
	}
	return false
}
