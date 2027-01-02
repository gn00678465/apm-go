package gitops

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

// RealTagLister implements resolver.TagLister via git ls-remote.
type RealTagLister struct {
	DefaultHost string // e.g. "github.com"
}

func (r *RealTagLister) ListTags(repoURL string) ([]semver.TagInfo, error) {
	cloneURL := r.resolveCloneURL(repoURL)
	return r.listTags(cloneURL, false)
}

// ListTagsForRef preserves structured URL context that is not representable
// by the historical string-only TagLister interface, notably an
// ArtifactoryPrefix and nested host-specific RepoURL.
func (r *RealTagLister) ListTagsForRef(ref *manifest.DependencyReference) ([]semver.TagInfo, error) {
	cloneURL := r.resolveCloneURLForRef(ref)
	return r.listTags(cloneURL, ref.IsInsecure() && ref.HTTPApproved)
}

func (r *RealTagLister) resolveCloneURLForRef(ref *manifest.DependencyReference) string {
	return (&RealPackageLoader{DefaultHost: r.DefaultHost}).resolveCloneURL(ref)
}

func (r *RealTagLister) listTags(cloneURL string, insecureHTTP bool) ([]semver.TagInfo, error) {
	if err := ValidateURLRewriteSafety(cloneURL); err != nil {
		return nil, err
	}
	cmd := cloneCommandFor(cloneURL, insecureHTTP, "ls-remote", "--tags", "--", cloneURL)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git ls-remote %s: %s", SafeURL(cloneURL), SanitizeGitOutput(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("git ls-remote %s: %w", SafeURL(cloneURL), err)
	}

	return parseTagsOutput(string(out)), nil
}

func AzureCloneURL(source string) string {
	if ref, err := manifest.ParseDepString(source); err == nil && manifest.IsAzureDevOpsHost(ref.Host) {
		return ref.CloneURL("")
	}
	return ""
}

func (r *RealTagLister) resolveCloneURL(repoURL string) string {
	if remote := AzureCloneURL(repoURL); remote != "" {
		return remote
	}
	if strings.Contains(repoURL, "://") || strings.HasPrefix(repoURL, "git@") {
		return repoURL
	}
	if strings.HasPrefix(repoURL, "./") || strings.HasPrefix(repoURL, "../") || strings.HasPrefix(repoURL, "/") {
		return repoURL
	}
	host := r.DefaultHost
	if host == "" {
		host = "github.com"
	}
	return (&manifest.DependencyReference{RepoURL: repoURL}).CloneURL(host)
}

func parseTagsOutput(output string) []semver.TagInfo {
	var tags []semver.TagInfo
	index := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		sha := parts[0]
		tag := strings.TrimPrefix(parts[1], "refs/tags/")
		peeled := strings.HasSuffix(tag, "^{}")
		tag = strings.TrimSuffix(tag, "^{}")
		if i, seen := index[tag]; seen {
			if peeled {
				tags[i].Commit = sha
			}
			continue
		}
		index[tag] = len(tags)
		tags = append(tags, semver.TagInfo{Name: tag, Commit: sha})
	}
	return tags
}
