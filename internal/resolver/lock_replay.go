package resolver

import (
	"strings"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

type ReplayAction int

const (
	ReplayLocked ReplayAction = iota // use locked pin
	ReResolve                        // re-resolve against remote
	NewDep                           // no lock entry, fresh resolve
)

// ShouldReplay returns true if the manifest constraint is character-equal
// to the locked constraint (req-rs-004). Any difference, including whitespace,
// triggers re-resolution.
func ShouldReplay(manifestConstraint, lockedConstraint string) bool {
	return manifestConstraint == lockedConstraint
}

// ReplayDecision determines whether to replay, re-resolve, or fresh-resolve
// a dependency given the current manifest and lockfile.
func ReplayDecision(ref *manifest.DependencyReference, lock *lockfile.Lockfile) ReplayAction {
	if lock == nil {
		return NewDep
	}
	key := depKey(ref)
	locked := lock.FindByKey(key)
	if locked == nil {
		return NewDep
	}
	if !SameRemote(ref, locked) {
		return ReResolve
	}
	if ShouldReplay(ref.Reference, locked.Constraint) {
		return ReplayLocked
	}
	return ReResolve
}

func lockedTag(first *manifest.DependencyReference, constraints []ConstraintEntry, lock *lockfile.Lockfile) (semver.TagInfo, bool) {
	if ReplayDecision(first, lock) != ReplayLocked {
		return semver.TagInfo{}, false
	}
	locked := lock.FindByKey(depKey(first))
	if locked.ResolvedTag == "" {
		return semver.TagInfo{}, false
	}
	tag := semver.TagInfo{Name: locked.ResolvedTag, Commit: locked.ResolvedCommit}
	if len(constraints) > 1 {
		if _, err := pickHighestInIntersection(constraints, []semver.TagInfo{tag}); err != nil {
			return semver.TagInfo{}, false
		}
	}
	return tag, true
}

func SameRemote(ref *manifest.DependencyReference, locked *lockfile.LockedDep) bool {
	if ref.Source != "" && ref.Source != "git" {
		return true
	}
	host := func(h string) string {
		if h = strings.ToLower(strings.TrimSpace(h)); h == "" {
			return "github.com"
		}
		return h
	}
	return host(ref.Host) == host(locked.Host) && ref.Port == locked.Port && ref.ArtifactoryPrefix == locked.RegistryPrefix
}
