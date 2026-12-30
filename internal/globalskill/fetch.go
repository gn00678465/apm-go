package globalskill

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/semver"
)

type FetchResult struct {
	Dir            string
	Revision       string
	ResolvedRef    string
	Commit         string
	ResolvedSource string
}

type Fetcher interface {
	Fetch(src Source, scratch string) (FetchResult, error)
	Check(src Source) (string, error)
}

func DefaultFetchers(home string) map[SourceType]Fetcher {
	return map[SourceType]Fetcher{
		SourceGit:       GitFetcher{},
		SourceRegistry:  RegistryFetcher{},
		SourceLocalCopy: LocalCopyFetcher{Home: home},
	}
}

func subtree(root, subpath string) (string, error) {
	if subpath == "" {
		return root, nil
	}
	if err := checkSubpath(subpath); err != nil {
		return "", fmt.Errorf("subpath: %w", err)
	}
	rel, err := archive.ResolveIn(root, subpath)
	if err != nil {
		return "", fmt.Errorf("subpath %s: %w", subpath, err)
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

type GitFetcher struct{}

func (GitFetcher) Fetch(src Source, scratch string) (FetchResult, error) {
	remote := src.Ref
	if err := gitops.ValidateURLRewriteSafety(remote); err != nil {
		return FetchResult{}, err
	}
	dir := filepath.Join(scratch, "repo")
	args := []string{"-c", "core.autocrlf=false", "clone", "--quiet", "--depth", "1"}
	if src.Branch != "" {
		args = append(args, "--branch", src.Branch)
	}
	args = append(args, "--", remote, dir)
	if _, err := runRemoteGit(remote, args...); err != nil {
		return FetchResult{}, fmt.Errorf("clone %s: %w", gitops.SafeURL(remote), err)
	}
	commit, err := runLocalGit(dir, "rev-parse", "HEAD")
	if err != nil {
		return FetchResult{}, fmt.Errorf("read the commit of %s: %w", gitops.SafeURL(remote), err)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		return FetchResult{}, fmt.Errorf("remove .git from the clone of %s: %w", gitops.SafeURL(remote), err)
	}
	tree, err := subtree(dir, src.Subpath)
	if err != nil {
		return FetchResult{}, err
	}
	ref := src.Branch
	if ref == "" {
		ref = "HEAD"
	}
	return FetchResult{Dir: tree, Revision: commit, ResolvedRef: ref, Commit: commit, ResolvedSource: remote}, nil
}

func (GitFetcher) Check(src Source) (string, error) {
	remote := src.Ref
	if err := gitops.ValidateURLRewriteSafety(remote); err != nil {
		return "", err
	}
	wanted := []string{"HEAD"}
	if src.Branch != "" {
		wanted = []string{"refs/heads/" + src.Branch, "refs/tags/" + src.Branch + "^{}", "refs/tags/" + src.Branch}
	}
	out, err := runRemoteGit(remote, append([]string{"ls-remote", "--", remote}, wanted...)...)
	if err != nil {
		return "", fmt.Errorf("ls-remote %s: %w", gitops.SafeURL(remote), err)
	}
	commits := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		commit, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok {
			commits[ref] = commit
		}
	}
	for _, ref := range wanted {
		if commit := commits[ref]; commit != "" {
			return commit, nil
		}
	}
	return "", fmt.Errorf("ls-remote %s: no ref %s", gitops.SafeURL(remote), wanted[0])
}

func runRemoteGit(remote string, args ...string) (string, error) {
	cmd := exec.CommandContext(gitops.CommandContext(), "git", args...)
	gitops.ApplyCloneEnv(cmd, remote)
	return runGit(cmd)
}

func runLocalGit(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(gitops.CommandContext(), "git", append([]string{"-C", dir}, args...)...)
	gitops.ApplySecureGitEnv(cmd)
	return runGit(cmd)
}

func runGit(cmd *exec.Cmd) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(gitops.SanitizeGitOutput(stderr.String()))
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

type RegistryFetcher struct {
	Limits archive.Limits
}

type registryRef struct {
	client *registry.Client
	owner  string
	repo   string
}

func parseRegistryRef(ref string) (registryRef, error) {
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return registryRef{}, fmt.Errorf("registry source %q: want https://<registry>/<owner>/<repo>", ref)
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return registryRef{}, fmt.Errorf("registry source %q: want an https URL; http is taken only for a registry on this machine", ref)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 2 || segs[len(segs)-1] == "" || segs[len(segs)-2] == "" {
		return registryRef{}, fmt.Errorf("registry source %q: want https://<registry>/<owner>/<repo>", ref)
	}
	base := u.Scheme + "://" + u.Host
	if prefix := strings.Join(segs[:len(segs)-2], "/"); prefix != "" {
		base += "/" + prefix
	}
	c, err := registry.NewClient(base, registry.Credential{}, nil, false)
	if err != nil {
		return registryRef{}, err
	}
	return registryRef{client: c, owner: segs[len(segs)-2], repo: segs[len(segs)-1]}, nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type NoMatchingVersionError struct {
	Package    string
	Constraint string
	Versions   []string
}

func (e *NoMatchingVersionError) Error() string {
	return fmt.Sprintf("registry has no version of %s that matches %q (it has %s)", e.Package, e.Constraint, strings.Join(e.Versions, ", "))
}

func (r registryRef) pick(constraint string) (registry.VersionEntry, error) {
	versions, err := r.client.ListVersions(r.owner, r.repo)
	if err != nil {
		return registry.VersionEntry{}, err
	}
	if len(versions) == 0 {
		return registry.VersionEntry{}, fmt.Errorf("registry has no version of %s/%s", r.owner, r.repo)
	}
	if constraint == "" {
		best := versions[0]
		for _, v := range versions[1:] {
			if semver.CompareVersions(v.Version, best.Version) > 0 {
				best = v
			}
		}
		return best, nil
	}
	tags := make([]semver.TagInfo, len(versions))
	names := make([]string, len(versions))
	for i, v := range versions {
		tags[i] = semver.TagInfo{Name: v.Version}
		names[i] = v.Version
	}
	best, ok, err := semver.MaxSatisfying(tags, constraint)
	if err != nil {
		return registry.VersionEntry{}, err
	}
	if !ok {
		slices.SortFunc(names, semver.CompareVersions)
		return registry.VersionEntry{}, &NoMatchingVersionError{Package: r.owner + "/" + r.repo, Constraint: constraint, Versions: names}
	}
	for _, v := range versions {
		if v.Version == best.Name {
			return v, nil
		}
	}
	return registry.VersionEntry{}, fmt.Errorf("registry version %s of %s/%s vanished from its own list", best.Name, r.owner, r.repo)
}

func (f RegistryFetcher) Fetch(src Source, scratch string) (FetchResult, error) {
	r, err := parseRegistryRef(src.Ref)
	if err != nil {
		return FetchResult{}, err
	}
	v, err := r.pick(src.Version)
	if err != nil {
		return FetchResult{}, err
	}
	body, _, err := r.client.Download(r.owner, r.repo, v.Version)
	if err != nil {
		return FetchResult{}, err
	}
	if err := lockfile.VerifyArchiveBytes(body, v.Digest); err != nil {
		return FetchResult{}, fmt.Errorf("%s/%s %s: %w", r.owner, r.repo, v.Version, err)
	}
	dir := filepath.Join(scratch, "package")
	if _, err := archive.SafeExtract(bytes.NewReader(body), dir, f.Limits); err != nil {
		return FetchResult{}, err
	}
	tree, err := subtree(dir, src.Subpath)
	if err != nil {
		return FetchResult{}, err
	}
	return FetchResult{Dir: tree, Revision: v.Version, ResolvedRef: v.Version, ResolvedSource: r.client.ArchiveURL(r.owner, r.repo, v.Version)}, nil
}

func (RegistryFetcher) Check(src Source) (string, error) {
	r, err := parseRegistryRef(src.Ref)
	if err != nil {
		return "", err
	}
	v, err := r.pick(src.Version)
	if err != nil {
		return "", err
	}
	return v.Version, nil
}

type LocalCopyFetcher struct {
	Home string
}

func (f LocalCopyFetcher) dir(src Source) (string, error) {
	p, err := expandHome(f.Home, src.Ref)
	if err != nil {
		return "", err
	}
	return subtree(p, src.Subpath)
}

func (f LocalCopyFetcher) Fetch(src Source, _ string) (FetchResult, error) {
	dir, err := f.dir(src)
	if err != nil {
		return FetchResult{}, err
	}
	return FetchResult{Dir: dir, ResolvedRef: "local", ResolvedSource: dir}, nil
}

func (f LocalCopyFetcher) Check(src Source) (string, error) {
	dir, err := f.dir(src)
	if err != nil {
		return "", err
	}
	d, err := projector.HashTree(dir)
	return string(d), err
}

func openLocalRoot(home string, src Source) (*os.Root, error) {
	pkg, err := expandHome(home, src.Ref)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(pkg)
	if err != nil {
		return nil, fmt.Errorf("local source %s: %w", src.Ref, err)
	}
	return root, nil
}

func copyLocalSkill(root *os.Root, src Source, dest string) error {
	if err := checkSubpath(src.Subpath); src.Subpath != "" && err != nil {
		return fmt.Errorf("subpath: %w", err)
	}
	skill := root
	if src.Subpath != "" {
		var err error
		skill, err = root.OpenRoot(filepath.FromSlash(src.Subpath))
		if err != nil {
			return fmt.Errorf("local source %s: skill %s: %w", src.Ref, src.Subpath, err)
		}
		defer skill.Close()
	}
	if err := copyRootTree(skill, ".", dest, nil); err != nil {
		return fmt.Errorf("local source %s: copy %s: %w", src.Ref, src.Subpath, err)
	}
	return nil
}

func copyRootTree(root *os.Root, name, dest string, above []os.FileInfo) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	switch {
	case info.IsDir():
		if slices.ContainsFunc(above, func(a os.FileInfo) bool { return os.SameFile(a, info) }) {
			return fmt.Errorf("symlink loop at %s", filepath.ToSlash(name))
		}
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		if err := os.Mkdir(dest, 0o755); err != nil {
			return err
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, e := range entries {
			if err := copyRootTree(root, filepath.Join(name, e.Name()), filepath.Join(dest, e.Name()), append(above, info)); err != nil {
				return err
			}
		}
		return nil
	case info.Mode().IsRegular():
		perm := os.FileMode(0o644)
		if info.Mode()&0o111 != 0 {
			perm = 0o755
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, f); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	return fmt.Errorf("%s is not a regular file or directory", filepath.ToSlash(name))
}
