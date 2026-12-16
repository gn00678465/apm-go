package projector

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

type modeWorld struct {
	canSymlink, symlinkFails, junctionFails bool
}

func (w modeWorld) available(m Mode) bool {
	switch m {
	case ModeSymlink:
		return w.canSymlink && !w.symlinkFails
	case ModeJunction:
		return runtime.GOOS == "windows" && !w.junctionFails
	}
	return true
}

type ledger struct {
	mode    Mode
	version int
	hash    Digest
}

func modelAllowed(target TargetKey) []Mode {
	if target == TargetAntigravity {
		return []Mode{ModeSymlink, ModeCopy}
	}
	return []Mode{ModeSymlink, ModeJunction, ModeCopy}
}

func modelProject(target TargetKey, w modeWorld, prev *ledger, version int) (Mode, bool) {
	allowed := modelAllowed(target)
	if prev != nil && prev.version == version && slices.Contains(allowed, prev.mode) {
		return prev.mode, false
	}
	for _, m := range allowed {
		if w.available(m) {
			return m, true
		}
	}
	return "", true
}

func TestDriver_Property_ModesFollowTheTargetAndNeverJunctionForAntigravity(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261215, 21))
	for history := range 120 {
		target := TargetKeys()[rng.IntN(3)]
		home := testHome(t)
		sources := []string{
			skillSource(t, home, "v0", map[string]string{"SKILL.md": "v0", "a/b.md": "b0"}),
			skillSource(t, home, "v1", map[string]string{"SKILL.md": "v1"}),
		}
		dir, _ := mustRegistry(t, home).SkillsDir(target)
		dst := filepath.Join(dir, "demo")
		var prev *ledger
		if runtime.GOOS == "windows" && rng.IntN(3) == 0 {
			version := rng.IntN(2)
			makeJunction(t, sources[version], dst)
			prev = &ledger{mode: ModeJunction, version: version}
		}
		for step := range 1 + rng.IntN(6) {
			w := modeWorld{canSymlink: rng.IntN(2) == 0, symlinkFails: rng.IntN(4) == 0, junctionFails: rng.IntN(4) == 0}
			version := rng.IntN(2)
			label := fmt.Sprintf("history %d step %d: %s %+v version %d after %+v", history, step, target, w, version, prev)
			junctionCalls := 0
			d := NewDriver(mustRegistry(t, home), func() bool { return w.canSymlink })
			if w.symlinkFails {
				d.symlink = func(string, string) error { return errors.New("injected symlink failure") }
			}
			d.junction = func(target, link string) error {
				junctionCalls++
				if w.junctionFails {
					return errors.New("injected junction failure")
				}
				return createJunction(target, link)
			}
			var policy ReplacePolicy = NoClobber{}
			if prev != nil {
				policy = Recorded{Mode: prev.mode, SourceHash: prev.hash, SourcePath: sources[prev.version]}
			}
			wantMode, wantChanged := modelProject(target, w, prev, version)
			res, err := d.Project(Request{Target: target, Name: "demo", Source: sources[version], Policy: policy})
			if err != nil {
				t.Fatalf("%s: Project = %v", label, err)
			}
			if res.Mode != wantMode || res.Changed != wantChanged {
				t.Fatalf("%s: Project = mode %s changed %v, want mode %s changed %v", label, res.Mode, res.Changed, wantMode, wantChanged)
			}
			if target == TargetAntigravity && (res.Mode == ModeJunction || junctionCalls > 0) {
				t.Fatalf("%s: antigravity got mode %s after %d junction attempts; its modes are symlink and copy", label, res.Mode, junctionCalls)
			}
			if got := lstatKind(t, dst); got != wantKind(res.Mode) {
				t.Fatalf("%s: on disk %s, result mode %s", label, got, res.Mode)
			}
			real, err := filepath.EvalSymlinks(dst)
			if err != nil {
				t.Fatalf("%s: %v", label, err)
			}
			assertTree(t, real, readTree(t, sources[version]))
			if _, err := os.Lstat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
				t.Fatalf("%s: ~/.agents exists", label)
			}
			assertNoStaging(t, dir)
			hash := res.SourceHash
			if res.Mode != ModeCopy {
				hash = ""
			}
			prev = &ledger{mode: res.Mode, version: version, hash: hash}
		}
	}
}
