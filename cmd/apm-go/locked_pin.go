package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
)

func lockedPin(ref *manifest.DependencyReference, resolvedRef string, lock *lockfile.Lockfile) (gitops.Pin, bool) {
	if lock == nil || ref.IsLocal || ref.LocalSourcePath != "" || ref.Source == "registry" {
		return gitops.Pin{}, false
	}
	locked := lock.FindByKey(deploy.DepRefKey(ref))
	if locked == nil || locked.ResolvedCommit == "" || !resolver.SameRemote(ref, locked) || lockedRefChanged(ref, locked) {
		return gitops.Pin{}, false
	}
	if resolver.ClassifyReference(ref) == resolver.KindGitSemver && resolvedRef != locked.ResolvedTag && resolvedRef != locked.ResolvedRef {
		return gitops.Pin{}, false
	}
	if gitops.IsCommitRef(ref.Reference) && !strings.HasPrefix(strings.ToLower(locked.ResolvedCommit), strings.ToLower(ref.Reference)) {
		return gitops.Pin{}, false
	}
	return gitops.Pin{Commit: locked.ResolvedCommit, ContentHash: locked.ContentHash, Locked: true}, true
}

func explainMissingCommit(err error, ref *manifest.DependencyReference, lock *lockfile.Lockfile) error {
	var missing *gitops.MissingCommitError
	if !errors.As(err, &missing) || lock == nil || gitops.IsCommitRef(ref.Reference) {
		return err
	}
	locked := lock.FindByKey(deploy.DepRefKey(ref))
	if locked == nil || locked.ResolvedCommit != missing.Ref {
		return err
	}
	direct := locked
	for range lock.Dependencies {
		parent := lock.FindByKey(direct.ResolvedBy)
		if direct.ResolvedBy == "" || parent == nil {
			break
		}
		direct = parent
	}
	command := pasteable([]string{"update", direct.UniqueKey()})
	if command == "" {
		command = "apm-go update <package>"
	}
	return fmt.Errorf("no branch or tag of %s has commit %s, which apm.lock.yaml records for %s; run '%s' to take a commit the remote has",
		missing.URL, missing.Ref, locked.Label(), command)
}
