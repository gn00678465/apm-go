package globalskill

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	oPkgSrc  = oSources
	oPkgTwin = "skills/s1"
	lawBatch = "Law 12 (Batch Skill Selection Atomicity, Single-Fetch Consistency & Scoped Force)"
)

var oPkgSkills = map[string]string{"s0": "skills/s0", "s1": ".apm/skills/s1", "s2": "s2"}

func (w *oWorld) pkgRoot() string { return filepath.Join(w.srcRoot, "package") }

func (w *oWorld) contentDir(s string, src int) string {
	if src == oPkgSrc {
		return filepath.Join(w.pkgRoot(), filepath.FromSlash(oPkgSkills[s]))
	}
	return w.srcDir(s, src)
}

func (w *oWorld) writePackage() error {
	for s, sub := range oPkgSkills {
		if err := writeFiles(filepath.Join(w.pkgRoot(), filepath.FromSlash(sub)), versionContent(s, versionCode(oPkgSrc, 1))); err != nil {
			return err
		}
	}
	return writeFiles(filepath.Join(w.pkgRoot(), filepath.FromSlash(oPkgTwin)), map[string]string{"SKILL.md": "the other s1\n"})
}

func (o oOp) installs() bool {
	switch o.Kind {
	case opInstall, opInstallGroup, opInstallDefault, opBatchInstall:
		return true
	}
	return false
}

var oBatchSpellings = map[string][]string{"s0": {"s0", "skills/s0"}, "s1": {".apm/skills/s1"}, "s2": {"s2"}}

func genBatch(rng *rand.Rand, targets []string, group string) oOp {
	op := oOp{Kind: opBatchInstall, Targets: targets, Group: group, Force: rng.IntN(3) == 0}
	if group != "" {
		op.Targets = nil
	}
	for _, s := range []string{"s0", "s1", "s2"} {
		if len(op.Skills) == 0 && s == "s2" || rng.IntN(3) != 0 {
			spellings := oBatchSpellings[s]
			op.Skills = append(op.Skills, spellings[rng.IntN(len(spellings))])
			if s == "s0" && rng.IntN(4) == 0 {
				op.Skills = append(op.Skills, spellings[rng.IntN(len(spellings))])
			}
		}
	}
	rng.Shuffle(len(op.Skills), func(i, j int) { op.Skills[i], op.Skills[j] = op.Skills[j], op.Skills[i] })
	at := func() int { return rng.IntN(len(op.Skills) + 1) }
	switch rng.IntN(8) {
	case 0:
		op.Skills = slices.Insert(op.Skills, at(), "nope")
	case 1:
		op.Skills = slices.Insert(op.Skills, at(), "s1")
	case 2:
		op.Skills = slices.Insert(op.Skills, at(), ".apm/skills/s1", oPkgTwin)
	}
	return op
}

func batchSkills(values []string) ([]string, string) {
	picks := map[string]string{"s0": "s0", "skills/s0": "s0", ".apm/skills/s1": "s1", oPkgTwin: "twin", "s2": "s2"}
	var out []string
	for _, v := range values {
		if v == "s1" {
			return nil, "ambiguous"
		}
		p, ok := picks[v]
		if !ok {
			return nil, "unknown"
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if slices.Contains(out, "twin") {
		return nil, "duplicate"
	}
	return out, ""
}

func (m *model) batchInstall(op oOp) mResult {
	refused := func(why string) mResult { return mResult{err: true, why: why, fetches: 1} }
	skills, why := batchSkills(op.Skills)
	if why != "" {
		return refused(why)
	}
	if _, exists := m.groups[op.Group]; op.Group != "" && !exists {
		return refused("group")
	}
	for _, s := range skills {
		if m.cfg[s] && m.cfgSrc[s] != oPkgSrc {
			return refused("source")
		}
	}
	for _, s := range skills {
		m.register(oOp{Skill: s, Src: oPkgSrc})
	}
	targets := op.Targets
	if op.Group != "" {
		m.addMembers(op.Group, skills)
		targets = m.subscribers(op.Group)
	} else {
		for _, t := range targets {
			for _, s := range skills {
				m.enableKey(t, s)
			}
		}
	}
	r := m.reconcileNamed(product(targets, skills), op.Force)
	m.contentIsWhole(skills, r.scope)
	r.fetches = 1
	return r
}

func (w *oWorld) batchInstall(op oOp) error {
	sel, err := ParseSkillSelection(op.Skills)
	if err != nil {
		return err
	}
	req := InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: w.pkgRoot()}, Skills: sel, Targets: targetKeys(op.Targets), Force: op.Force}
	if op.Group != "" {
		req.Group = GroupID(op.Group)
	}
	_, err = w.svc.Install(req)
	return err
}

func (w *oWorld) fetchedOnce(op oOp, before int) []string {
	if got := w.fetches - before; got > 1 && op.installs() {
		return []string{fmt.Sprintf("%s: 12.3 %s fetched %d times; an install fetches its package at most once", lawBatch, op, got)}
	}
	return nil
}

type batchBefore struct {
	config, state string
	disk          map[string]string
	users         map[string]string
	objects       []string
	m             *model
}

func (w *oWorld) rawState() string {
	data, _ := os.ReadFile(w.svc.Paths.StateFile())
	return string(data)
}

func (w *oWorld) beforeBatch(op oOp) *batchBefore {
	if op.Kind != opBatchInstall {
		return nil
	}
	return &batchBefore{config: w.rawConfig(), state: w.rawState(), disk: w.targetSnapshot(), users: maps.Clone(w.users), objects: objectTree(w.svc.Paths), m: w.m.clone()}
}

func (w *oWorld) checkBatchLaws(op oOp, b *batchBefore, sutErr error, want mResult, cover map[string]int) []string {
	if b == nil {
		return nil
	}
	var v []string
	bad := func(clause, format string, args ...any) {
		v = append(v, fmt.Sprintf("%s: %s %s", lawBatch, clause, fmt.Sprintf(format, args...)))
	}
	ran := func(what string) {
		if cover != nil {
			cover["law12:"+what]++
		}
	}
	if want.err {
		ran("refused-" + want.why)
		if sutErr == nil {
			bad("12.1", "%s installed, it has to be refused (%s)", op, want.why)
		}
		if got := w.rawConfig(); got != b.config {
			bad("12.1", "the refused %s changed config.yaml:\n%s\nwas\n%s", op, got, b.config)
		}
		if got := w.rawState(); got != b.state {
			bad("12.1", "the refused %s changed state.json:\n%s\nwas\n%s", op, got, b.state)
		}
		after := w.targetSnapshot()
		for _, name := range unionKeys(b.disk, after) {
			if b.disk[name] != after[name] {
				bad("12.1", "the refused %s changed %s: %q -> %q", op, name, b.disk[name], after[name])
			}
		}
		if got := objectTree(w.svc.Paths); !slices.Equal(got, b.objects) {
			bad("12.1", "the refused %s changed objects/: %q, was %q", op, got, b.objects)
		}
		return v
	}
	if sutErr != nil {
		return v
	}
	skills, _ := batchSkills(op.Skills)
	ran(fmt.Sprintf("installed-%d", len(skills)))
	if !op.Force {
		return v
	}
	targets := op.Targets
	if op.Group != "" {
		targets = b.m.subscribers(op.Group)
	}
	forced := map[string]bool{}
	for _, k := range want.forcedKeys() {
		for d := range 2 {
			forced[w.pathAt(dKey{k.t, k.s, d})] = true
		}
	}
	for _, k := range b.m.allKeys() {
		for d := range 2 {
			p := w.pathAt(dKey{k.t, k.s, d})
			fp, mine := b.users[p]
			if !mine {
				continue
			}
			named := slices.Contains(targets, k.t) && slices.Contains(skills, k.s)
			if got := fingerprint(p); got != fp && !forced[p] {
				bad("12.4", "%s replaced the user's entry %s of %s:%s, which is not a named key that is to be deployed: %q -> %q", op, p, k.t, k.s, fp, got)
				continue
			}
			if d != b.m.here(k).d || fingerprint(p) != fp {
				continue
			}
			switch {
			case named && !b.m.desired(k) && !w.m.desired(k):
				ran("force-kept-named-not-desired")
			case !named && slices.Contains(targets, k.t):
				ran("force-kept-unnamed")
			}
		}
	}
	return v
}

func lawBatchHistories() map[string]struct {
	ops  []oOp
	want []string
} {
	on := func(ts ...string) []string { return ts }
	batch := func(group string, force bool, targets []string, skills ...string) oOp {
		return oOp{Kind: opBatchInstall, Skills: skills, Targets: targets, Group: group, Force: force}
	}
	type h = struct {
		ops  []oOp
		want []string
	}
	return map[string]h{
		"every refusal of a batch": {[]oOp{
			batch("", false, on("claude"), "s0", "nope", "s2"),
			batch("", false, on("claude"), "s2", "s1"),
			batch("", false, on("claude"), "s0", ".apm/skills/s1", oPkgTwin),
			batch("g0", false, nil, "s0", "s2"),
			{Kind: opInstall, Skill: "s2", Targets: on("codex")},
			batch("", true, on("claude"), "s0", "s2"),
		}, []string{"law12:refused-unknown", "law12:refused-ambiguous", "law12:refused-duplicate", "law12:refused-group", "law12:refused-source"}},
		"a batch with --force next to the user's directories": {[]oOp{
			{Kind: opInstall, Skill: "s3", Targets: on("claude", "codex")},
			{Kind: opTamperUser, Target: "claude", Skill: "s3", UserKind: "dir"},
			{Kind: opTamperUser, Target: "claude", Skill: "s0", UserKind: "dir"},
			{Kind: opTamperUser, Target: "codex", Skill: "s1", UserKind: "dir"},
			batch("", true, on("claude"), "s0", ".apm/skills/s1"),
			{Kind: opGroupCreate, Group: "g0", Skills: []string{"s0"}},
			{Kind: opGroupEnable, Group: "g0", Targets: on("codex")},
			{Kind: opDisable, Skill: "s0", Targets: on("codex")},
			{Kind: opTamperUser, Target: "codex", Skill: "s0", UserKind: "file"},
			batch("g0", true, nil, "skills/s0", ".apm/skills/s1"),
			batch("", true, on("claude"), "s0", "s1", "s2"),
			batch("", true, on("claude"), "skills/s0", "s0", ".apm/skills/s1", "s2"),
		}, []string{"law12:force-kept-unnamed", "law12:force-kept-named-not-desired", "law12:installed-2", "law12:installed-3"}},
	}
}

func TestOracles_FixedHistoriesKeepLaw12(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, sc := range lawBatchHistories() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := oHistory{ops: sc.ops, groups: true}
			ran := map[string]int{}
			fail, _, err := runHistory(parent, h, ran)
			if err != nil {
				t.Fatal(err)
			}
			if fail != nil {
				t.Fatalf("failed at step %d: %s%s", fail.step+1, historyText(h, fail.step+1), strings.Join(fail.msgs, "\n"))
			}
			for _, want := range sc.want {
				if ran[want] == 0 {
					t.Errorf("the history did not reach %q, only %v", want, ran)
				}
			}
		})
	}
}

type batchWorld struct {
	config Config
	revs   map[SkillID][]string
	disk   map[string]string
}

func (w *oWorld) batchView() (batchWorld, error) {
	cfg, err := NewConfigStore(w.svc.Paths).Load()
	if err != nil {
		return batchWorld{}, err
	}
	st, err := NewStateStore(w.svc.Paths).Load()
	if err != nil {
		return batchWorld{}, err
	}
	plain := func(text string) string { return strings.ReplaceAll(text, w.base, "<base>") }
	for id, sc := range cfg.Skills {
		sc.Source.Ref = plain(sc.Source.Ref)
		cfg.Skills[id] = sc
	}
	out := batchWorld{config: cfg, revs: map[SkillID][]string{}, disk: map[string]string{}}
	for id, sk := range st.Skills {
		out.revs[id] = append(out.revs[id], string(sk.ActiveRev))
		for _, r := range sk.Revisions {
			out.revs[id] = append(out.revs[id], string(r.Rev))
		}
	}
	for name, fp := range w.targetSnapshot() {
		out.disk[name] = plain(fp)
	}
	for key, rec := range st.Projections {
		out.disk[fmt.Sprintf("record %s:%s", key.Target, key.Skill)] = fmt.Sprintf("%s %s %s %s", rec.Mode, rec.Status, rec.SourceHash, plain(rec.SourcePath))
	}
	return out, nil
}

func TestOracles_ABatchIsOneInstallPerSubpath(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{"claude", "antigravity"}
	for _, spelled := range [][]string{{"s2", "skills/s0", ".apm/skills/s1"}, {".apm/skills/s1", "s0", "s2", "skills/s0"}} {
		t.Run(strings.Join(spelled, ","), func(t *testing.T) {
			skills, _ := batchSkills(spelled)
			run := func(ops []oOp) (batchWorld, batchWorld, int, error) {
				w, err := newWorld(parent, oHistory{})
				if err != nil {
					return batchWorld{}, batchWorld{}, 0, err
				}
				defer os.RemoveAll(w.base)
				for _, op := range ops {
					if err := w.command(op); err != nil {
						return batchWorld{}, batchWorld{}, 0, fmt.Errorf("%s: %w", op, err)
					}
				}
				fetches := w.fetches
				installed, err := w.batchView()
				if err != nil {
					return batchWorld{}, batchWorld{}, 0, err
				}
				if err := w.command(oOp{Kind: opUninstall, Skill: "s1"}); err != nil {
					return batchWorld{}, batchWorld{}, 0, err
				}
				left, err := w.batchView()
				return installed, left, fetches, err
			}
			batched, batchedLeft, fetches, err := run([]oOp{{Kind: opBatchInstall, Skills: spelled, Targets: targets}})
			if err != nil {
				t.Fatal(err)
			}
			var one []oOp
			for _, s := range skills {
				one = append(one, oOp{Kind: opInstall, Skill: s, Targets: targets, Src: oPkgSrc})
			}
			single, singleLeft, singleFetches, err := run(one)
			if err != nil {
				t.Fatal(err)
			}
			if fetches > 1 {
				t.Errorf("%s: 12.3 the batch fetched %d times", lawBatch, fetches)
			}
			if singleFetches != len(skills) {
				t.Errorf("one install per subpath fetched %d times, want %d", singleFetches, len(skills))
			}
			for name, pair := range map[string][2]batchWorld{"after the installs": {batched, single}, "after uninstall s1": {batchedLeft, singleLeft}} {
				if !reflect.DeepEqual(pair[0].config, pair[1].config) {
					t.Errorf("%s: 12.2 config.yaml %s differs: batch %+v, one by one %+v", lawBatch, name, pair[0].config, pair[1].config)
				}
				if !reflect.DeepEqual(pair[0].revs, pair[1].revs) {
					t.Errorf("%s: 12.2 the revisions %s differ: batch %v, one by one %v", lawBatch, name, pair[0].revs, pair[1].revs)
				}
				if !reflect.DeepEqual(pair[0].disk, pair[1].disk) {
					t.Errorf("%s: 12.2 the projections %s differ: batch %v, one by one %v", lawBatch, name, pair[0].disk, pair[1].disk)
				}
			}
			for _, s := range []SkillID{"s0", "s2"} {
				if !reflect.DeepEqual(batched.config.Skills[s], batchedLeft.config.Skills[s]) || !slices.Equal(batched.revs[s], batchedLeft.revs[s]) {
					t.Errorf("%s: 12.2 uninstalling s1 changed %s", lawBatch, s)
				}
				for _, tg := range targets {
					for d := range 2 {
						name := fmt.Sprintf("%s@%d/%s", tg, d, s)
						if batched.disk[name] != batchedLeft.disk[name] {
							t.Errorf("%s: 12.2 uninstalling s1 changed %s: %q -> %q", lawBatch, name, batched.disk[name], batchedLeft.disk[name])
						}
					}
				}
			}
			if _, ok := batchedLeft.config.Skills["s1"]; ok {
				t.Errorf("s1 is still in config.yaml after its uninstall")
			}
		})
	}
}
