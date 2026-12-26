package globalskill

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type script struct{ t, u, x, y, g, h string }

func (s script) enable(x string, force bool) oOp {
	return oOp{Kind: opEnable, Skill: x, Targets: []string{s.t}, Force: force}
}

func (s script) disable(x string) oOp {
	return oOp{Kind: opDisable, Skill: x, Targets: []string{s.t}}
}

func (s script) add(g string, xs ...string) oOp { return oOp{Kind: opGroupAdd, Group: g, Skills: xs} }

func (s script) remove(g string, xs ...string) oOp {
	return oOp{Kind: opGroupRemove, Group: g, Skills: xs}
}

func (s script) group(g string, force bool, ts ...string) oOp {
	return oOp{Kind: opGroupEnable, Group: g, Targets: ts, Force: force}
}

func (s script) ungroup(g string, ts ...string) oOp {
	return oOp{Kind: opGroupDisable, Group: g, Targets: ts}
}

func (s script) into(g, x string, force bool) oOp {
	return oOp{Kind: opInstallGroup, Group: g, Skill: x, Force: force}
}

func (s script) edit(what, x string, reconcile bool) oOp {
	return oOp{Kind: opEditConfig, Edit: what, Skill: x, Target: s.t, Fix: reconcile}
}

func (s script) mine(x string) oOp {
	return oOp{Kind: opTamperUser, Target: s.t, Skill: x, UserKind: "dir"}
}

type lawScript struct {
	ops  []oOp
	want []string
}

func lawScripts(s script) map[string]lawScript {
	out := map[string]lawScript{
		"a skill enabled by hand, then its group": {
			[]oOp{s.add(s.g, s.x), s.enable(s.x, false), s.group(s.g, false, s.t)},
			[]string{"law8:handed-over-by-enable-group", "law8:untouched-handover-by-enable-group"}},
		"a group on, two skills by hand, then one is added to it": {
			[]oOp{s.add(s.g, s.y), s.group(s.g, false, s.t), s.edit("direct", s.y, true), s.edit("direct", s.x, true), s.add(s.g, s.x), s.add(s.g, s.x), s.ungroup(s.g, s.t)},
			[]string{"law8:handed-over-by-group-add", "law8:untouched-handover-by-group-add", "law8:unnamed-overlap-kept-by-group-add", "law8:survived-on-its-own-entry", "law10:rerun-of-group-add"}},
		"a group on, two skills by hand, then one is installed into it": {
			[]oOp{s.add(s.g, s.y), s.group(s.g, false, s.t), s.edit("direct", s.y, true), s.edit("direct", s.x, true), s.into(s.g, s.x, false), s.into(s.g, s.x, false)},
			[]string{"law8:handed-over-by-install-into-group", "law8:untouched-handover-by-install-into-group", "law8:unnamed-overlap-kept-by-install-into-group", "law10:rerun-of-install-into-group"}},
		"two groups give a skill, one is disabled": {
			[]oOp{s.add(s.g, s.x), s.add(s.h, s.x), s.group(s.g, false, s.t), s.group(s.h, false, s.t), s.ungroup(s.g, s.t), s.ungroup(s.g, s.t)},
			[]string{"law8:survived-on-another-group", "law10:rerun-of-disable-group"}},
		"two groups give a skill, one loses it": {
			[]oOp{s.add(s.g, s.x), s.add(s.h, s.x), s.group(s.g, false, s.t), s.group(s.h, false, s.t), s.edit("order", s.x, true), s.remove(s.h, s.x), s.remove(s.h, s.x)},
			[]string{"law8:survived-on-another-group", "law10:rerun-of-group-remove"}},
		"a skill by hand and by a group, the group is disabled": {
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t), s.edit("direct", s.x, true), s.ungroup(s.g, s.t)},
			[]string{"law8:survived-on-its-own-entry"}},
		"a group's skill disabled on one target, then enabled": {
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t, s.u), s.disable(s.x), s.enable(s.x, false), s.disable(s.x), s.group(s.g, false, s.t)},
			[]string{"law9:excluded-while-on", "law9:other-target-kept", "law9:restored"}},
		"disabling a skill nothing gives": {
			[]oOp{s.add(s.g, s.y), s.group(s.g, false, s.t), s.disable(s.x)},
			[]string{"law9:not-assigned"}},
		"a group command over nothing": {
			[]oOp{s.enable(s.x, false), s.mine(s.x), s.enable(s.y, false), {Kind: opTargetFail, Target: s.t, On: true}, s.disable(s.y), {Kind: opTargetFail, Target: s.t},
				s.group(s.g, true, s.t), s.ungroup(s.g, s.t), s.add(s.h, s.x), s.into(s.h, s.y, true), s.remove(s.h, s.x)},
			[]string{"law10:empty-scope-of-enable-group", "law10:empty-scope-of-disable-group", "law10:empty-scope-of-group-add", "law10:empty-scope-of-install-into-group", "law10:empty-scope-of-group-remove"}},
		"a skill named everywhere, then uninstalled": {
			[]oOp{s.add(s.g, s.x, s.y), s.add(s.h, s.x), s.group(s.g, false, s.t), s.group(s.h, false, s.u), {Kind: opEnable, Skill: s.x, Targets: []string{s.u}},
				{Kind: opEditConfig, Edit: "direct", Skill: s.x, Target: s.u, Fix: true}, s.disable(s.x), {Kind: opUninstall, Skill: s.x}},
			[]string{"law11:named-in-groups-skills-and-exclude"}},
		"a skill a group excludes, then uninstalled": {
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t), s.disable(s.x), {Kind: opUninstall, Skill: s.x}}, nil},
		"a skill of a group, then uninstalled": {
			[]oOp{s.add(s.g, s.x, s.y), s.group(s.g, false, s.t), {Kind: opUninstall, Skill: s.x}}, nil},
		"an unfinished move over damaged stored content, then the skill is installed into a group of another target": {
			[]oOp{s.add(s.g, s.y), s.group(s.g, false, s.t), s.on(s.u, s.enable(s.x, false)), {Kind: opMove, Target: s.u, Fail: true},
				{Kind: opDamage, Skill: s.x, Broken: dmgChanged, On: true}, s.on(s.u, s.enable(s.x, false)), s.into(s.g, s.x, false)},
			[]string{"law10:outside-record-healed", "law10:outside-unfinished-move-kept"}},
		"an install on default targets that exclude the skill": {
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, oTargets...), {Kind: opDisable, Skill: s.x, Targets: oTargets}, {Kind: opInstallDefault, Skill: s.x, Force: true},
				{Kind: opEnable, Skill: s.x, Targets: []string{s.t}}, {Kind: opInstallDefault, Skill: s.x}}, nil},
	}
	for _, off := range []string{"skill", "target"} {
		out["a group's skill disabled while its "+off+" is off, then the "+off+" is on again"] = lawScript{
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t), s.edit(off+"-off", s.x, true), s.disable(s.x), s.edit(off+"-on", s.x, true)},
			[]string{"law9:excluded-while-" + off + "-off", "law9:stays-out-after-" + off + "-on"}}
	}
	for name, again := range map[string]func(force bool) oOp{
		"enable-group":       func(force bool) oOp { return s.group(s.g, force, s.t) },
		"group-add":          func(force bool) oOp { return s.add2(force) },
		"install-into-group": func(force bool) oOp { return s.into(s.g, s.x, force) },
	} {
		out["the user's directories in and out of the scope of "+name] = lawScript{
			[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t), s.enable(s.y, false), s.on(s.u, s.enable(s.x, false)), s.mine(s.x), s.mine(s.y),
				{Kind: opTamperUser, Target: s.u, Skill: s.x, UserKind: "dir"}, again(true), s.mine(s.x), again(false), again(false), again(true), again(true)},
			[]string{"law10:outside-conflict-kept", "law10:other-target-conflict-kept-by-" + name, "law10:rerun-of-" + name, "law10:forced-by-" + name}}
		forced := s.on("antigravity", again(true))
		forced.Then, forced.Kind, forced.Skill, forced.Target, forced.Fail = forced.Kind, opHashless, s.x, "antigravity", true
		forced.Targets = []string{"antigravity"}
		out["a move whose pending lost its source_hash, then "+name+" --force"] = lawScript{
			[]oOp{{Kind: opSymFail, On: true}, s.add(s.g, s.x), s.group(s.g, false, "antigravity"), forced, s.on("antigravity", again(false)), {Kind: opSymFail}},
			[]string{"hashless-forced-pending"}}
		for _, off := range []string{"exclude", "skill-off", "target-off"} {
			out["the user's directory where "+name+" does not deploy: "+off] = lawScript{
				[]oOp{s.add(s.g, s.x), s.group(s.g, false, s.t), s.mine(s.x), s.edit(off, s.x, false), again(true), again(true)},
				[]string{"law10:held-released"}}
			out["a copy without its source_hash where "+name+" does not deploy: "+off] = lawScript{
				[]oOp{{Kind: opSymFail, On: true}, s.add(s.g, s.x), s.group(s.g, false, "antigravity"),
					{Kind: opHashless, Then: opGroupEnable, Group: s.h, Skill: s.x, Target: "antigravity", Targets: []string{"antigravity"}},
					{Kind: opEditConfig, Edit: off, Skill: s.x, Target: "antigravity"},
					s.on("antigravity", again(true)), s.on("antigravity", again(true))},
				[]string{"law10:held-conflict"}}
		}
	}
	return out
}

func (s script) add2(force bool) oOp {
	op := s.add(s.g, s.x)
	op.Force = force
	return op
}

func (s script) on(t string, op oOp) oOp {
	if len(op.Targets) > 0 {
		op.Targets = []string{t}
	}
	return op
}

func (s script) start() []oOp {
	var out []oOp
	for _, x := range oSkills {
		out = append(out, oOp{Kind: opInstall, Skill: x, Targets: []string{s.u}}, oOp{Kind: opDisable, Skill: x, Targets: []string{s.u}})
	}
	return append(out, oOp{Kind: opGroupCreate, Group: s.g}, oOp{Kind: opGroupCreate, Group: s.h})
}

func historyText(h oHistory, upTo int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "(git s2: %v, user entries before the first step: %v)\n", h.gitS2, h.preUser)
	for i, op := range h.ops[:upTo] {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, op)
	}
	return b.String()
}

func TestOracles_FixedHistoriesKeepTheGroupLaws(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []script{
		{t: "claude", u: "codex", x: "s0", y: "s1", g: "g0", h: "g1"},
		{t: "antigravity", u: "claude", x: "s3", y: "s0", g: "g1", h: "g2"},
	} {
		for name, sc := range lawScripts(s) {
			if s.x == oLinkSkill && (strings.Contains(name, "source_hash") || strings.Contains(name, "stored content")) {
				s := s
				s.x, s.y = s.y, s.x
				sc = lawScripts(s)[name]
			}
			t.Run(s.t+": "+name, func(t *testing.T) {
				t.Parallel()
				h := oHistory{ops: append(s.start(), sc.ops...), groups: true}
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
}

func genGroupHistory(seed uint64, index, steps int) oHistory {
	base := genHistory(seed^0x6772_6f75_7073, index, steps)
	rng := rand.New(rand.NewPCG(seed, 1<<40+uint64(index)))
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	some := func(list []string, atLeast int) []string {
		var out []string
		for len(out) < atLeast || len(out) == 0 && atLeast > 0 {
			out = nil
			for _, v := range list {
				if rng.IntN(2) == 0 {
					out = append(out, v)
				}
			}
		}
		return out
	}
	h := oHistory{index: index, gitS2: base.gitS2, preUser: base.preUser, groups: true}
	src := map[string]int{}
	for _, x := range oSkills {
		src[x] = rng.IntN(oSources)
		h.ops = append(h.ops, oOp{Kind: opInstall, Skill: x, Targets: some(oTargets, 1), Src: src[x]})
	}
	for _, g := range oGroups {
		h.ops = append(h.ops, oOp{Kind: opGroupCreate, Group: g, Skills: some(oSkills, rng.IntN(2))})
	}
	first := len(h.ops)
	groupOp := func() oOp {
		op := oOp{Group: pick(oGroups), Skill: pick(oSkills), Target: pick(oTargets), Targets: some(oTargets, 1), Skills: some(oSkills, 1), Force: rng.IntN(3) == 0}
		op.Src = src[op.Skill]
		switch n := rng.IntN(100); {
		case n < 18:
			op.Kind = opGroupEnable
		case n < 30:
			op.Kind, op.Force = opGroupDisable, false
		case n < 42:
			op.Kind = opGroupAdd
		case n < 52:
			op.Kind, op.Force = opGroupRemove, false
		case n < 60:
			op.Kind = opInstallGroup
		case n < 65:
			op.Kind = opInstallDefault
		case n < 71:
			op.Kind, op.Force = opGroupCreate, false
		case n < 75:
			op.Kind, op.Force = opGroupDelete, false
		case n < 90:
			op.Kind, op.Force, op.Fix = opEditConfig, false, rng.IntN(2) == 0
			op.Edit = []string{"skill-off", "skill-on", "skill-on", "target-off", "target-on", "target-on", "exclude", "direct", "order"}[rng.IntN(9)]
		default:
			op.Kind, op.Force = []opKind{opSaveFail, opSaveFail, opBusy, opHashless, opEmptyPending}[rng.IntN(5)], false
			op.Then = []opKind{opGroupEnable, opGroupDisable, opGroupAdd, opGroupRemove, opInstallGroup}[rng.IntN(5)]
			op.N, op.Fail = 1+rng.IntN(4), rng.IntN(2) == 0
			if op.Kind != opSaveFail {
				op.Targets = []string{op.Target}
			}
			op.Force = op.Kind == opHashless && op.N > 1 && op.Then != opGroupDisable && op.Then != opGroupRemove
		}
		if rng.IntN(12) == 0 {
			group := ""
			if rng.IntN(2) == 0 {
				group = op.Group
			}
			op = genBatch(rng, op.Targets, group)
		}
		return op
	}
	scripted := func(n int) {
		ts, xs, gs := slices.Clone(oTargets), slices.Clone(oSkills), slices.Clone(oGroups)
		for _, list := range [][]string{ts, xs, gs} {
			rng.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		}
		scripts := lawScripts(script{t: ts[0], u: ts[1], x: xs[0], y: xs[1], g: gs[0], h: gs[1]})
		names := slices.Sorted(maps.Keys(scripts))
		for _, op := range scripts[names[n%len(names)]].ops {
			if op.Kind == opInstallGroup || op.Kind == opInstallDefault {
				op.Src = src[op.Skill]
			}
			h.ops = append(h.ops, op)
		}
	}
	scripted(index)
	for len(h.ops)-first < steps {
		switch n := rng.IntN(100); {
		case n < 45 && len(base.ops) > 0:
			h.ops = append(h.ops, base.ops[0])
			base.ops = base.ops[1:]
		case n < 88:
			op := groupOp()
			h.ops = append(h.ops, op)
			if op.onGroup() && rng.IntN(3) == 0 {
				op.Force = op.Force || op.Kind != opGroupDisable && op.Kind != opGroupRemove && rng.IntN(2) == 0
				h.ops = append(h.ops, op)
			}
		default:
			scripted(rng.IntN(1 << 20))
		}
	}
	h.ops = h.ops[:first+steps]
	return h
}

func TestOracles_RandomHistoriesKeepTheGroupLaws(t *testing.T) {
	seed := oraclesSetting("APM_ORACLES_SEED", 20261215)
	histories := int(oraclesSetting("APM_ORACLES_HISTORIES", 40))
	steps := int(oraclesSetting("APM_ORACLES_STEPS", 30))
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ran, counts, cover := 0, map[opKind]int{}, map[string]int{}
	gen := func(i int) oHistory { return genGroupHistory(seed, i, steps) }
	for i, r := range runGenerated(parent, gen, histories) {
		h := gen(i)
		for _, op := range h.ops {
			counts[op.Kind]++
		}
		for k, n := range r.nests {
			cover[k] += n
		}
		ran += r.steps
		if r.err != nil {
			t.Fatalf("seed %d group history %d: %v", seed, i, r.err)
		}
		if r.fail != nil {
			small, sf := shrink(parent, h, r.fail)
			t.Fatalf("seed %d group history %d failed at step %d (rerun: APM_ORACLES_SEED=%d go test -run TestOracles ./internal/globalskill)\nshortened history %s%s",
				seed, i, r.fail.step, seed, historyText(small, len(small.ops)), strings.Join(sf.msgs, "\n"))
		}
	}
	var kinds []string
	for k := opInstall; k <= opDamage; k++ {
		kinds = append(kinds, fmt.Sprintf("%s=%d", opNames[k], counts[k]))
	}
	for _, k := range slices.Sorted(maps.Keys(cover)) {
		kinds = append(kinds, fmt.Sprintf("ran:%s=%d", k, cover[k]))
	}
	t.Logf("group laws: seed=%d histories=%d steps=%d symlinks=%v elapsed=%s ops: %s", seed, histories, ran, canMakeSymlinks(parent), time.Since(start).Round(time.Millisecond), strings.Join(kinds, " "))
}

func subset(rng *rand.Rand, list []string, odds int) []string {
	var out []string
	for _, i := range rng.Perm(len(list)) {
		if rng.IntN(odds) == 0 {
			out = append(out, list[i])
		}
	}
	return out
}

func randomConfig(rng *rand.Rand, legal bool, source func(s string) Source) (Config, oConfig) {
	cfg := Config{Skills: map[SkillID]SkillConfig{}, Groups: map[GroupID]GroupConfig{}, Targets: map[projector.TargetKey]TargetConfig{}}
	own := oConfig{skills: map[string]oSkillConfig{}, groups: map[string][]string{}, targets: map[string]oTargetConfig{}}
	for _, s := range oSkills {
		on := rng.IntN(4) != 0
		cfg.Skills[SkillID(s)] = SkillConfig{Kind: KindSkill, Name: s, Enabled: on, Source: source(s)}
		own.skills[s] = oSkillConfig{enabled: on}
	}
	for _, g := range oGroups {
		own.groups[g] = subset(rng, oSkills, 1+rng.IntN(3))
		cfg.Groups[GroupID(g)] = GroupConfig{Skills: skillIDs(own.groups[g])}
	}
	for _, t := range oTargets {
		tc := oTargetConfig{enabled: rng.IntN(4) != 0, groups: subset(rng, oGroups, 2), skills: subset(rng, oSkills, 2), exclude: subset(rng, oSkills, 3)}
		if legal {
			tc.skills = without2(tc.skills, tc.exclude...)
		}
		own.targets[t] = tc
		var groups []GroupID
		for _, g := range tc.groups {
			groups = append(groups, GroupID(g))
		}
		cfg.Targets[projector.TargetKey(t)] = TargetConfig{Enabled: tc.enabled, Groups: groups, Skills: skillIDs(tc.skills), Exclude: skillIDs(tc.exclude)}
	}
	return cfg, own
}

func TestOracles_AssignedAndDesiredAreTheSetArithmetic(t *testing.T) {
	seed := oraclesSetting("APM_ORACLES_SEED", 20261215)
	rng := rand.New(rand.NewPCG(seed, 7))
	both, off, empty := 0, 0, 0
	for i := range 4000 {
		cfg, own := randomConfig(rng, i%2 == 0, func(string) Source { return Source{Type: SourceGit, Ref: "r"} })
		if err := cfg.Validate(); i%2 == 0 && err != nil {
			t.Fatalf("seed %d config %d is meant to be legal: %v", seed, i, err)
		}
		for _, d := range setDiffs(cfg, own) {
			t.Errorf("%s: seed %d config %d: %s\n%+v", lawSets, seed, i, d, own)
		}
		if t.Failed() {
			return
		}
		for _, target := range oTargets {
			tc := own.targets[target]
			if slices.ContainsFunc(tc.skills, func(s string) bool { return slices.Contains(tc.exclude, s) }) {
				both++
			}
			if !tc.enabled && own.sources(target, "s0") > 0 {
				off++
			}
			if slices.ContainsFunc(tc.groups, func(g string) bool { return len(own.groups[g]) == 0 }) {
				empty++
			}
		}
	}
	if both == 0 || off == 0 || empty == 0 {
		t.Fatalf("the configs never had a skill both enabled and excluded (%d), a disabled target with a skill (%d), an empty group (%d)", both, off, empty)
	}
}

func deployedNow(e svcEnv) map[string]string {
	out := map[string]string{}
	for _, t := range oTargets {
		for _, s := range oSkills {
			if data, err := os.ReadFile(filepath.Join(e.target(projector.TargetKey(t), s), "SKILL.md")); err == nil {
				out[t+":"+s] = string(data)
			} else if !errors.Is(err, os.ErrNotExist) {
				out[t+":"+s] = err.Error()
			}
		}
	}
	return out
}

func TestOracles_GroupsDeployWhatTheirFlatListDeploys(t *testing.T) {
	seed := oraclesSetting("APM_ORACLES_SEED", 20261215)
	for i := range 24 {
		t.Run(fmt.Sprintf("config %d", i), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 1<<20+uint64(i)))
			e := newSvcEnv(t, true)
			e.register(t, oSkills...)
			sources := e.config(t).Skills
			cfg, own := randomConfig(rng, true, func(s string) Source { return sources[SkillID(s)].Source })
			apply := func(cfg Config) ReconcileReport {
				if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
					t.Fatal(err)
				}
				rep, err := e.svc.Reconcile(Scope{}, false)
				clean(t, "Reconcile", rep, err)
				return rep
			}
			apply(cfg)
			want := map[string]string{}
			flat := Config{Skills: maps.Clone(cfg.Skills), Targets: map[projector.TargetKey]TargetConfig{}}
			for id, sk := range flat.Skills {
				sk.Enabled = true
				flat.Skills[id] = sk
			}
			for _, target := range oTargets {
				tc := TargetConfig{Enabled: true}
				for _, s := range oSkills {
					if own.desired(target, s) {
						tc.Skills = append(tc.Skills, SkillID(s))
						want[target+":"+s] = s + " one"
					}
				}
				flat.Targets[projector.TargetKey(target)] = tc
			}
			if got := deployedNow(e); !maps.Equal(got, want) {
				t.Errorf("%s: seed %d config %d deployed %v, want %v\n%+v", lawSets, seed, i, got, want, own)
			}
			before := targetDirs(e)
			for _, r := range apply(flat).Results {
				if r.Outcome != OutcomeUnchanged {
					t.Errorf("%s: seed %d config %d: the flat list changes %s: %s", lawSets, seed, i, r.Key, r.Outcome)
				}
			}
			if got := targetDirs(e); !maps.Equal(got, before) {
				t.Errorf("%s: seed %d config %d: the flat list deploys something else: %v", lawSets, seed, i, diffKeys(got, before))
			}
		})
	}
}

func TestOracles_ARebuiltProjectionIsNotTheSameEntry(t *testing.T) {
	for _, canLink := range []bool{true, false} {
		e := newSvcEnv(t, canLink)
		e.install(t, e.copySource(t, "x"), "x", tAntigravity)
		p := e.target(tAntigravity, "x")
		before, content := entryIdentity(p), fingerprint(p)
		if !sameEntry(before, entryIdentity(p)) {
			t.Error("an entry nothing touched is not the same entry")
		}
		if err := removeEntry2(p); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
			t.Fatal(err)
		}
		if got := fingerprint(p); got != content {
			t.Fatalf("the rebuilt entry holds %q, want %q", got, content)
		}
		if sameEntry(before, entryIdentity(p)) {
			t.Errorf("an entry built again passes for the same one (links: %v)", canLink)
		}
	}
}
