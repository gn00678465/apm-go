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

func TestRetiredInstructionFiles_Property_OnlyCurrentBundleInstalled(t *testing.T) {
	type oracleEntry struct {
		source    string
		canBreak  bool
		destByTgt map[string]string
	}
	oracle := []oracleEntry{
		{
			source:    "instructions/a.instructions.md",
			canBreak:  true,
			destByTgt: map[string]string{"claude": ".claude/rules/a.md", "antigravity": ".agents/rules/a.md"},
		},
		{
			source:    "instructions/a.md",
			destByTgt: map[string]string{"claude": ".claude/rules/a.md", "antigravity": ".agents/rules/a.md"},
		},
		{
			source:    "instructions/b.instructions.md",
			canBreak:  true,
			destByTgt: map[string]string{"claude": ".claude/rules/b.md", "antigravity": ".agents/rules/b.md"},
		},
		{
			source:    "instructions/sub/c.instructions.md",
			canBreak:  true,
			destByTgt: map[string]string{"claude": ".claude/rules/sub/c.md", "antigravity": ".agents/rules/sub/c.md"},
		},
		{
			source:    "instructions/sub/c.md",
			destByTgt: map[string]string{"claude": ".claude/rules/sub/c.md", "antigravity": ".agents/rules/sub/c.md"},
		},
		{
			source:    "instructions/plain.md",
			destByTgt: map[string]string{"claude": ".claude/rules/plain.md", "antigravity": ".agents/rules/plain.md"},
		},
		{
			source:    "instructions/raw.txt",
			destByTgt: map[string]string{"claude": ".claude/rules/raw.txt.md", "antigravity": ".agents/rules/raw.txt.md"},
		},
	}
	destLookup := map[string]map[string]string{}
	for _, e := range oracle {
		destLookup[e.source] = e.destByTgt
	}

	rng := rand.New(rand.NewSource(20261229))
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
	const (
		sharedBody = "SHARED\n"
		brokenBody = "---\napplyTo: **/*.go\n---\nBAD\n"
	)

	for trial := 0; trial < 80; trial++ {
		bundleFiles := map[string]string{}
		broken := map[string]bool{}
		var sortedSources []string
		for i, e := range oracle {
			if rng.Intn(3) == 0 {
				continue
			}
			sortedSources = append(sortedSources, e.source)
			mode := rng.Intn(3)
			switch {
			case mode == 0 && e.canBreak:
				bundleFiles[e.source] = brokenBody
				broken[e.source] = true
			case mode == 1:
				bundleFiles[e.source] = sharedBody
			default:
				bundleFiles[e.source] = "body-" + string(rune('0'+i)) + "\n"
			}
		}
		slices.Sort(sortedSources)
		bundleDir := instructionBundle(t, bundleFiles)

		var targets []string
		for _, tgt := range allTargets {
			if rng.Intn(2) == 0 {
				targets = append(targets, tgt)
			}
		}

		res := integrate(t, bundleDir, t.TempDir(), Options{}, targets...)

		var recorded []string
		for _, root := range []string{".claude", ".agents"} {
			for _, e := range oracle {
				if rng.Intn(2) == 0 {
					recorded = append(recorded, path.Join(root, e.source))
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

		expectedRuleFiles := map[string]bool{}
		var wantRetired, wantOther []string
		seenRetired := map[string]bool{}
		seenOther := map[string]bool{}
		for _, tgt := range targets {
			root, ok := retiredRoots[tgt]
			if !ok {
				continue
			}
			written := map[string]string{}
			succeeded := map[string]bool{}
			for _, src := range sortedSources {
				if broken[src] {
					continue
				}
				dest := destLookup[src][tgt]
				content := bundleFiles[src]
				if prev, exists := written[dest]; exists {
					if prev == content {
						succeeded[src] = true
					}
					continue
				}
				written[dest] = content
				succeeded[src] = true
				expectedRuleFiles[dest] = true
			}
			prefix := root + "/instructions/"
			for _, f := range recorded {
				if !strings.HasPrefix(f, prefix) {
					continue
				}
				rel := strings.TrimPrefix(f, root+"/")
				if _, inBundle := bundleFiles[rel]; inBundle {
					if succeeded[rel] && !seenRetired[f] {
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

		gotRuleFiles := map[string]bool{}
		for _, f := range res.Files {
			if strings.HasPrefix(f, ".claude/rules/") || strings.HasPrefix(f, ".agents/rules/") {
				gotRuleFiles[f] = true
			}
		}
		if len(gotRuleFiles) != len(expectedRuleFiles) {
			t.Fatalf("trial %d: targets=%v bundle=%v\ngot  rule files=%v\nwant rule files=%v",
				trial, targets, sortedSources, gotRuleFiles, expectedRuleFiles)
		}
		for f := range expectedRuleFiles {
			if !gotRuleFiles[f] {
				t.Fatalf("trial %d: missing expected rule file %s (got=%v)", trial, f, gotRuleFiles)
			}
		}

		gotRetired, gotOther := res.RetiredInstructionFiles(bundleDir, nil, targets, recorded)

		if !slices.Equal(gotRetired, wantRetired) {
			t.Fatalf("trial %d: targets=%v bundle=%v broken=%v recorded=%v\ngot  retired=%v\nwant retired=%v",
				trial, targets, sortedSources, broken, recorded, gotRetired, wantRetired)
		}
		if !slices.Equal(gotOther, wantOther) {
			t.Fatalf("trial %d: targets=%v bundle=%v broken=%v recorded=%v\ngot  other=%v\nwant other=%v",
				trial, targets, sortedSources, broken, recorded, gotOther, wantOther)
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
