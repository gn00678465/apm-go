package main

import (
	"strings"
	"testing"
)

// Issue #46: a bucket with a failed deploy is not cleaned in that run, so the
// lock must keep its old paths and hashes for a later run to clean.

const (
	failedBucketAgent     = "---\nname: a\ndescription: d\n---\nbody\n"
	failedBucketSkill     = "---\nname: s2\ndescription: d\n---\nskill\n"
	failedBucketSkillFile = "  - .claude/skills/s2/SKILL.md\n"
	failedBucketSkillHash = "    .claude/skills/s2/SKILL.md: sha256:bcf0e3e2cbe39bf16f0ecd4168bff95026cb0d894fdf1b9802085f7e24f263b6\n"
	failedBucketUserFile  = "x\n"
)

// A copy deploy leaves the copy of a removed source on disk, so its record
// has to stay in the lock through the failed run as well.
func TestInstall_FailedBucket_CopyDeployLockKeepsPathThenCleaned(t *testing.T) {
	staleCleanupProject(t, staleCleanupClaudeManifest, map[string]string{
		".apm/agents/a.md":        failedBucketAgent,
		".apm/skills/s2/SKILL.md": failedBucketSkill,
	})
	staleCleanupInstall(t, "")
	staleCleanupRemove(t, ".claude/agents/a.md")
	blockDeployOf(t, ".claude/agents/a.md")
	staleCleanupRemove(t, ".apm/skills/s2/SKILL.md")
	staleCleanupRemove(t, ".apm/skills/s2")

	failed := staleCleanupInstall(t, "")

	if !strings.Contains(failed, "deploy a to claude failed") {
		t.Fatalf("precondition: the agent deploy did not fail:\n%s", failed)
	}
	if lock := readLockfile(t); !staleCleanupContains(lock.LocalDeployedFiles, ".claude/skills/s2/SKILL.md") ||
		lock.LocalDeployedHashes[".claude/skills/s2/SKILL.md"] != "sha256:bcf0e3e2cbe39bf16f0ecd4168bff95026cb0d894fdf1b9802085f7e24f263b6" {
		t.Errorf("local_deployed_files lost .claude/skills/s2/SKILL.md or its hash: %v %v", lock.LocalDeployedFiles, lock.LocalDeployedHashes)
	}
	assertStaleCleanupExists(t, true, ".claude/skills/s2/SKILL.md")

	staleCleanupRemove(t, ".claude/agents/a.md")
	fixed := staleCleanupInstall(t, "")

	assertStaleCleanupExists(t, false, ".claude/skills/s2/SKILL.md")
	if lock := readLockfile(t); staleCleanupContains(lock.LocalDeployedFiles, ".claude/skills/s2/SKILL.md") {
		t.Errorf("local_deployed_files still lists .claude/skills/s2/SKILL.md: %v", lock.LocalDeployedFiles)
	}
	if !strings.Contains(fixed, "Cleaned 2 stale files from <local .apm/>\n  - .claude/skills/s2\n  - .claude/skills/s2/SKILL.md\n") {
		t.Errorf("missing cleaned line:\n%s", fixed)
	}
}
