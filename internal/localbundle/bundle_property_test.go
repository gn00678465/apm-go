package localbundle

import (
	"errors"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func expectedRulePath(root, rel string) string {
	tail := strings.TrimPrefix(rel, "instructions/")
	if stem, ok := strings.CutSuffix(tail, ".instructions.md"); ok {
		return path.Join(root, "rules", stem+".md")
	}
	return path.Join(root, "rules", strings.TrimSuffix(tail, ".md")+".md")
}

func TestRetiredInstructionFiles_Property_OnlyCurrentBundleInstalled(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	names := []string{
		"instructions/a.instructions.md",
		"instructions/b.instructions.md",
		"instructions/sub/c.instructions.md",
		"instructions/plain.md",
		"instructions/raw.txt",
	}
	allTargets := []string{"claude", "antigravity", "copilot", "codex", "opencode", "agent-skills"}
	retiredRoots := map[string]string{
		"claude":      ".claude",
		"antigravity": ".agents",
	}
	extraRecorded := []string{
		".claude/instructions/other1.instructions.md",
		".claude/instructions/sub/other2.md",
		".agents/instructions/other1.instructions.md",
		".claude/instructions-mine/keep.md",
		".agents/instructions-mine/keep.md",
		".claude/agents/x.md",
		".github/instructions/a.instructions.md",
	}

	for trial := 0; trial < 80; trial++ {
		bundleFiles := map[string]string{}
		bundleSet := map[string]bool{}
		for _, n := range names {
			if rng.Intn(2) == 0 {
				bundleFiles[n] = "body\n"
				bundleSet[n] = true
			}
		}
		bundleDir := instructionBundle(t, bundleFiles)

		var targets []string
		for _, tgt := range allTargets {
			if rng.Intn(2) == 0 {
				targets = append(targets, tgt)
			}
		}

		res := &IntegrateResult{Hashes: map[string]string{}}
		for _, tgt := range targets {
			root, ok := retiredRoots[tgt]
			if !ok {
				continue
			}
			for _, n := range names {
				if bundleSet[n] && rng.Intn(2) == 0 {
					res.Hashes[expectedRulePath(root, n)] = "sha256:installed"
				}
			}
		}

		var recorded []string
		for _, root := range []string{".claude", ".agents"} {
			for _, n := range names {
				if rng.Intn(2) == 0 {
					recorded = append(recorded, path.Join(root, n))
				}
			}
		}
		for _, ex := range extraRecorded {
			if rng.Intn(2) == 0 {
				recorded = append(recorded, ex)
			}
		}
		if len(recorded) > 0 && rng.Intn(3) == 0 {
			recorded = append(recorded, recorded[0])
		}

		var wantRetired, wantOther []string
		seenRetired := map[string]bool{}
		seenOther := map[string]bool{}
		for _, tgt := range targets {
			root, ok := retiredRoots[tgt]
			if !ok {
				continue
			}
			prefix := root + "/instructions/"
			for _, f := range recorded {
				if !strings.HasPrefix(f, prefix) {
					continue
				}
				rel := strings.TrimPrefix(f, root+"/")
				if bundleSet[rel] {
					if _, installed := res.Hashes[expectedRulePath(root, rel)]; installed && !seenRetired[f] {
						seenRetired[f] = true
						wantRetired = append(wantRetired, f)
					}
					continue
				}
				if !seenOther[f] {
					seenOther[f] = true
					wantOther = append(wantOther, f)
				}
			}
		}
		slices.Sort(wantRetired)
		slices.Sort(wantOther)

		gotRetired, gotOther := res.RetiredInstructionFiles(bundleDir, nil, targets, recorded)

		if !slices.Equal(gotRetired, wantRetired) {
			t.Fatalf("trial %d: targets=%v bundle=%v recorded=%v\ngot  retired=%v\nwant retired=%v",
				trial, targets, bundleSet, recorded, gotRetired, wantRetired)
		}
		if !slices.Equal(gotOther, wantOther) {
			t.Fatalf("trial %d: targets=%v bundle=%v recorded=%v\ngot  other=%v\nwant other=%v",
				trial, targets, bundleSet, recorded, gotOther, wantOther)
		}
		for _, f := range gotRetired {
			if slices.Contains(gotOther, f) {
				t.Fatalf("trial %d: %s appears in both retired and other", trial, f)
			}
		}
	}
}

func TestDetectLocalBundle_Property_LockfileClassification(t *testing.T) {
	type kind int
	const (
		kindMissing kind = iota
		kindValidNoPack
		kindValidPack
		kindInvalid
	)
	cases := []struct {
		name    string
		content string
		want    kind
	}{
		{"missing", "", kindMissing},
		{"no pack", "lockfile_version: '1'\ndependencies: []\n", kindValidNoPack},
		{"valid pack", "lockfile_version: '1'\ndependencies: []\npack:\n  format: claude\n  bundle_files: {}\n", kindValidPack},
		{"broken flow", "a: [b\n", kindInvalid},
		{"empty file", "", kindInvalid},
		{"blank lines", "\n  \n", kindInvalid},
		{"comment only", "# hello\n", kindInvalid},
		{"null root", "null\n", kindInvalid},
		{"list root", "- a\n- b\n", kindInvalid},
		{"int root", "42\n", kindInvalid},
		{"multi doc", "a: 1\n---\nb: 2\n", kindInvalid},
		{"anchor", "a: &r 1\nb: *r\n", kindInvalid},
		{"pack null", "lockfile_version: '1'\npack: null\n", kindInvalid},
		{"pack list", "lockfile_version: '1'\npack: [1, 2]\n", kindInvalid},
		{"pack string", "lockfile_version: '1'\npack: str\n", kindInvalid},
	}

	rng := rand.New(rand.NewSource(20261229))
	for i := 0; i < 60; i++ {
		tc := cases[rng.Intn(len(cases))]
		bundleDir := buildTestBundle(t)
		lockPath := filepath.Join(bundleDir, "apm.lock.yaml")
		if tc.want == kindMissing {
			if err := os.Remove(lockPath); err != nil {
				t.Fatal(err)
			}
		} else {
			mustWriteFile(t, lockPath, tc.content)
		}
		info, err := DetectLocalBundle(bundleDir)
		switch tc.want {
		case kindMissing:
			if err != nil || info == nil || info.HasLockfile || info.HasPackMeta {
				t.Fatalf("case %s: info=%+v err=%v", tc.name, info, err)
			}
		case kindValidNoPack:
			if err != nil || info == nil || !info.HasLockfile || info.HasPackMeta {
				t.Fatalf("case %s: info=%+v err=%v", tc.name, info, err)
			}
		case kindValidPack:
			if err != nil || info == nil || !info.HasLockfile || !info.HasPackMeta {
				t.Fatalf("case %s: info=%+v err=%v", tc.name, info, err)
			}
		case kindInvalid:
			var lockErr *LockfileError
			if !errors.As(err, &lockErr) || info != nil {
				t.Fatalf("case %s: info=%+v err=%v, want nil info and *LockfileError", tc.name, info, err)
			}
		}
	}
}
