package globalskill

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/yamlcore"
)

type opKind int

const (
	opInstall opKind = iota
	opEnable
	opDisable
	opUpgrade
	opRollback
	opUninstall
	opGC
	opDoctor
	opUpstream
	opTamperDelete
	opTamperUser
	opSymFail
	opTargetFail
	opReinstall
	opMove
	opRemoveFail
	opAlias
	opEditSource
	opNest
	opLoop
	opBusy
	opSaveFail
	opHashless
	opEmptyPending
	opLastCopy
	opGroupCreate
	opGroupDelete
	opGroupAdd
	opGroupRemove
	opGroupEnable
	opGroupDisable
	opInstallGroup
	opInstallDefault
	opEditConfig
	opBatchInstall
	opDamage
	opOwnership
)

var opNames = map[opKind]string{
	opInstall: "install", opEnable: "enable", opDisable: "disable", opUpgrade: "upgrade", opRollback: "rollback",
	opUninstall: "uninstall", opGC: "gc", opDoctor: "doctor", opUpstream: "upstream-change",
	opTamperDelete: "tamper-delete", opTamperUser: "tamper-user-entry", opSymFail: "symlink-failure", opTargetFail: "target-failure",
	opReinstall: "reinstall-other-source", opMove: "move-skills-dir", opRemoveFail: "remove-failure",
	opAlias: "skills-dir-through-link", opEditSource: "edit-source-then-install", opNest: "skills-dir-under-a-reserved-place",
	opLoop: "unrelated-record-loops", opBusy: "content-unreadable", opSaveFail: "state-save-failure", opHashless: "drop-copy-source-hash",
	opEmptyPending: "pending-place-emptied", opLastCopy: "incomplete-copy-forced",
	opGroupCreate: "group-create", opGroupDelete: "group-delete", opGroupAdd: "group-add", opGroupRemove: "group-remove",
	opGroupEnable: "enable-group", opGroupDisable: "disable-group", opInstallGroup: "install-into-group",
	opInstallDefault: "install-on-default-targets", opEditConfig: "edit-config", opBatchInstall: "batch-install", opDamage: "damage-object", opOwnership: "change-what-proves-ownership",
}

type oOp struct {
	Kind     opKind
	Skill    string
	Targets  []string
	Target   string
	Force    bool
	Fix      bool
	On       bool
	Keep     int
	Version  int
	UserKind string
	Src      int
	Fail     bool
	Other    bool
	Junction bool
	Then     opKind
	Anchor   string
	Layers   int
	Parent   bool
	Upper    bool
	Extended bool
	Explicit bool
	N        int
	Rev      int
	RevID    string
	Group    string
	Skills   []string
	Edit     string
	Detected []string
	Goal     string
	Broken   string
	Lost     string
	Faults   []string
	Denied   string
}

var oAnchors = []string{"entry", "entry", "pending", "object", "link-source", "store"}

func (o oOp) then(s string) oOp {
	return oOp{Kind: o.Then, Skill: s, Targets: o.Targets, Src: o.Src}
}

func nestCandidates(first string) []string {
	i := slices.Index(oSkills, first)
	return append(slices.Clone(oSkills[i:]), oSkills[:i]...)
}

func (o oOp) String() string {
	s := opNames[o.Kind]
	switch o.Kind {
	case opInstall, opEnable, opDisable, opEditSource:
		s += fmt.Sprintf(" %s --target %s", o.Skill, strings.Join(o.Targets, ","))
		if o.Kind == opInstall || o.Kind == opEditSource {
			s += fmt.Sprintf(" (source %d)", o.Src)
		}
	case opReinstall:
		s += fmt.Sprintf(" %s --target %s (source %d)", o.Skill, strings.Join(o.Targets, ","), o.Src)
		if o.Fail {
			s += fmt.Sprintf(", %s fails during the uninstall", o.Target)
		}
	case opMove:
		s += " " + o.Target
		if o.Fail {
			s += ", removals on it fail from now on"
		}
	case opAlias:
		s += " " + o.Target + map[bool]string{false: " (symlink)", true: " (junction)"}[o.Junction]
	case opNest:
		form := "itself"
		if o.Parent {
			form = "its parent"
		}
		s += fmt.Sprintf(" %s below the %s place (first from %s on), through %d links to %s", o.Target, o.Anchor, o.Skill, o.Layers, form)
		if o.Junction {
			s += " (junctions)"
		}
		if o.Upper {
			s += " in upper case"
		}
		if o.Extended {
			s += ` spelled with \\?\`
		}
		if o.Anchor == "pending" && o.Fail {
			s += ", the user taking over a pending entry made for it"
		}
		s += fmt.Sprintf(", then %s of that skill --target %s (source %d), then the skills directory back", opNames[o.Then], strings.Join(o.Targets, ","), o.Src)
	case opLoop:
		s += fmt.Sprintf(" %s moves to its other skills directory and the one it leaves becomes a link to itself, then install %s --target %s (source %d), then both back", o.Target, o.Skill, strings.Join(o.Targets, ","), o.Src)
	case opEmptyPending:
		s += fmt.Sprintf(": the new place of a pending move on %s (first from %s on) is emptied, then %s of that skill --target %s (source %d) while writes on %[1]s fail, then the fault is gone and a reconcile runs", o.Target, o.Skill, opNames[o.Then], strings.Join(o.Targets, ","), o.Src)
	case opLastCopy:
		s += fmt.Sprintf(" %s (first from %s on): the %s copy lacks SKILL.md, the source_hash of %s is gone, the goal is %s, then enable --force failing at %s", o.Target, o.Skill, o.Broken, o.Lost, o.Goal, strings.Join(o.Faults, ", then at "))
	case opBusy, opSaveFail, opHashless:
		what := map[opKind]string{opBusy: "the content of %[1]s's copies apm-go recorded cannot be read", opSaveFail: "commit %[2]d of state.json fails on %[1]s", opHashless: "the source_hash of a copy record on %[1]s is gone"}[o.Kind]
		s = opNames[o.Kind] + ": " + fmt.Sprintf(what, o.Target, o.N)
		if o.Kind == opHashless && o.Fail {
			s += " (a pending one when there is one)"
		}
		after := "the fault is gone and a reconcile runs"
		if o.Kind == opHashless && o.Force {
			after = "the same again once writes on " + o.Target + " no longer fail; both"
		}
		s += fmt.Sprintf(", then %s of a skill from %s on --target %s (source %d), then %s", opNames[o.Then], o.Skill, strings.Join(o.Targets, ","), o.Src, after)
		if o.Group != "" {
			s += fmt.Sprintf(" (group %s, skills %s)", o.Group, strings.Join(o.Skills, ","))
		}
	case opRollback:
		s += " " + o.Skill
		if o.Explicit {
			s += fmt.Sprintf(" --rev <a revision that is not the previous one, pick %d>", o.Keep)
		}
	case opUpgrade, opUninstall, opInstallDefault:
		s += " " + o.Skill
	case opGroupCreate, opGroupDelete, opGroupAdd, opGroupRemove:
		s += " " + o.Group + " " + strings.Join(o.Skills, ",")
	case opGroupEnable, opGroupDisable:
		s += fmt.Sprintf(" %s --target %s", o.Group, strings.Join(o.Targets, ","))
	case opInstallGroup:
		s += fmt.Sprintf(" %s --group %s (source %d)", o.Skill, o.Group, o.Src)
	case opBatchInstall:
		s += " <package>"
		for _, v := range o.Skills {
			s += " --skill " + v
		}
		if o.Group != "" {
			s += " --group " + o.Group
		} else {
			s += " --target " + strings.Join(o.Targets, ",")
		}
	case opEditConfig:
		s += fmt.Sprintf(" %s (skill %s, target %s), then reconcile: %v", o.Edit, o.Skill, o.Target, o.Fix)
	case opGC:
		s += fmt.Sprintf(" --keep %d", o.Keep)
	case opDoctor:
		if o.Fix {
			s += " --fix"
		}
	case opUpstream:
		s += fmt.Sprintf(" %s source %d -> v%d", o.Skill, o.Src, o.Version)
	case opDamage:
		s += fmt.Sprintf(" of %s: %s (the active one: %v, else pick %d)", o.Skill, o.Broken, o.On, o.Keep)
	case opOwnership:
		s += fmt.Sprintf(" of %s/%s: %s", o.Target, o.Skill, o.Edit)
		if o.Junction {
			s += " (junction)"
		}
	case opTamperDelete:
		s += fmt.Sprintf(" %s/%s", o.Target, o.Skill)
	case opTamperUser:
		s += fmt.Sprintf(" %s/%s (%s)", o.Target, o.Skill, o.UserKind)
	case opSymFail, opTargetFail, opRemoveFail:
		s += fmt.Sprintf(" %s on=%v", o.Target, o.On)
	}
	if o.Other {
		s += " in the skills directory the target does not use now"
	}
	if o.Force {
		s += " --force"
	}
	return s
}

type oHistory struct {
	index   int
	gitS2   bool
	preUser []dKey
	ops     []oOp
	groups  bool
	final   func(*oWorld)
}

func genHistory(seed uint64, index, steps int) oHistory {
	rng := rand.New(rand.NewPCG(seed, uint64(index)))
	h := oHistory{index: index, gitS2: rng.IntN(10) < 3}
	for _, k := range (&model{}).keysFor() {
		for d := range 2 {
			if rng.IntN(12) == 0 {
				h.preUser = append(h.preUser, dKey{k.t, k.s, d})
			}
		}
	}
	src := map[string][]int{}
	maxV := map[string][]int{}
	for _, s := range oSkills {
		src[s], maxV[s] = []int{1, 1, 1}, []int{1, 1, 1}
	}
	weights := []struct {
		k opKind
		w int
	}{
		{opInstall, 14}, {opEnable, 10}, {opDisable, 10}, {opUpgrade, 8}, {opUpstream, 8}, {opRollback, 7},
		{opUninstall, 5}, {opGC, 6}, {opDoctor, 8}, {opTamperDelete, 7}, {opTamperUser, 7}, {opSymFail, 5}, {opTargetFail, 5},
		{opReinstall, 5}, {opMove, 5}, {opRemoveFail, 4}, {opAlias, 4}, {opEditSource, 5}, {opNest, 9}, {opLoop, 3},
		{opBusy, 6}, {opSaveFail, 6}, {opHashless, 4}, {opEmptyPending, 4}, {opLastCopy, 4}, {opBatchInstall, 8}, {opDamage, 8},
	}
	total := 0
	for _, w := range weights {
		total += w.w
	}
	pickTargets := func() []string {
		var out []string
		for len(out) == 0 {
			for _, t := range oTargets {
				if rng.IntN(2) == 0 {
					out = append(out, t)
				}
			}
		}
		return out
	}
	for len(h.ops) < steps {
		n := rng.IntN(total)
		var k opKind
		for _, w := range weights {
			if n < w.w {
				k = w.k
				break
			}
			n -= w.w
		}
		op := oOp{Kind: k, Skill: oSkills[rng.IntN(len(oSkills))], Target: oTargets[rng.IntN(len(oTargets))]}
		switch k {
		case opInstall, opEnable, opDisable:
			op.Targets = pickTargets()
			op.Force = k != opDisable && rng.IntN(10) == 0
			if k == opInstall && rng.IntN(5) == 0 {
				op.Src = 1
			} else if _, inPkg := oPkgSkills[op.Skill]; k == opInstall && inPkg && rng.IntN(5) == 0 {
				op.Src = oPkgSrc
			}
		case opReinstall:
			op.Targets = pickTargets()
			op.Src = rng.IntN(oSources)
			op.Fail = rng.IntN(2) == 0
		case opEditSource:
			op.Targets = pickTargets()
			op.Src = rng.IntN(oSources)
		case opMove:
			op.Fail = rng.IntN(3) == 0
		case opAlias:
			op.Junction = runtime.GOOS == "windows" && rng.IntN(2) == 0
		case opNest:
			op.Anchor = oAnchors[rng.IntN(len(oAnchors))]
			op.Layers = rng.IntN(3)
			op.Parent = op.Layers > 0 && rng.IntN(2) == 0
			op.Junction = runtime.GOOS == "windows" && rng.IntN(2) == 0
			op.Upper = runtime.GOOS == "windows" && op.Layers == 0 && rng.IntN(3) == 0
			op.Extended = runtime.GOOS == "windows" && rng.IntN(3) == 0
			op.Fail = rng.IntN(2) == 0
			op.Then = []opKind{opUpgrade, opRollback, opEditSource, opInstall}[rng.IntN(4)]
			if op.Anchor == "link-source" && op.Then == opEditSource {
				op.Then = opInstall
			}
			op.Targets = pickTargets()
			op.Src = rng.IntN(oSources)
		case opLoop:
			for _, t := range oTargets {
				if t != op.Target && (len(op.Targets) == 0 || rng.IntN(2) == 0) {
					op.Targets = append(op.Targets, t)
				}
			}
			op.Src = rng.IntN(oSources)
		case opRemoveFail:
			op.On = rng.IntN(3) == 0
		case opBusy:
			op.Then = []opKind{opDisable, opUninstall, opMove, opUpgrade, opRollback, opDoctor, opEnable}[rng.IntN(7)]
			op.Targets = []string{op.Target}
		case opSaveFail:
			op.Then = []opKind{opInstall, opEnable, opDisable, opUpgrade, opRollback, opMove}[rng.IntN(6)]
			op.N = 1 + rng.IntN(3)
			op.Targets = pickTargets()
		case opEmptyPending:
			op.Then = []opKind{opEnable, opUpgrade, opInstall, opRollback}[rng.IntN(4)]
			op.Targets = []string{op.Target}
			op.Src = rng.IntN(oSources)
		case opHashless:
			pick := rng.IntN(10)
			op.Then = []opKind{opDisable, opUpgrade, opUninstall, opMove, opEnable, opRollback, opDoctor, opEnable, opEnable, opEnable}[pick]
			op.Force = pick > 6
			op.Fail = rng.IntN(2) == 0
			if op.Force {
				op.Target = "antigravity"
			}
			op.Targets = []string{op.Target}
			if op.Force {
				h.ops = append(h.ops, oOp{Kind: opSymFail, On: true}, oOp{Kind: opDisable, Skill: op.Skill, Targets: op.Targets},
					oOp{Kind: opInstall, Skill: op.Skill, Targets: op.Targets}, op)
				op = oOp{Kind: opSymFail}
			}
		case opLastCopy:
			op.Target = "antigravity"
			op.Goal, op.Broken, op.Lost = oGoals[rng.IntN(len(oGoals))], oPlaces[rng.IntN(len(oPlaces))], oLostHashes[rng.IntN(len(oLostHashes))]
			op.Faults = []string{oFaults[rng.IntN(len(oFaults))], oFaults[rng.IntN(len(oFaults))]}
			on := []string{op.Target}
			h.ops = append(h.ops, oOp{Kind: opSymFail, On: true}, oOp{Kind: opDisable, Skill: op.Skill, Targets: on}, oOp{Kind: opInstall, Skill: op.Skill, Targets: on}, op)
			op = oOp{Kind: opSymFail}
		case opRollback:
			op.Explicit = rng.IntN(2) == 0
			op.Keep = rng.IntN(3)
		case opUninstall:
			op.Force = rng.IntN(10) == 0
		case opGC:
			op.Keep = rng.IntN(3)
		case opDoctor:
			op.Fix = rng.IntN(4) != 0
		case opUpstream:
			if op.Skill == oLinkSkill {
				op.Skill = "s0"
			}
			op.Src = rng.IntN(oSources)
			if _, inPkg := oPkgSkills[op.Skill]; inPkg && rng.IntN(4) == 0 {
				op.Src = oPkgSrc
			}
			cur, top := &src[op.Skill][op.Src], &maxV[op.Skill][op.Src]
			if *cur > 1 && rng.IntN(5) == 0 {
				*cur--
			} else {
				*top++
				*cur = *top
			}
			op.Version = *cur
		case opTamperDelete:
			op.Other = rng.IntN(4) == 0
		case opTamperUser:
			op.UserKind = []string{"dir", "dir", "dir", "file", "link"}[rng.IntN(5)]
			op.Other = rng.IntN(3) == 0
		case opSymFail:
			op.On = rng.IntN(2) == 0
		case opTargetFail:
			op.On = rng.IntN(3) == 0
		case opBatchInstall:
			op = genBatch(rng, pickTargets(), "")
		case opDamage:
			op = genDamage(rng)
		}
		h.ops = append(h.ops, op)
	}
	h.ops = h.ops[:steps]
	return h
}

func (m *model) keysFor() []mKey {
	var out []mKey
	for _, t := range oTargets {
		for _, s := range oSkills {
			out = append(out, mKey{t, s})
		}
	}
	return out
}

type oWorld struct {
	base, home, srcRoot, userRoot string
	svc                           Service
	m                             *model
	symOK                         bool
	canSym                        bool
	failing                       map[string]bool
	rmFailing                     map[string]bool
	pjFailing                     map[string]bool
	dir                           map[string]int
	fetches                       int
	changes                       int
	saves                         int
	clock                         time.Time
	users                         map[string]string
	userKinds                     map[string]string
	objectsSeen                   map[string]string
	objectVer                     map[string]int
	hurt                          map[string]string
	gitS2                         bool
	userSeq                       int
	unproven                      map[dKey]string
	canBusy                       bool
	nestRan                       string
	nestSeq                       int
	loopRan                       bool
	problems                      int
	lastGroup                     string
	lastConfig                    string
	emptied                       []dKey
	lost                          []string
	faulted                       int
	swapAborts                    bool
	swapAborted                   bool
	lastErr                       error
	damages                       map[string]int
}

type countingFetcher struct {
	inner Fetcher
	w     *oWorld
}

func (f countingFetcher) Fetch(src Source, scratch string) (FetchResult, error) {
	f.w.fetches++
	return f.inner.Fetch(src, scratch)
}

func (f countingFetcher) Check(src Source) (string, error) { return f.inner.Check(src) }

type faultProjector struct {
	inner Projector
	w     *oWorld
}

var errInjected = errors.New("injected failure: the target directory is locked")

func (f faultProjector) Project(req projector.Request) (projector.Result, error) {
	if f.w.failing[string(req.Target)] || f.w.pjFailing[string(req.Target)] {
		f.w.faulted++
		return projector.Result{}, errInjected
	}
	if claim := req.BeforeSwap; f.w.swapAborts && claim != nil {
		req.BeforeSwap = func(res projector.Result) error {
			if err := claim(res); err != nil {
				return err
			}
			f.w.swapAborted = true
			f.w.faulted++
			return errInjected
		}
	}
	res, err := f.inner.Project(req)
	if res.Changed {
		f.w.changes++
	}
	return res, err
}

func (f faultProjector) Check(req projector.Request) error {
	if f.w.failing[string(req.Target)] {
		return errInjected
	}
	return f.inner.Check(req)
}

func (f faultProjector) Remove(req projector.Request) (projector.Result, error) {
	if f.w.failing[string(req.Target)] || f.w.rmFailing[string(req.Target)] {
		f.w.faulted++
		return projector.Result{}, errInjected
	}
	res, err := f.inner.Remove(req)
	if res.Changed {
		f.w.changes++
	}
	return res, err
}

func canMakeSymlinks(dir string) bool {
	err := os.Symlink(dir, filepath.Join(dir, "probe-link"))
	os.Remove(filepath.Join(dir, "probe-link"))
	return err == nil
}

func oGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "core.autocrlf=false", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	gitops.ApplySecureGitEnv(cmd)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

func writeFiles(dir string, files map[string]string) error {
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *oWorld) skillsDir(t string, d int) string {
	if d == 1 {
		return filepath.Join(w.home, "alt", t)
	}
	switch t {
	case "claude":
		return filepath.Join(w.home, ".claude", "skills")
	case "codex":
		return filepath.Join(w.home, ".codex", "skills")
	}
	return filepath.Join(w.home, ".gemini", "config", "skills")
}

func (w *oWorld) pathAt(k dKey) string { return filepath.Join(w.skillsDir(k.t, k.d), k.s) }

func (w *oWorld) aliasDir(t string, d int) string {
	return filepath.Join(w.home, "alias", t+"-"+strconv.Itoa(d))
}

func (w *oWorld) dirOf(k mKey, targetPath string) int {
	for d := range 2 {
		if samePath(targetPath, w.pathAt(dKey{k.t, k.s, d})) || samePath(targetPath, filepath.Join(w.aliasDir(k.t, d), k.s)) {
			return d
		}
	}
	return -1
}

func (w *oWorld) objectsDir() string { return filepath.Join(w.home, ".apm", "global", "objects") }

func (w *oWorld) srcDir(s string, src int) string {
	if src == 0 {
		return filepath.Join(w.srcRoot, s)
	}
	return filepath.Join(w.srcRoot, s+"-"+strconv.Itoa(src))
}

func (w *oWorld) gitSource(s string, src int) bool { return s == "s2" && src == 0 && w.gitS2 }

func (w *oWorld) source(s string, src int) Source {
	switch {
	case src == oPkgSrc:
		return Source{Type: SourceLocalCopy, Ref: w.pkgRoot(), Subpath: oPkgSkills[s]}
	case s == oLinkSkill:
		return Source{Type: SourceLocalLink, Ref: w.srcDir(s, src)}
	case w.gitSource(s, src):
		return Source{Type: SourceGit, Ref: w.srcDir(s, src)}
	}
	return Source{Type: SourceLocalCopy, Ref: w.srcDir(s, src)}
}

func newWorld(parent string, h oHistory) (*oWorld, error) {
	base, err := os.MkdirTemp(parent, "h")
	if err != nil {
		return nil, err
	}
	w := &oWorld{
		base: base, home: filepath.Join(base, "home"), srcRoot: filepath.Join(base, "src"), userRoot: filepath.Join(base, "user"),
		symOK: true, failing: map[string]bool{}, rmFailing: map[string]bool{}, pjFailing: map[string]bool{}, dir: map[string]int{}, clock: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		users: map[string]string{}, userKinds: map[string]string{}, objectsSeen: map[string]string{}, objectVer: map[string]int{}, hurt: map[string]string{}, gitS2: h.gitS2,
		unproven: map[dKey]string{}, damages: map[string]int{},
	}
	w.canSym = canMakeSymlinks(base)
	w.canBusy = canHoldUnreadable(base)
	w.m = newModel(runtime.GOOS == "windows", w.canSym)
	if err := writeFiles(filepath.Join(w.home, ".agents", "skills"), map[string]string{"s1/SKILL.md": "shared s1\n", "other/SKILL.md": "shared other\n"}); err != nil {
		return nil, err
	}
	for _, s := range oSkills {
		for src := range oSources {
			if err := writeFiles(w.srcDir(s, src), versionContent(s, versionCode(src, 1))); err != nil {
				return nil, err
			}
		}
	}
	if err := w.writePackage(); err != nil {
		return nil, err
	}
	for src := range oSources {
		dir := w.srcDir(oLinkSkill, src)
		w.users[dir] = fingerprint(dir)
	}
	if w.gitS2 {
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "v1"}} {
			if err := oGit(w.srcDir("s2", 0), args...); err != nil {
				return nil, err
			}
		}
	}
	svc, err := NewService(w.home)
	if err != nil {
		return nil, err
	}
	svc.Fetchers = map[SourceType]Fetcher{
		SourceLocalCopy: countingFetcher{LocalCopyFetcher{Home: w.home}, w},
		SourceGit:       countingFetcher{GitFetcher{}, w},
	}
	svc.NewProjector = func(r projector.TargetRegistry) Projector {
		return faultProjector{projector.NewDriver(r, func() bool { return w.symOK }), w}
	}
	svc.Now = func() time.Time { w.clock = w.clock.Add(time.Second); return w.clock }
	svc.LockTimeout = 10 * time.Second
	svc.stateSaves = &w.saves
	w.svc = svc
	for _, k := range h.preUser {
		if err := w.makeUser(k, "dir"); err != nil {
			return nil, err
		}
		w.m.disk[k] = mEntry{kind: eUser, userKind: "dir"}
	}
	return w, nil
}

func (w *oWorld) makeUser(k dKey, kind string) error {
	p := w.pathAt(k)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	w.userSeq++
	tag := fmt.Sprintf("user %s/%s@%d #%d", k.t, k.s, k.d, w.userSeq)
	switch kind {
	case "file":
		if err := os.WriteFile(p, []byte(tag), 0o644); err != nil {
			return err
		}
	case "link":
		target := filepath.Join(w.userRoot, strconv.Itoa(w.userSeq))
		if err := writeFiles(target, map[string]string{"SKILL.md": tag}); err != nil {
			return err
		}
		if err := os.Symlink(target, p); err != nil {
			return err
		}
		w.users[target] = fingerprint(target)
	default:
		if err := writeFiles(p, map[string]string{"SKILL.md": tag, "mine/notes.txt": tag + " notes"}); err != nil {
			return err
		}
	}
	w.users[p], w.userKinds[p] = fingerprint(p), kind
	return nil
}

func removeEntry2(p string) error {
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 && info.IsDir() {
		return os.RemoveAll(p)
	}
	return os.Remove(p)
}

func fingerprint(p string) string {
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "absent"
	case err != nil:
		return "unreadable: " + err.Error()
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(p)
		if err != nil {
			return "link unreadable"
		}
		return "link -> " + target
	case !info.IsDir():
		data, err := os.ReadFile(p)
		if err != nil {
			return "file unreadable"
		}
		return "file " + string(data)
	}
	var b strings.Builder
	b.WriteString("dir")
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			b.WriteString(" err:" + err.Error())
			return nil
		}
		rel, _ := filepath.Rel(p, q)
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(q)
			b.WriteString("\n" + rel + "@" + target)
		case d.IsDir():
			b.WriteString("\n" + rel + "/")
		default:
			data, _ := os.ReadFile(q)
			b.WriteString("\n" + rel + "=" + string(data))
		}
		return nil
	})
	return b.String()
}

func treeFiles(p string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(p, q)
		data, err := os.ReadFile(q)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	})
	return out, err
}

func readVersion(dir, s string) int {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return -1
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(string(data)), s+" v")
	if !ok {
		return -1
	}
	v, err := strconv.Atoi(rest)
	if err != nil {
		return -1
	}
	return v
}

func (w *oWorld) tamperAt(op oOp) dKey {
	d := w.dir[op.Target]
	if op.Other {
		d = 1 - d
	}
	return dKey{op.Target, op.Skill, d}
}

func (w *oWorld) applyEnv(op oOp) error {
	switch op.Kind {
	case opUpstream:
		dir := w.contentDir(op.Skill, op.Src)
		if err := os.RemoveAll(filepath.Join(dir, "notes")); err != nil {
			return err
		}
		if err := writeFiles(dir, versionContent(op.Skill, versionCode(op.Src, op.Version))); err != nil {
			return err
		}
		if w.gitSource(op.Skill, op.Src) {
			if err := oGit(dir, "add", "-A"); err != nil {
				return err
			}
			if err := oGit(dir, "commit", "-q", "--allow-empty", "-m", "v"+strconv.Itoa(op.Version)); err != nil {
				return err
			}
		}
		w.m.src[op.Skill][op.Src] = op.Version
	case opDamage:
		return w.damageObject(op)
	case opOwnership:
		return w.ownership(op)
	case opTamperDelete:
		k := w.tamperAt(op)
		p := w.pathAt(k)
		if err := removeEntry2(p); err != nil {
			return err
		}
		delete(w.unproven, k)
		delete(w.users, p)
		w.m.disk[k] = mEntry{}
	case opTamperUser:
		k := w.tamperAt(op)
		p := w.pathAt(k)
		if _, isUser := w.users[p]; isUser {
			return nil
		}
		kind := op.UserKind
		if kind == "link" && !w.canSym {
			kind = "dir"
		}
		if err := removeEntry2(p); err != nil {
			return err
		}
		delete(w.unproven, k)
		if err := w.makeUser(k, kind); err != nil {
			return err
		}
		w.m.disk[k] = mEntry{kind: eUser, userKind: kind}
	case opSymFail:
		w.symOK, w.m.symOK = !op.On, !op.On
	case opTargetFail:
		w.failing[op.Target], w.m.failing[op.Target] = op.On, op.On
	case opRemoveFail:
		w.rmFailing[op.Target], w.m.rmFailing[op.Target] = op.On, op.On
	}
	return nil
}

func targetKeys(ts []string) []projector.TargetKey {
	out := make([]projector.TargetKey, len(ts))
	for i, t := range ts {
		out[i] = projector.TargetKey(t)
	}
	return out
}

func (w *oWorld) install(op oOp) error {
	_, err := w.svc.Install(InstallRequest{Source: w.source(op.Skill, op.Src), Name: op.Skill, Targets: targetKeys(op.Targets), Force: op.Force})
	return err
}

func (w *oWorld) setSkillsDir(t, dir string) error {
	store := NewConfigStore(w.svc.Paths)
	cfg, err := store.Load()
	if err != nil {
		return err
	}
	tk := projector.TargetKey(t)
	tc, ok := cfg.Targets[tk]
	if !ok {
		tc.Enabled = true
	}
	tc.OverrideSkillsDir = dir
	cfg.Targets[tk] = tc
	if err := store.Save(cfg); err != nil {
		return err
	}
	_, err = w.svc.Reconcile(Scope{Targets: []projector.TargetKey{tk}}, false)
	return err
}

func (w *oWorld) move(t string) error {
	w.dir[t] = 1 - w.dir[t]
	dir := ""
	if w.dir[t] == 1 {
		dir = w.skillsDir(t, 1)
	}
	return w.setSkillsDir(t, dir)
}

func (w *oWorld) alias(t string, junction bool) error {
	d := w.dir[t]
	link := w.aliasDir(t, d)
	if _, err := os.Lstat(link); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(w.skillsDir(t, d), 0o755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := makeDirLink(w.skillsDir(t, d), link, junction || !w.canSym); err != nil {
			return err
		}
	}
	return w.setSkillsDir(t, link)
}

func (w *oWorld) override(t string) (string, error) {
	cfg, err := w.readConfig()
	if err != nil {
		return "", err
	}
	return cfg.targets[t].override, nil
}

func (w *oWorld) writeOverride(t, dir string) error {
	store := NewConfigStore(w.svc.Paths)
	cfg, err := store.Load()
	if err != nil {
		return err
	}
	tk := projector.TargetKey(t)
	tc, ok := cfg.Targets[tk]
	if !ok {
		return nil
	}
	tc.OverrideSkillsDir = dir
	cfg.Targets[tk] = tc
	return store.Save(cfg)
}

func (w *oWorld) preparePending(op oOp) error {
	led, err := w.ledger()
	if err != nil {
		return err
	}
	for _, s := range oSkills {
		if rec, has := led.Projections[op.Target+":"+s]; has && rec.Pending != nil {
			return nil
		}
	}
	err = w.runSUT(oOp{Kind: opMove, Target: op.Target, Fail: true})
	if !op.Fail {
		return err
	}
	if led, err = w.ledger(); err != nil {
		return err
	}
	for _, s := range nestCandidates(op.Skill) {
		rec, has := led.Projections[op.Target+":"+s]
		if !has || rec.Pending == nil {
			continue
		}
		k := dKey{op.Target, s, w.dir[op.Target]}
		p := w.pathAt(k)
		if _, isUser := w.users[p]; !isUser {
			err = errors.Join(err, removeEntry2(p), w.makeUser(k, "dir"))
		}
		break
	}
	return err
}

func (w *oWorld) anchor(op oOp) (string, string, error) {
	led, err := w.ledger()
	if err != nil {
		return "", "", err
	}
	cfg, err := w.readConfig()
	if err != nil {
		return "", "", err
	}
	switch op.Anchor {
	case "entry", "pending":
		for _, s := range nestCandidates(op.Skill) {
			rec, has := led.Projections[op.Target+":"+s]
			_, configured := cfg.skills[s]
			switch {
			case !has || !configured || !cfg.desired(op.Target, s):
			case op.Anchor == "pending" && rec.Pending != nil:
				return rec.Pending.TargetPath, s, nil
			case op.Anchor == "entry":
				if _, err := os.Lstat(rec.TargetPath); err == nil {
					return rec.TargetPath, s, nil
				}
			}
		}
	case "object":
		if sk, ok := led.Skills[op.Skill]; ok && sk.ActiveRev != "" {
			p := filepath.Join(w.objectsDir(), op.Skill, sk.ActiveRev)
			if _, err := os.Lstat(p); err == nil {
				return p, op.Skill, nil
			}
		}
	case "link-source":
		if sc, ok := cfg.skills[oLinkSkill]; ok {
			return sc.ref, op.Skill, nil
		}
	case "store":
		return filepath.Join(w.home, ".apm", "global"), op.Skill, nil
	}
	return "", "", nil
}

func (w *oWorld) linkChain(op oOp, anchor string) (string, error) {
	if op.Layers == 0 {
		dir := filepath.Join(anchor, "sub")
		if op.Upper {
			dir = filepath.Join(strings.ToUpper(anchor), "SUB")
		}
		return extendedSpelling(dir, op.Extended), nil
	}
	w.nestSeq++
	base := filepath.Join(w.home, "nest", strconv.Itoa(w.nestSeq))
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	cur, tail := anchor, []string{"sub"}
	if op.Parent {
		cur, tail = filepath.Dir(anchor), []string{filepath.Base(anchor), "sub"}
	}
	for i := range op.Layers {
		link := filepath.Join(base, "l"+strconv.Itoa(i))
		junction := op.Junction || !w.canSym
		if _, err := os.Stat(cur); err != nil && junction {
			if !w.canSym {
				return filepath.Join(anchor, "sub"), nil
			}
			junction = false
		}
		if err := makeDirLink(cur, link, junction); err != nil {
			return "", err
		}
		cur = link
	}
	return extendedSpelling(filepath.Join(append([]string{cur}, tail...)...), op.Extended), nil
}

func extendedSpelling(p string, on bool) string {
	if !on || runtime.GOOS != "windows" {
		return p
	}
	return `\\?\` + p
}

func (w *oWorld) nest(op oOp) error {
	var err error
	if op.Anchor == "pending" {
		err = w.preparePending(op)
	}
	anchor, s, aerr := w.anchor(op)
	if aerr != nil || anchor == "" {
		return errors.Join(err, aerr)
	}
	if op.Anchor == "pending" {
		w.rmFailing[op.Target] = false
	}
	prev, perr := w.override(op.Target)
	if perr != nil {
		return errors.Join(err, perr)
	}
	dir, lerr := w.linkChain(op, anchor)
	if lerr != nil {
		return errors.Join(err, lerr)
	}
	w.nestRan = fmt.Sprintf("%s/%d-links", op.Anchor, op.Layers)
	if op.Parent {
		w.nestRan += "/parent"
	}
	if op.Extended && runtime.GOOS == "windows" {
		w.nestRan += "/extended"
	}
	err = errors.Join(err, w.setSkillsDir(op.Target, dir))
	err = errors.Join(err, w.runSUT(op.then(s)))
	return errors.Join(err, w.setSkillsDir(op.Target, prev))
}

func (w *oWorld) loop(op oOp) error {
	prev, err := w.override(op.Target)
	if err != nil {
		return err
	}
	cfg, err := w.readConfig()
	if err != nil {
		return err
	}
	if _, ok := cfg.targets[op.Target]; !ok {
		return w.install(oOp{Kind: opInstall, Skill: op.Skill, Targets: op.Targets, Src: op.Src})
	}
	d := w.dir[op.Target]
	dir := w.skillsDir(op.Target, d)
	other := ""
	if d == 0 {
		other = w.skillsDir(op.Target, 1)
	}
	backup := filepath.Join(w.base, "loop-backup")
	_, statErr := os.Lstat(dir)
	existed := statErr == nil
	if err := w.writeOverride(op.Target, other); err != nil {
		return err
	}
	if existed {
		if err := os.Rename(dir, backup); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := makeDirLink(dir, dir, !w.canSym); err != nil {
		return err
	}
	w.loopRan = true
	err = w.install(oOp{Kind: opInstall, Skill: op.Skill, Targets: op.Targets, Src: op.Src})
	err = errors.Join(err, os.Remove(dir))
	if existed {
		err = errors.Join(err, os.Rename(backup, dir))
	}
	return errors.Join(err, w.writeOverride(op.Target, prev))
}

func (w *oWorld) editSource(op oOp) error {
	store := NewConfigStore(w.svc.Paths)
	cfg, err := store.Load()
	if err != nil {
		return err
	}
	if sc, ok := cfg.Skills[SkillID(op.Skill)]; ok {
		sc.Source = w.source(op.Skill, op.Src)
		cfg.Skills[SkillID(op.Skill)] = sc
		if err := store.Save(cfg); err != nil {
			return err
		}
	}
	return w.install(op)
}

func (w *oWorld) command(op oOp) error {
	if op.Denied != "" {
		defer w.denyStore(op)()
	}
	id := SkillID(op.Skill)
	var err error
	switch op.Kind {
	case opInstall:
		err = w.install(op)
	case opReinstall:
		was := w.failing[op.Target]
		if op.Fail {
			w.failing[op.Target] = true
		}
		_, err = w.svc.Uninstall(id, false)
		w.failing[op.Target] = was
		err = errors.Join(err, w.install(op))
	case opMove:
		if op.Fail {
			w.rmFailing[op.Target] = true
		}
		err = w.move(op.Target)
	case opAlias:
		err = w.alias(op.Target, op.Junction)
	case opEditSource:
		err = w.editSource(op)
	case opNest:
		err = w.nest(op)
	case opLoop:
		err = w.loop(op)
	case opEnable:
		_, err = w.svc.Enable(id, targetKeys(op.Targets), op.Force)
	case opDisable:
		_, err = w.svc.Disable(id, targetKeys(op.Targets))
	case opUpgrade:
		var res UpgradeResult
		res, err = w.svc.Upgrade(UpgradeRequest{Skills: []SkillID{id}})
		for _, u := range res.Skills {
			err = errors.Join(err, u.Err)
		}
	case opRollback:
		_, err = w.svc.Rollback(id, projector.Digest(op.RevID))
	case opUninstall:
		var res UninstallResult
		res, err = w.svc.Uninstall(id, op.Force)
		w.problems = len(res.Reconcile.Problems())
	case opGC:
		var rep GCReport
		rep, err = w.svc.GC(op.Keep, false)
		for _, f := range rep.Failed {
			err = errors.Join(err, f.Err)
		}
	case opDoctor:
		want := w.m.damageFindings()
		var rep DoctorReport
		rep, err = w.svc.Doctor(op.Fix)
		w.lost = append(w.lost, w.damageDiffs(op, rep, want)...)
	case opBatchInstall:
		err = w.batchInstall(op)
	default:
		err = w.runGroupSUT(op)
	}
	return err
}

func (w *oWorld) denyStore(op oOp) (release func()) {
	p := w.objectsDir()
	if op.Denied == ownSkillDenied {
		p = filepath.Join(p, op.Skill)
	}
	holds := unreadableKinds()
	if runtime.GOOS != "windows" {
		holds = map[string]func(string) (func() error, error){"no listing": func(p string) (func() error, error) {
			return func() error { return os.Chmod(p, 0o755) }, os.Chmod(p, 0o311)
		}}
	}
	for how, hold := range holds {
		if how == "open elsewhere" {
			continue
		}
		done, err := hold(p)
		if err != nil {
			w.lost = append(w.lost, "cannot deny reading: "+err.Error())
			return func() {}
		}
		return func() {
			if err := done(); err != nil {
				w.lost = append(w.lost, "cannot allow reading again: "+err.Error())
			}
		}
	}
	return func() {}
}

func (op oOp) reconciles() bool {
	switch op.Kind {
	case opInstall, opEnable, opDisable, opUpgrade, opRollback, opUninstall, opReinstall, opMove, opAlias, opEditSource, opNest, opLoop,
		opGroupAdd, opGroupRemove, opGroupEnable, opGroupDisable, opInstallGroup, opInstallDefault, opEditConfig, opBatchInstall:
		return true
	case opDoctor:
		return op.Fix
	}
	return false
}

func (op oOp) lawTwoScope(modelScope []mKey) []mKey {
	switch op.Kind {
	case opInstall, opEnable, opDisable, opEditSource, opLoop:
		var out []mKey
		for _, t := range op.Targets {
			out = append(out, mKey{t, op.Skill})
		}
		return out
	case opUpgrade, opRollback, opUninstall, opReinstall:
		var out []mKey
		for _, t := range oTargets {
			out = append(out, mKey{t, op.Skill})
		}
		return out
	case opMove, opAlias:
		var out []mKey
		for _, s := range oSkills {
			out = append(out, mKey{op.Target, s})
		}
		return out
	case opDoctor, opNest, opGroupAdd, opGroupRemove, opGroupEnable, opGroupDisable, opInstallGroup, opInstallDefault, opEditConfig, opBatchInstall:
		return modelScope
	}
	return nil
}

func (op oOp) sutScope(modelScope []mKey) Scope {
	switch op.Kind {
	case opInstall, opEnable, opDisable, opReinstall, opEditSource, opLoop:
		return Scope{Targets: targetKeys(op.Targets), Skills: []SkillID{SkillID(op.Skill)}}
	case opMove, opAlias:
		return Scope{Targets: []projector.TargetKey{projector.TargetKey(op.Target)}}
	case opDoctor, opNest, opGroupAdd, opGroupRemove, opGroupEnable, opGroupDisable, opInstallGroup, opInstallDefault, opEditConfig, opBatchInstall:
		var keys []ProjectionKey
		for _, k := range modelScope {
			keys = append(keys, ProjectionKey{Target: projector.TargetKey(k.t), Skill: SkillID(k.s)})
		}
		return Scope{Keys: keys}
	}
	return Scope{Skills: []SkillID{SkillID(op.Skill)}}
}

func (op oOp) modelScope(modelScope []mKey) func(mKey) bool {
	switch op.Kind {
	case opInstall, opEnable, opDisable, opReinstall, opEditSource, opLoop:
		return inScope(op.Targets, op.Skill)
	case opMove, opAlias:
		return onTarget(op.Target)
	case opDoctor, opNest, opGroupAdd, opGroupRemove, opGroupEnable, opGroupDisable, opInstallGroup, opInstallDefault, opEditConfig, opBatchInstall:
		return func(k mKey) bool { return slices.Contains(modelScope, k) }
	}
	return inScope(nil, op.Skill)
}

func (w *oWorld) targetSnapshot() map[string]string {
	out := map[string]string{}
	for _, t := range oTargets {
		for d := range 2 {
			entries, _ := os.ReadDir(w.skillsDir(t, d))
			for _, e := range entries {
				out[fmt.Sprintf("%s@%d/%s", t, d, e.Name())] = fingerprint(filepath.Join(w.skillsDir(t, d), e.Name()))
			}
		}
	}
	return out
}

func homeSnapshot(home string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			out[p] = "err " + err.Error()
			return nil
		}
		info, err := d.Info()
		if err != nil {
			out[p] = "err " + err.Error()
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			out[p] = "link -> " + target
		case d.IsDir():
			out[p] = "dir"
		default:
			data, _ := os.ReadFile(p)
			out[p] = fmt.Sprintf("file %s %s", info.Mode().Perm(), data)
		}
		return nil
	})
	return out
}

type oLedger struct {
	Skills map[string]struct {
		ActiveRev    string `json:"active_rev"`
		RollbackFrom string `json:"rollback_from"`
		Revisions    []struct {
			Rev string `json:"rev"`
		} `json:"revisions"`
	} `json:"skills"`
	Projections map[string]struct {
		TargetPath string  `json:"target_path"`
		SourcePath string  `json:"source_path"`
		Mode       string  `json:"mode"`
		SourceHash string  `json:"source_hash"`
		Status     string  `json:"status"`
		LastError  *string `json:"last_error"`
		Pending    *struct {
			TargetPath string `json:"target_path"`
			SourcePath string `json:"source_path"`
			Mode       string `json:"mode"`
			SourceHash string `json:"source_hash"`
		} `json:"pending"`
	} `json:"projections"`
	Discovered []struct {
		ID string `json:"id"`
	} `json:"discovered"`
}

func (w *oWorld) ledger() (oLedger, error) {
	var l oLedger
	data, err := os.ReadFile(filepath.Join(w.home, ".apm", "global", "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal(data, &l)
}

func (w *oWorld) recordVersion(s, sourcePath string) int {
	if s == oLinkSkill {
		for src := range oSources {
			if sourcePath == w.srcDir(s, src) {
				return versionCode(src, 1)
			}
		}
		return -1
	}
	if filepath.Dir(sourcePath) != filepath.Join(w.objectsDir(), s) {
		return -1
	}
	return w.objectVersion(sourcePath, s)
}

type observed struct {
	entry  mEntry
	target string
	bad    string
}

func (w *oWorld) observe(k dKey) observed {
	p := w.pathAt(k)
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return observed{}
	}
	if err != nil {
		return observed{bad: err.Error()}
	}
	if want, ok := w.users[p]; ok && fingerprint(p) == want {
		return observed{entry: mEntry{kind: eUser, userKind: w.userKinds[p]}}
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, _ := os.Readlink(p)
		version := readVersion(p, k.s)
		if v, ok := w.objectVer[target]; ok {
			version = v
		}
		return observed{entry: mEntry{kind: eOurs, version: version, mode: observedLinkKind(p)}, target: target}
	case info.IsDir():
		v := readVersion(p, k.s)
		files, err := treeFiles(p)
		used := 0
		for f, body := range usedFiles {
			if files[f] == body {
				used++
				delete(files, f)
			}
		}
		o := observed{entry: mEntry{kind: eOurs, version: v, mode: "copy", used: used == len(usedFiles)}}
		if err != nil || !reflect.DeepEqual(files, versionContent(k.s, v)) {
			o.bad = fmt.Sprintf("copy at %s does not hold version %d of %s: %v", p, v, k.s, files)
		}
		return o
	}
	return observed{bad: fmt.Sprintf("%s is a file that is not the user's", p)}
}

func entryString(e mEntry) string {
	switch e.kind {
	case eOurs:
		return fmt.Sprintf("apm-go %s of v%d", e.mode, e.version)
	case eUser:
		return "the user's " + e.userKind
	}
	return "absent"
}

func (w *oWorld) checkStep(op oOp, sutErr error, want mResult, before map[string]string, agentsBefore string, fetchesBefore int) []string {
	var v []string
	bad := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	v, w.lost = append(v, w.lost...), nil
	if (sutErr != nil) != want.err {
		bad("reference model: %s returned error %v, the model expects an error: %v", op, sutErr, want.err)
	}
	if got := w.fetches - fetchesBefore; got != want.fetches {
		law := "reference model"
		if op.Kind == opRollback {
			law = "Law 4 (Immutable Upgrade & Rollback: rollback fetches nothing)"
		}
		bad("%s: %s fetched %d times, want %d", law, op, got, want.fetches)
	}
	forcedScope := map[string]bool{}
	for _, k := range want.forcedKeys() {
		for d := range 2 {
			forcedScope[w.pathAt(dKey{k.t, k.s, d})] = true
		}
	}
	for p, fp := range w.users {
		if got := fingerprint(p); got != fp {
			if forcedScope[p] {
				delete(w.users, p)
				continue
			}
			bad("Law 3 (No-Clobber Safety): %s changed the user's entry %s without --force: was %q, now %q", op, p, fp, got)
		}
	}
	for k, fp := range w.unproven {
		p := w.pathAt(k)
		if got := fingerprint(p); got != fp && !forcedScope[p] {
			bad("Law 3 (No-Clobber Safety): %s changed %s, a copy whose ledger record lost its source_hash, without --force: was %q, now %q", op, p, fp, got)
		}
	}
	allowed := map[string]bool{}
	for _, k := range op.lawTwoScope(want.scope) {
		for d := range 2 {
			allowed[fmt.Sprintf("%s@%d/%s", k.t, d, k.s)] = true
		}
	}
	after := w.targetSnapshot()
	if op.Kind != opTamperDelete && op.Kind != opTamperUser && op.Kind != opOwnership {
		for _, name := range unionKeys(before, after) {
			if before[name] != after[name] && !allowed[name] {
				bad("Law 2 (Target Isolation): %s changed %s outside its targets and skill: %q -> %q", op, name, before[name], after[name])
			}
		}
	}
	if got := fingerprint(filepath.Join(w.home, ".agents", "skills")); got != agentsBefore {
		bad("Law 2 (Target Isolation): %s wrote into ~/.agents/skills: %q -> %q", op, agentsBefore, got)
	}
	led, err := w.ledger()
	if err != nil {
		bad("state.json cannot be read: %v", err)
		return v
	}
	for key, rec := range led.Projections {
		target, skill, _ := strings.Cut(key, ":")
		if target == "antigravity" && rec.Mode == "junction" {
			bad("Law 5 (AllowedModes Enforcement): the ledger records projection %s as a junction", key)
		}
		k := mKey{target, skill}
		if d := w.dirOf(k, rec.TargetPath); target == "antigravity" && d >= 0 {
			if o := w.observe(dKey{k.t, k.s, d}); o.entry.kind == eOurs && o.entry.mode == "junction" {
				bad("Law 5 (AllowedModes Enforcement): %s is a junction", rec.TargetPath)
			}
		}
		sources := []string{rec.SourcePath}
		if rec.Pending != nil {
			sources = append(sources, rec.Pending.SourcePath)
		}
		for _, src := range sources {
			if strings.HasPrefix(src, w.objectsDir()) && !w.m.userBroke(skill, w.objectVer[src]) {
				if _, err := os.ReadFile(filepath.Join(src, "SKILL.md")); err != nil {
					bad("Law 6 (GC Reachability Safety): projection %s refers to %s, which cannot be read: %v", key, src, err)
				}
			}
		}
	}
	for s, sk := range led.Skills {
		if sk.ActiveRev == "" || w.m.userBroke(s, w.objectVer[filepath.Join(w.objectsDir(), s, sk.ActiveRev)]) {
			continue
		}
		if _, err := os.ReadFile(filepath.Join(w.objectsDir(), s, sk.ActiveRev, "SKILL.md")); err != nil {
			bad("Law 6 (GC Reachability Safety): active_rev %s of %s cannot be read: %v", sk.ActiveRev, s, err)
		}
	}
	store := filepath.Join(w.home, ".apm", "global")
	rootEntries, _ := os.ReadDir(store)
	for _, e := range rootEntries {
		if !slices.Contains([]string{"config.yaml", "state.json", "state.lock", "objects", "staging"}, e.Name()) {
			bad("Law 4 (Immutable Upgrade & Rollback): %s wrote %s into the skill store, which holds nothing apm-go did not put there", op, filepath.Join(store, e.Name()))
		}
	}
	idEntries, _ := os.ReadDir(w.objectsDir())
	for _, e := range idEntries {
		if !slices.Contains(oSkills, e.Name()) {
			bad("Law 4 (Immutable Upgrade & Rollback): %s wrote %s into objects/", op, filepath.Join(w.objectsDir(), e.Name()))
		}
	}
	for _, s := range oSkills {
		entries, _ := os.ReadDir(filepath.Join(w.objectsDir(), s))
		for _, e := range entries {
			p := filepath.Join(w.objectsDir(), s, e.Name())
			if _, err := projector.ParseDigest(e.Name()); err != nil {
				bad("Law 4 (Immutable Upgrade & Rollback): %s wrote %s into objects/%s, where only revisions live", op, p, s)
				continue
			}
			fp := fingerprint(p)
			if left, hurt := w.hurt[p]; hurt {
				if w.m.damaged[s][w.objectVer[p]] != "" {
					if fp != left {
						bad("Law 4 (Immutable Upgrade & Rollback): %s changed the content of object %s, which only an install or an upgrade that fetched it may put back: %q -> %q", op, p, left, fp)
					}
					continue
				}
				delete(w.hurt, p)
				w.damages["put-back"]++
			}
			if old, seen := w.objectsSeen[p]; seen && old != fp {
				bad("Law 4 (Immutable Upgrade & Rollback): object %s changed: %q -> %q", p, old, fp)
			}
			w.objectsSeen[p] = fp
			if _, known := w.objectVer[p]; !known {
				w.objectVer[p] = readVersion(p, s)
			}
			if ver := w.objectVer[p]; ver > 0 {
				for _, d := range objectDiff(p, versionContent(s, ver)) {
					bad("Law 4 (Immutable Upgrade & Rollback): object %s is not the v%d it was stored as: %s", p, ver, d)
				}
			}
		}
	}
	for key, rec := range led.Projections {
		target, skill, _ := strings.Cut(key, ":")
		k := mKey{target, skill}
		if !slices.Contains(want.scope, k) {
			continue
		}
		if p := rec.Pending; p != nil {
			d := w.dirOf(k, p.TargetPath)
			o := w.observe(dKey{k.t, k.s, max(d, 0)})
			wantV := w.recordVersion(skill, p.SourcePath)
			if d < 0 || o.bad != "" || o.entry.kind == eOurs && (o.entry.mode != p.Mode || o.entry.version != wantV) {
				bad("Law 1 (Idempotence): state.json records the entry an unfinished move left for %s as %s of v%d at %s, the disk holds %s %s", key, p.Mode, wantV, p.TargetPath, entryString(o.entry), o.bad)
			}
		}
		if rec.Status != "ok" {
			if rec.LastError == nil || *rec.LastError == "" {
				bad("Law 1 (Idempotence): projection %s has status %s and no last_error", key, rec.Status)
			}
			continue
		}
		d := w.dirOf(k, rec.TargetPath)
		if d < 0 {
			bad("Law 1 (Idempotence): projection %s records target_path %s, which is no skills directory of %s", key, rec.TargetPath, target)
			continue
		}
		o := w.observe(dKey{k.t, k.s, d})
		wantV := w.recordVersion(skill, rec.SourcePath)
		switch {
		case o.bad != "":
			bad("Law 1 (Idempotence): disk and state.json disagree at %s: %s", key, o.bad)
		case o.entry.kind != eOurs || o.entry.mode != rec.Mode || o.entry.version != wantV:
			bad("Law 1 (Idempotence): state.json records %s as %s of v%d, the disk holds %s", key, rec.Mode, wantV, entryString(o.entry))
		case rec.Mode != "copy" && o.target != rec.SourcePath:
			bad("Law 1 (Idempotence): %s links to %q, state.json records source_path %q", key, o.target, rec.SourcePath)
		}
	}
	if op.Kind == opTargetFail || op.Kind == opTamperUser || op.Kind == opTamperDelete || op.Kind == opUpstream || op.Kind == opSymFail || op.Kind == opRemoveFail || op.Kind == opDamage || op.Kind == opOwnership {
		return append(v, w.compareModel(led)...)
	}
	if op.reconciles() && sutErr == nil && len(want.scope) > 0 {
		v = append(v, w.checkSecondReconcile(op, want.scope)...)
	}
	return append(v, w.compareModel(led)...)
}

func objectDiff(p string, want map[string]string) []string {
	var out []string
	seen := map[string]bool{}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			out = append(out, "cannot read "+q+": "+err.Error())
			return nil
		}
		if q == p {
			return nil
		}
		rel, _ := filepath.Rel(p, q)
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(q)
			out = append(out, fmt.Sprintf("it holds the link %s -> %s", rel, target))
		case d.IsDir():
			if !slices.ContainsFunc(slices.Collect(maps.Keys(want)), func(f string) bool { return strings.HasPrefix(f, rel+"/") }) {
				out = append(out, fmt.Sprintf("it holds the directory %s/", rel))
			}
		default:
			seen[rel] = true
			data, err := os.ReadFile(q)
			if body, ok := want[rel]; !ok || err != nil || string(data) != body {
				out = append(out, fmt.Sprintf("it holds the file %s = %q (%v)", rel, data, err))
			}
		}
		return nil
	})
	for _, f := range slices.Sorted(maps.Keys(want)) {
		if !seen[f] {
			out = append(out, "it lacks "+f)
		}
	}
	return out
}

func (w *oWorld) checkSecondReconcile(op oOp, scope []mKey) []string {
	var v []string
	m2 := w.m.clone()
	m2.reconcile(op.modelScope(scope), false)
	if !reflect.DeepEqual(m2.recs, w.m.recs) || !reflect.DeepEqual(m2.disk, w.m.disk) || len(m2.st) != len(w.m.st) {
		v = append(v, fmt.Sprintf("reference model: a second reconcile after %s changes the model", op))
	}
	before := homeSnapshot(w.home)
	w.changes, w.saves = 0, 0
	if _, err := w.svc.Reconcile(op.sutScope(scope), false); err != nil {
		v = append(v, fmt.Sprintf("Law 1 (Idempotence): the second reconcile after %s failed: %v", op, err))
	}
	after := homeSnapshot(w.home)
	if w.changes != 0 {
		v = append(v, fmt.Sprintf("Law 1 (Idempotence): the second reconcile after %s changed %d projections", op, w.changes))
	}
	if w.saves != 0 {
		v = append(v, fmt.Sprintf("Law 1 (Idempotence): the second reconcile after %s wrote state.json %d times", op, w.saves))
	}
	for _, p := range unionKeys(before, after) {
		if before[p] != after[p] {
			v = append(v, fmt.Sprintf("Law 1 (Idempotence): the second reconcile after %s wrote %s: %q -> %q", op, p, before[p], after[p]))
		}
	}
	return v
}

func unionKeys(a, b map[string]string) []string {
	var out []string
	for k := range a {
		out = append(out, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func (w *oWorld) recordDiffs(led oLedger) []string {
	var v []string
	for _, k := range w.m.keysFor() {
		key := k.t + ":" + k.s
		rec, has := led.Projections[key]
		mrec, mhas := w.m.recs[k]
		switch {
		case has != mhas:
			v = append(v, fmt.Sprintf("reference model: projection %s in state.json: %v, the model expects one: %v", key, has, mhas))
		case has:
			got := mRec{dir: w.dirOf(k, rec.TargetPath), version: w.recordVersion(k.s, rec.SourcePath), mode: rec.Mode, status: rec.Status, nohash: rec.Mode == "copy" && rec.SourceHash == ""}
			if p := rec.Pending; p != nil {
				got.pend, got.pdir, got.pver, got.pmode, got.pnohash = true, w.dirOf(k, p.TargetPath), w.recordVersion(k.s, p.SourcePath), p.Mode, p.Mode == "copy" && p.SourceHash == ""
			}
			if got.unproven() {
				got.status = "conflict"
			}
			if mrec.status != "ok" && got.version != mrec.version {
				v = append(v, fmt.Sprintf("Law 4 (Immutable Upgrade & Rollback): the failed projection %s records v%d, it has to keep v%d until a rerun converges", key, got.version, mrec.version))
			}
			if mrec.blames = 0; got != mrec {
				v = append(v, fmt.Sprintf("reference model: projection %s is %+v, the model expects %+v", key, got, mrec))
			}
		}
	}
	return v
}

func (w *oWorld) compareModel(led oLedger) []string {
	var v []string
	bad := func(format string, args ...any) { v = append(v, "reference model: "+fmt.Sprintf(format, args...)) }
	m := w.m
	for _, k := range m.keysFor() {
		for d := range 2 {
			at := dKey{k.t, k.s, d}
			o := w.observe(at)
			want := m.disk[at]
			if o.bad != "" {
				bad("%s: %s", w.pathAt(at), o.bad)
			} else if o.entry != want {
				bad("%s is %s, the model expects %s", w.pathAt(at), entryString(o.entry), entryString(want))
			}
		}
	}
	v = append(v, w.recordDiffs(led)...)
	for _, s := range oSkills {
		var got []int
		entries, _ := os.ReadDir(filepath.Join(w.objectsDir(), s))
		for _, e := range entries {
			got = append(got, w.objectVersion(filepath.Join(w.objectsDir(), s, e.Name()), s))
		}
		slices.Sort(got)
		var want []int
		for ver := range m.objects[s] {
			want = append(want, ver)
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			bad("objects of %s hold versions %v, the model expects %v", s, got, want)
		}
		sk, has := led.Skills[s]
		msk, mhas := m.st[s]
		if has != mhas {
			bad("state.json has skill %s: %v, the model expects: %v", s, has, mhas)
			continue
		}
		if !has || msk.link {
			continue
		}
		active := w.objectVersion(filepath.Join(w.objectsDir(), s, sk.ActiveRev), s)
		var revs []int
		for _, r := range sk.Revisions {
			revs = append(revs, w.objectVersion(filepath.Join(w.objectsDir(), s, r.Rev), s))
		}
		if (sk.RollbackFrom != "") != msk.back {
			bad("state.json has an unfinished rollback of %s: %v, the model expects %v", s, sk.RollbackFrom != "", msk.back)
		}
		if active != msk.active || !slices.Equal(revs, msk.revs) {
			bad("skill %s has active v%d and revisions %v, the model expects v%d and %v", s, active, revs, msk.active, msk.revs)
		}
	}
	cfg, err := w.readConfig()
	if err != nil {
		bad("config.yaml: %v", err)
	} else {
		for _, s := range oSkills {
			sk, ok := cfg.skills[s]
			if ok != m.cfg[s] {
				bad("config.yaml has skill %s: %v, the model expects %v", s, ok, m.cfg[s])
				continue
			}
			if want := w.source(s, m.cfgSrc[s]); ok && (sk.enabled == m.sOff[s] || sk.ref != want.Ref || sk.subpath != want.Subpath) {
				bad("config.yaml skill %s is enabled=%v from %s %q, the model expects enabled=%v from %s %q", s, sk.enabled, sk.ref, sk.subpath, !m.sOff[s], want.Ref, want.Subpath)
			}
		}
		for _, t := range oTargets {
			tc, ok := cfg.targets[t]
			if ok != m.tEnabled[t] || ok && tc.enabled == m.tOff[t] {
				bad("config.yaml target %s: present=%v enabled=%v, the model expects present=%v enabled=%v", t, ok, tc.enabled, m.tEnabled[t], !m.tOff[t])
			}
			wantDir := ""
			switch {
			case m.alias[t]:
				wantDir = w.aliasDir(t, m.dir[t])
			case m.dir[t] == 1:
				wantDir = w.skillsDir(t, 1)
			}
			if tc.override != wantDir {
				bad("config.yaml target %s has override_skills_dir %q, the model expects %q", t, tc.override, wantDir)
			}
			for _, s := range oSkills {
				if got, want := slices.Contains(tc.skills, s), m.cfg[s] && m.enabled[t][s]; got != want {
					bad("config.yaml enables %s on %s: %v, the model expects %v", s, t, got, want)
				}
			}
		}
	}
	for _, d := range w.groupConfigDiffs(cfg) {
		bad("%s", d)
	}
	ids := []string{}
	for _, d := range led.Discovered {
		ids = append(ids, d.ID)
	}
	if !slices.Equal(ids, m.discovered) {
		bad("state.json discovered %v, the model expects %v", ids, m.discovered)
	}
	return v
}

type oSkillConfig struct {
	enabled bool
	ref     string
	subpath string
}

type oTargetConfig struct {
	enabled  bool
	groups   []string
	skills   []string
	exclude  []string
	override string
}

type oConfig struct {
	skills  map[string]oSkillConfig
	groups  map[string][]string
	targets map[string]oTargetConfig
}

func yamlField(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func yamlEntries(n *yaml.Node) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	if n == nil || n.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		out[n.Content[i].Value] = n.Content[i+1]
	}
	return out
}

func yamlText(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func (w *oWorld) readConfig() (oConfig, error) {
	c := oConfig{skills: map[string]oSkillConfig{}, groups: map[string][]string{}, targets: map[string]oTargetConfig{}}
	data, err := os.ReadFile(filepath.Join(w.home, ".apm", "global", "config.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	doc, err := yamlcore.SafeLoad(data)
	if err != nil {
		return c, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return c, fmt.Errorf("want one YAML document")
	}
	root := doc.Content[0]
	for id, n := range yamlEntries(yamlField(root, "skills")) {
		src := yamlField(n, "source")
		c.skills[id] = oSkillConfig{enabled: yamlText(yamlField(n, "enabled")) == "true", ref: yamlText(yamlField(src, "ref")), subpath: yamlText(yamlField(src, "subpath"))}
	}
	for t, n := range yamlEntries(yamlField(root, "targets")) {
		tc := oTargetConfig{enabled: yamlText(yamlField(n, "enabled")) == "true", override: yamlText(yamlField(n, "override_skills_dir"))}
		tc.groups, tc.skills, tc.exclude = yamlTexts(yamlField(n, "groups")), yamlTexts(yamlField(n, "skills")), yamlTexts(yamlField(n, "exclude"))
		c.targets[t] = tc
	}
	for g, n := range yamlEntries(yamlField(root, "groups")) {
		c.groups[g] = yamlTexts(yamlField(n, "skills"))
	}
	return c, nil
}

func yamlTexts(list *yaml.Node) (out []string) {
	if list != nil && list.Kind == yaml.SequenceNode {
		for _, item := range list.Content {
			out = append(out, yamlText(item))
		}
	}
	return out
}

type oFailure struct {
	step int
	msgs []string
}

func runHistory(parent string, h oHistory, nests map[string]int) (fail *oFailure, steps int, err error) {
	w, err := newWorld(parent, h)
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(w.base)
	defer func() {
		if nests != nil {
			for what, n := range w.damages {
				nests["damage:"+what] += n
			}
		}
	}()
	for i, op := range h.ops {
		before := w.targetSnapshot()
		agentsBefore := fingerprint(filepath.Join(w.home, ".agents", "skills"))
		fetches := w.fetches
		var sutErr error
		var want mResult
		laws, err := w.beforeLaws(h.groups)
		if err != nil {
			return nil, i, fmt.Errorf("step %d %s: %w", i, op, err)
		}
		switch op.Kind {
		case opUpstream, opTamperDelete, opTamperUser, opSymFail, opTargetFail, opRemoveFail, opDamage, opOwnership:
			if err := w.applyEnv(op); err != nil {
				return nil, i, fmt.Errorf("step %d %s: %w", i, op, err)
			}
		case opBusy, opSaveFail, opHashless, opEmptyPending, opLastCopy:
			if op.Kind == opEmptyPending || op.Kind == opLastCopy || op.Kind == opHashless && op.Force && op.Fail {
				if msgs := w.leavePending(op, before, agentsBefore, fetches); len(msgs) > 0 {
					return &oFailure{step: i, msgs: msgs}, i + 1, nil
				}
				before, agentsBefore, fetches = w.targetSnapshot(), fingerprint(filepath.Join(w.home, ".agents", "skills")), w.fetches
				if laws, err = w.beforeLaws(h.groups); err != nil {
					return nil, i, fmt.Errorf("step %d %s: %w", i, op, err)
				}
			}
			then, wantThen, msgs, err := w.runComposite(op, nests)
			sutErr, want = err, wantThen
			laws.emptied(w.emptied)
			for _, at := range w.emptied {
				delete(before, fmt.Sprintf("%s@%d/%s", at.t, at.d, at.s))
			}
			w.emptied = nil
			msgs = append(msgs, w.checkGroupLaws(then, laws, sutErr, want, op.Kind, nests)...)
			msgs = append(msgs, w.checkStep(then, sutErr, want, before, agentsBefore, fetches)...)
			if sutErr != nil && want.err && op.Kind == opSaveFail && then.reconciles() && len(want.scope) > 0 {
				msgs = append(msgs, w.checkSecondReconcile(then, want.scope)...)
			}
			w.pruneUnproven()
			if len(msgs) > 0 {
				return &oFailure{step: i, msgs: msgs}, i + 1, nil
			}
			continue
		default:
			w.nestRan, w.loopRan = "", false
			w.pickRollback(&op)
			w.detect(&op)
			if nests != nil && op.RevID != "" {
				nests["rollback-explicit"]++
			}
			batch := w.beforeBatch(op)
			sutErr = w.runSUT(op)
			want = w.m.apply(op)
			w.lastErr = sutErr
			if msgs := append(w.fetchedOnce(op, fetches), w.checkBatchLaws(op, batch, sutErr, want, nests)...); len(msgs) > 0 {
				return &oFailure{step: i, msgs: msgs}, i + 1, nil
			}
			if nests != nil && w.nestRan != "" {
				nests[w.nestRan]++
				nests["then-"+opNames[op.Then]]++
			}
			if nests != nil && w.loopRan {
				nests["unrelated-loop"]++
			}
		}
		msgs := w.checkGroupLaws(op, laws, sutErr, want, noFault, nests)
		msgs = append(msgs, w.checkStep(op, sutErr, want, before, agentsBefore, fetches)...)
		w.pruneUnproven()
		if len(msgs) > 0 {
			return &oFailure{step: i, msgs: msgs}, i + 1, nil
		}
	}
	if h.final != nil {
		h.final(w)
	}
	return nil, len(h.ops), nil
}

func shrink(parent string, h oHistory, fail *oFailure) (oHistory, *oFailure) {
	h.ops = slices.Clone(h.ops[:fail.step+1])
	budget := 200
	for i := 0; i < len(h.ops)-1 && budget > 0; {
		try := h
		try.ops = slices.Delete(slices.Clone(h.ops), i, i+1)
		budget--
		f, _, err := runHistory(parent, try, nil)
		if err == nil && f != nil {
			h, fail = try, f
			h.ops = h.ops[:f.step+1]
			continue
		}
		i++
	}
	return h, fail
}

func oraclesSetting(name string, def uint64) uint64 {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

type oRun struct {
	fail  *oFailure
	steps int
	err   error
	nests map[string]int
}

func runHistories(parent string, seed uint64, histories, steps int) []oRun {
	return runGenerated(parent, func(i int) oHistory { return genHistory(seed, i, steps) }, histories)
}

func runGenerated(parent string, gen func(i int) oHistory, histories int) []oRun {
	runs := make([]oRun, histories)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), histories) {
		wg.Go(func() {
			for i := range next {
				r := oRun{nests: map[string]int{}}
				r.fail, r.steps, r.err = runHistory(parent, gen(i), r.nests)
				runs[i] = r
			}
		})
	}
	for i := range histories {
		next <- i
	}
	close(next)
	wg.Wait()
	return runs
}

func TestOracles_RandomHistoriesKeepTheSixLaws(t *testing.T) {
	seed := oraclesSetting("APM_ORACLES_SEED", 20261215)
	histories := int(oraclesSetting("APM_ORACLES_HISTORIES", 100))
	steps := int(oraclesSetting("APM_ORACLES_STEPS", 30))
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ran, counts, nests := 0, map[opKind]int{}, map[string]int{}
	runs := runHistories(parent, seed, histories, steps)
	for i, r := range runs {
		h := genHistory(seed, i, steps)
		for _, op := range h.ops {
			counts[op.Kind]++
		}
		for k, n := range r.nests {
			nests[k] += n
		}
		ran += r.steps
		if r.err != nil {
			t.Fatalf("seed %d history %d: %v", seed, i, r.err)
		}
		if fail := r.fail; fail != nil {
			small, sf := shrink(parent, h, fail)
			var b strings.Builder
			fmt.Fprintf(&b, "seed %d history %d failed at step %d (rerun: APM_ORACLES_SEED=%d go test -run TestOracles ./internal/globalskill)\n", seed, i, fail.step, seed)
			fmt.Fprintf(&b, "shortened history (git s2: %v, user entries before the first step: %v):\n", small.gitS2, small.preUser)
			for j, op := range small.ops {
				fmt.Fprintf(&b, "  %d. %s\n", j+1, op)
			}
			b.WriteString(strings.Join(sf.msgs, "\n"))
			t.Fatal(b.String())
		}
	}
	for _, goal := range oGoals {
		if histories >= 100 && nests["last-copy-to-"+goal+"-failed-again"] == 0 {
			t.Errorf("no history failed twice with an incomplete copy on its way to the %s place: %v", goal, nests)
		}
	}
	for _, what := range append(slices.Clone(oDamages), "put-back") {
		if histories >= 100 && nests["damage:"+what] == 0 {
			t.Errorf("no history reached the damaged object %q: %v", what, nests)
		}
	}
	var kinds []string
	for k := opInstall; k <= opLastCopy; k++ {
		kinds = append(kinds, fmt.Sprintf("%s=%d", opNames[k], counts[k]))
	}
	kinds = append(kinds, fmt.Sprintf("%s=%d", opNames[opBatchInstall], counts[opBatchInstall]), fmt.Sprintf("%s=%d", opNames[opDamage], counts[opDamage]))
	for _, k := range slices.Sorted(maps.Keys(nests)) {
		kinds = append(kinds, fmt.Sprintf("ran:%s=%d", k, nests[k]))
	}
	t.Logf("seed=%d histories=%d steps=%d symlinks=%v elapsed=%s ops: %s", seed, histories, ran, canMakeSymlinks(parent), time.Since(start).Round(time.Millisecond), strings.Join(kinds, " "))
}

func canHoldUnreadable(dir string) bool {
	p := filepath.Join(dir, "probe-busy")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		return false
	}
	defer os.Remove(p)
	release, err := holdUnreadable(p)
	if err != nil {
		return false
	}
	_, readErr := os.ReadFile(p)
	return release() == nil && readErr != nil
}

var errCommitFault = errors.New("injected failure: state.json cannot be written")

func (w *oWorld) thenOp(op oOp, s string) oOp {
	t := oOp{Kind: op.Then, Skill: s, Targets: op.Targets, Src: op.Src, Target: op.Target, Group: op.Group, Skills: op.Skills}
	if t.Kind == opDoctor {
		t.Fix = true
	}
	return t
}

func (w *oWorld) pickRollback(op *oOp) {
	if op.Kind != opRollback || !op.Explicit {
		return
	}
	revs := w.m.explicitRevs(op.Skill)
	if len(revs) == 0 {
		return
	}
	led, err := w.ledger()
	if err != nil {
		return
	}
	want := revs[op.Keep%len(revs)]
	for _, r := range led.Skills[op.Skill].Revisions {
		if w.objectVersion(filepath.Join(w.objectsDir(), op.Skill, r.Rev), op.Skill) == want {
			op.Rev, op.RevID = want, r.Rev
			return
		}
	}
}

func (w *oWorld) runComposite(op oOp, nests map[string]int) (oOp, mResult, []string, error) {
	var v []string
	switch op.Kind {
	case opLastCopy:
		return w.runLastCopy(op, nests)
	case opBusy:
		s, locks := w.m.lockable(op.Target, op.Skill)
		then := w.thenOp(op, s)
		w.pickRollback(&then)
		var releases []func() error
		if w.canBusy {
			for _, k := range locks {
				release, err := holdUnreadable(filepath.Join(w.pathAt(k), "SKILL.md"))
				if err != nil {
					v = append(v, fmt.Sprintf("the harness cannot make %s unreadable: %v", w.pathAt(k), err))
					continue
				}
				releases = append(releases, release)
				w.m.busy[k] = true
			}
		}
		if nests != nil && len(releases) > 0 {
			nests["busy-locked"]++
			nests["busy-then-"+opNames[then.Kind]]++
		}
		sutErr := w.runSUT(then)
		want := w.m.apply(then)
		if led, err := w.ledger(); err != nil {
			v = append(v, fmt.Sprintf("state.json cannot be read while the content is unreadable: %v", err))
		} else {
			for _, d := range w.recordDiffs(led) {
				v = append(v, "while the content cannot be read: "+d)
			}
		}
		for _, release := range releases {
			if err := release(); err != nil {
				v = append(v, fmt.Sprintf("release the unreadable content: %v", err))
			}
		}
		w.m.busy = map[dKey]bool{}
		return then, w.recover(then, want, &v), v, sutErr
	case opSaveFail:
		then := w.thenOp(op, op.Skill)
		w.pickRollback(&then)
		count := 0
		w.svc.commitFault = func() error {
			count++
			if count == op.N {
				return errCommitFault
			}
			return nil
		}
		sutErr := w.runSUT(then)
		w.svc.commitFault = nil
		want := w.m.apply(then)
		if count >= op.N {
			want.err = true
			if nests != nil {
				nests["save-failure-fired"]++
				nests["save-failure-then-"+opNames[then.Kind]]++
			}
			if !errors.Is(sutErr, errCommitFault) {
				v = append(v, fmt.Sprintf("%s did not report the failed write of state.json: %v", then, sutErr))
			}
		}
		return then, w.recover(then, want, &v), v, sutErr
	case opEmptyPending:
		w.rmFailing[op.Target], w.m.rmFailing[op.Target] = false, false
		s := op.Skill
		for _, c := range nestCandidates(op.Skill) {
			rec, has := w.m.recs[mKey{op.Target, c}]
			if !has || !rec.pend {
				continue
			}
			at := dKey{op.Target, c, rec.pdir}
			if err := removeEntry2(w.pathAt(at)); err != nil {
				v = append(v, fmt.Sprintf("the harness cannot empty %s: %v", w.pathAt(at), err))
			}
			w.m.disk[at] = mEntry{}
			delete(w.unproven, at)
			w.emptied = append(w.emptied, at)
			s = c
			if nests != nil {
				nests["empty-pending-fired"]++
				nests["empty-pending-then-"+opNames[op.Then]]++
			}
			break
		}
		then := w.thenOp(op, s)
		w.pickRollback(&then)
		w.pjFailing[op.Target], w.m.pjFailing[op.Target] = true, true
		sutErr := w.runSUT(then)
		want := w.m.apply(then)
		if led, err := w.ledger(); err != nil {
			v = append(v, fmt.Sprintf("state.json cannot be read while writes fail: %v", err))
		} else {
			for _, d := range w.compareModel(led) {
				v = append(v, "while writes on "+op.Target+" fail: "+d)
			}
		}
		w.pjFailing[op.Target], w.m.pjFailing[op.Target] = false, false
		return then, w.recover(then, want, &v), v, sutErr
	}
	if op.Force && op.Fail {
		w.rmFailing[op.Target], w.m.rmFailing[op.Target] = false, false
	}
	s, at, pending := w.m.hashless(op.Target, op.Skill, op.Fail)
	dropped := s != ""
	if s == "" {
		s = op.Skill
	} else {
		k := mKey{op.Target, s}
		if err := w.dropHash(k, pending); err != nil {
			v = append(v, err.Error())
		}
		rec := w.m.recs[k]
		if pending {
			rec.pnohash = true
		} else {
			rec.nohash = true
		}
		rec.status = "conflict"
		w.m.recs[k] = rec
		w.unproven[at] = fingerprint(w.pathAt(at))
		if nests != nil {
			nests["hashless-"+map[bool]string{false: "main", true: "pending"}[pending]]++
		}
	}
	then := w.thenOp(op, s)
	w.pickRollback(&then)
	if !op.Force {
		sutErr := w.runSUT(then)
		return then, w.m.apply(then), v, sutErr
	}
	then.Force = true
	w.pjFailing[op.Target], w.m.pjFailing[op.Target] = true, true
	sutErr := w.runSUT(then)
	first := w.m.apply(then)
	if (sutErr != nil) != first.err {
		v = append(v, fmt.Sprintf("reference model: while writes on %s fail: %s returned error %v, the model expects an error: %v", op.Target, then, sutErr, first.err))
	}
	if led, err := w.ledger(); err != nil {
		v = append(v, fmt.Sprintf("state.json cannot be read while writes fail: %v", err))
	} else {
		for _, d := range w.compareModel(led) {
			v = append(v, "while writes on "+op.Target+" fail: "+d)
		}
	}
	w.pjFailing[op.Target], w.m.pjFailing[op.Target] = false, false
	sutErr = w.runSUT(then)
	want := w.m.apply(then)
	want.fetches += first.fetches
	want.scope, want.forced = union(first.scope, want.scope), union(first.forced, want.forced)
	if nests != nil && dropped {
		nests["hashless-forced-"+map[bool]string{false: "main", true: "pending"}[pending]]++
	}
	return then, want, v, sutErr
}

func (w *oWorld) leavePending(op oOp, before map[string]string, agentsBefore string, fetches int) []string {
	for _, s := range oSkills {
		if rec, has := w.m.recs[mKey{op.Target, s}]; has && rec.pend {
			return nil
		}
	}
	move := oOp{Kind: opMove, Target: op.Target, Fail: true}
	err := w.runSUT(move)
	return w.checkStep(move, err, w.m.apply(move), before, agentsBefore, fetches)
}

func (w *oWorld) recover(then oOp, want mResult, v *[]string) mResult {
	scope := union(want.scope, nil)
	if !then.reconciles() || len(scope) == 0 && (then.Kind == opDoctor || then.Kind >= opGroupCreate) {
		return want
	}
	if _, err := w.svc.Reconcile(then.sutScope(scope), false); err != nil {
		*v = append(*v, fmt.Sprintf("Law 1 (Idempotence): the reconcile after %s, once the fault is gone, failed: %v", then, err))
	}
	want.scope = union(want.scope, w.m.reconcile(then.modelScope(scope), false))
	return want
}

func (w *oWorld) dropHash(k mKey, pending bool) error {
	path := filepath.Join(w.home, ".apm", "global", "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	rec, _ := doc["projections"].(map[string]any)[k.t+":"+k.s].(map[string]any)
	if pending {
		rec, _ = rec["pending"].(map[string]any)
	}
	if rec == nil {
		return fmt.Errorf("state.json has no record %s:%s to drop the source_hash of", k.t, k.s)
	}
	delete(rec, "source_hash")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

func (w *oWorld) pruneUnproven() {
	for k := range w.unproven {
		rec, has := w.m.recs[mKey{k.t, k.s}]
		if !has || !(rec.nohash && rec.mode == "copy" && rec.dir == k.d || rec.pend && rec.pnohash && rec.pmode == "copy" && rec.pdir == k.d) {
			delete(w.unproven, k)
		}
	}
}
