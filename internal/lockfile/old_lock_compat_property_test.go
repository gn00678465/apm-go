package lockfile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
)

func TestProperty_ParseLockfile_RejectsUnsupportedVersionsWithGuidance(t *testing.T) {
	supported := map[string]bool{"1": true, "2": true}
	versions := []string{"0", "1", "2", "3", "4", "5", "10", "99", "4.0", "v4", "abc", " 1", "1 "}
	rng := rand.New(rand.NewSource(144))
	const alphabet = "0123456789abcdefv."
	for i := 0; i < 60; i++ {
		n := 1 + rng.Intn(4)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		versions = append(versions, b.String())
	}

	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	for _, ci := range []string{"", "1"} {
		t.Setenv("CI", ci)
		for _, v := range versions {
			doc, err := yamlcore.SafeLoad([]byte(fmt.Sprintf("lockfile_version: %q\ndependencies: []\n", v)))
			if err != nil {
				t.Fatalf("version %q: SafeLoad failed: %v", v, err)
			}
			lf, err := ParseLockfile(doc)
			if supported[v] {
				if err != nil {
					t.Errorf("CI=%q version %q: expected acceptance, got error %v", ci, v, err)
				} else if lf.Version != v {
					t.Errorf("CI=%q version %q: parsed version = %q", ci, v, lf.Version)
				}
				continue
			}
			if err == nil {
				t.Errorf("CI=%q version %q: expected rejection, got nil", ci, v)
				continue
			}
			msg := err.Error()
			for _, want := range []string{
				v,
				"supported versions: 1, 2",
				"delete apm.lock.yaml",
				"apm-go install",
				"apm.yml",
				"unpinned or branch-tracking",
				"pinned commits are lost",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("CI=%q version %q: error %q missing %q", ci, v, msg, want)
				}
			}
			if strings.Contains(msg, "upgrade your tool") {
				t.Errorf("CI=%q version %q: error %q still contains misleading upgrade hint", ci, v, msg)
			}
			hasCINote := strings.Contains(msg, "where the environment variable CI is not set")
			if ci == "1" && !hasCINote {
				t.Errorf("CI=1 version %q: error %q missing CI note", v, msg)
			}
			if ci == "" && hasCINote {
				t.Errorf("CI empty version %q: error %q unexpectedly contains CI note", v, msg)
			}
		}
	}
}

func independentNormalizePath(p string) string {
	s := strings.ReplaceAll(p, "\\", "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	parts := strings.Split(s, "/")
	var stack []string
	for _, part := range parts {
		switch part {
		case "", ".":
		case "..":
			if len(stack) > 0 && stack[len(stack)-1] != ".." {
				stack = stack[:len(stack)-1]
			} else if !strings.HasPrefix(s, "/") {
				stack = append(stack, part)
			}
		default:
			stack = append(stack, part)
		}
	}
	if strings.HasPrefix(s, "/") {
		return "/" + strings.Join(stack, "/")
	}
	if len(stack) == 0 {
		return "."
	}
	return strings.Join(stack, "/")
}

func independentNormalizeDigest(raw string) string {
	if strings.HasPrefix(raw, "sha256:") || strings.HasPrefix(raw, "sha384:") || strings.HasPrefix(raw, "sha512:") {
		return raw
	}
	if len(raw) == 64 && !strings.Contains(raw, ":") {
		return "sha256:" + raw
	}
	return raw
}

func independentConflicts(lock *Lockfile) map[string]bool {
	observed := map[string][]string{}
	add := func(m map[string]string) {
		for p, h := range m {
			if strings.HasSuffix(p, "/") {
				continue
			}
			norm := independentNormalizePath(p)
			d := independentNormalizeDigest(h)
			if !slices.Contains(observed[norm], d) {
				observed[norm] = append(observed[norm], d)
			}
		}
	}
	for _, dep := range lock.Dependencies {
		add(dep.DeployedHashes)
	}
	add(lock.LocalDeployedHashes)
	out := map[string]bool{}
	for p, digests := range observed {
		if len(digests) > 1 {
			out[p] = true
		}
	}
	return out
}

func digestForContent(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestProperty_ConflictingDeployedHashes_IndependentModel(t *testing.T) {
	rng := rand.New(rand.NewSource(143))
	pathVariants := [][]string{
		{".codex/hooks.json", "./.codex/hooks.json", `.codex\hooks.json`},
		{".claude/settings.json", "./.claude/settings.json"},
		{".agents/hooks.json", "./.agents//hooks.json"},
		{".github/hooks/a.json"},
		{".codex/hooks.json/"},
	}
	hexA := digestForContent("hook-a")
	hexB := digestForContent("hook-b")
	hexC := digestForContent("hook-c")
	digests := []string{
		"sha256:" + hexA,
		hexA,
		"sha256:" + hexB,
		"sha256:" + strings.ToUpper(hexB),
		"sha512:" + hexA,
		"sha256:" + hexC,
		"malformed-hash",
	}

	for trial := 0; trial < 200; trial++ {
		depCount := rng.Intn(5)
		deps := make([]LockedDep, depCount)
		for i := 0; i < depCount; i++ {
			entries := rng.Intn(4)
			hashes := map[string]string{}
			for j := 0; j < entries; j++ {
				group := pathVariants[rng.Intn(len(pathVariants))]
				p := group[rng.Intn(len(group))]
				hashes[p] = digests[rng.Intn(len(digests))]
			}
			deps[i] = LockedDep{
				RepoURL:        fmt.Sprintf("org/pkg-%d", i),
				DeployedHashes: hashes,
			}
		}
		var local map[string]string
		if rng.Intn(2) == 0 {
			local = map[string]string{}
			entries := rng.Intn(3)
			for j := 0; j < entries; j++ {
				group := pathVariants[rng.Intn(len(pathVariants))]
				p := group[rng.Intn(len(group))]
				local[p] = digests[rng.Intn(len(digests))]
			}
		}
		lf := &Lockfile{Dependencies: deps, LocalDeployedHashes: local}
		want := independentConflicts(lf)
		got1 := ConflictingDeployedHashes(lf)
		got2 := ConflictingDeployedHashes(lf)
		if !maps.Equal(got1, want) {
			t.Fatalf("trial %d: got %v, want %v (lock=%+v)", trial, got1, want, lf)
		}
		if !maps.Equal(got1, got2) {
			t.Fatalf("trial %d: non-idempotent result %v vs %v", trial, got1, got2)
		}

		shuffled := slices.Clone(deps)
		rng.Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})
		lfShuffled := &Lockfile{Dependencies: shuffled, LocalDeployedHashes: maps.Clone(local)}
		gotShuffled := ConflictingDeployedHashes(lfShuffled)
		if !maps.Equal(gotShuffled, want) {
			t.Fatalf("trial %d: order-dependent result %v vs %v", trial, gotShuffled, want)
		}
	}

	if got := ConflictingDeployedHashes(nil); len(got) != 0 {
		t.Fatalf("nil lockfile reported conflicts: %v", got)
	}

	single := &Lockfile{
		Dependencies: []LockedDep{{
			RepoURL:        "org/only",
			DeployedHashes: map[string]string{".codex/hooks.json": "sha256:" + hexA},
		}},
	}
	if got := ConflictingDeployedHashes(single); len(got) != 0 {
		t.Fatalf("single dependency reported conflicts: %v", got)
	}
}

func TestProperty_ConflictingSharedHook_AlwaysViolatesVerifyDeployedState(t *testing.T) {
	hexA := digestForContent("one")
	hexB := digestForContent("two")
	lock := &Lockfile{
		Dependencies: []LockedDep{
			{RepoURL: "_local/one", DeployedHashes: map[string]string{".codex/hooks.json": "sha256:" + hexA}},
			{RepoURL: "_local/two", DeployedHashes: map[string]string{".codex/hooks.json": "sha256:" + hexB}},
		},
	}
	if !ConflictingDeployedHashes(lock)[".codex/hooks.json"] {
		t.Fatal("expected conflict for .codex/hooks.json")
	}
	for _, tc := range []struct {
		name    string
		content string
		missing bool
	}{
		{"matches first", "one", false},
		{"matches second", "two", false},
		{"matches neither", "other", false},
		{"missing", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if !tc.missing {
				p := filepath.Join(dir, ".codex", "hooks.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			viol := VerifyDeployedState(lock, dir)
			if len(viol) == 0 {
				t.Fatalf("expected violation for %s", tc.name)
			}
		})
	}
}
