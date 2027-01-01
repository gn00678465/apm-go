package globalskill

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fixedHistories() map[string]oHistory {
	ag := "antigravity"
	on := []string{ag}
	copies := oOp{Kind: opSymFail, On: true}
	install := func(s string) oOp { return oOp{Kind: opInstall, Skill: s, Targets: on} }
	upstream := func(v int) oOp { return oOp{Kind: opUpstream, Skill: "s0", Version: v} }
	moveFails := oOp{Kind: opMove, Target: ag, Fail: true}
	released := oOp{Kind: opRemoveFail, Target: ag}
	out := map[string][]oOp{
		"rollback to a revision that is not the previous one": {
			install("s0"), upstream(2), {Kind: opUpgrade, Skill: "s0"}, upstream(3), {Kind: opUpgrade, Skill: "s0"},
			{Kind: opRollback, Skill: "s0", Explicit: true},
		},
	}
	for _, copy := range []bool{false, true} {
		var start []oOp
		mode := "symlink"
		if copy {
			start, mode = []oOp{copies}, "copy"
		}
		for _, then := range []opKind{opDisable, opUninstall} {
			out[fmt.Sprintf("%s: a move whose old place cannot be removed, then %s", mode, opNames[then])] = append(append([]oOp{}, start...),
				install("s0"), moveFails, released, oOp{Kind: then, Skill: "s0", Targets: on})
		}
	}
	for _, then := range []opKind{opMove, opUpgrade, opInstall, opEnable, opDisable, opRollback} {
		for n := 1; n <= 3; n++ {
			h := []oOp{copies}
			switch then {
			case opInstall:
				h = append(h, install("s1"))
			case opEnable:
				h = append(h, oOp{Kind: opInstall, Skill: "s0", Targets: []string{"claude"}})
			case opUpgrade:
				h = append(h, install("s0"), upstream(2))
			case opRollback:
				h = append(h, install("s0"), upstream(2), oOp{Kind: opUpgrade, Skill: "s0"})
			default:
				h = append(h, install("s0"))
			}
			h = append(h, oOp{Kind: opSaveFail, Then: then, N: n, Skill: "s0", Target: ag, Targets: on})
			out[fmt.Sprintf("copy: commit %d of %s fails", n, opNames[then])] = h
		}
	}
	for _, then := range []opKind{opDisable, opUninstall, opMove, opUpgrade, opRollback, opEnable} {
		h := []oOp{copies, install("s0"), install("s1"), upstream(2)}
		if then == opRollback {
			h = append(h, oOp{Kind: opUpgrade, Skill: "s0"})
		}
		out["copy: unreadable content, then "+opNames[then]] = append(h, oOp{Kind: opBusy, Then: then, Skill: "s0", Target: ag, Targets: on})
	}
	out["copy: unreadable content, then doctor --fix of an orphan"] = []oOp{copies, install("s0"), {Kind: opTargetFail, Target: ag, On: true},
		{Kind: opDisable, Skill: "s0", Targets: on}, {Kind: opTargetFail, Target: ag}, {Kind: opBusy, Then: opDoctor, Skill: "s0", Target: ag, Targets: on}}
	for _, then := range []opKind{opMove, opDisable, opUninstall} {
		out["copy: unreadable content of a move that left a pending, then "+opNames[then]] = []oOp{copies, install("s0"), moveFails, released,
			{Kind: opBusy, Then: then, Skill: "s0", Target: ag, Targets: on}}
		out["copy: a pending without its source_hash, then "+opNames[then]] = []oOp{copies, install("s0"), moveFails, released,
			{Kind: opHashless, Fail: true, Then: then, Skill: "s0", Target: ag, Targets: on}, {Kind: opUninstall, Skill: "s0", Force: true}}
	}
	forced := oOp{Kind: opHashless, Fail: true, Then: opEnable, Skill: "s0", Target: ag, Targets: on, Force: true}
	moveBack := oOp{Kind: opMove, Target: ag}
	for name, h := range map[string][]oOp{
		"a pending without its source_hash":                               {released},
		"a pending without its source_hash after an upgrade":              {released, upstream(2), {Kind: opHashless, Fail: true, Then: opUpgrade, Skill: "s0", Target: ag, Targets: on}},
		"a record and its pending without their source_hash":              {released, {Kind: opHashless, Then: opDoctor, Skill: "s0", Target: ag, Targets: on}},
		"a pending without its source_hash and nothing at the old place":  {released, {Kind: opTamperDelete, Target: ag, Skill: "s0", Other: true}},
		"a pending without its source_hash after a move back":             {moveBack, released},
		"a pending without its source_hash is all a move back finds left": {moveBack, released, {Kind: opTamperDelete, Target: ag, Skill: "s0"}},
	} {
		h = append([]oOp{copies, install("s0"), moveFails}, h...)
		if strings.Contains(name, "upgrade") {
			out["copy: "+name+", then enable --force"] = append(h, oOp{Kind: opEnable, Skill: "s0", Targets: on, Force: true})
			continue
		}
		out["copy: "+name+", then enable --force while writes fail"] = append(h, forced)
	}
	for _, then := range []opKind{opUpgrade, opDisable, opUninstall, opMove, opDoctor} {
		out["copy: a record without its source_hash beside a normal one, then "+opNames[then]] = []oOp{copies, install("s0"), install("s1"), upstream(2),
			{Kind: opHashless, Then: then, Skill: "s0", Target: ag, Targets: on}, {Kind: opUpgrade, Skill: "s1"}, {Kind: opDisable, Skill: "s1", Targets: on},
			{Kind: opEnable, Skill: "s0", Targets: on, Force: true}}
	}
	for _, then := range []opKind{opEnable, opUpgrade, opInstall, opRollback} {
		for _, copy := range []bool{false, true} {
			h := []oOp{install("s0"), upstream(2), {Kind: opUpgrade, Skill: "s0"}}
			mode := "symlink"
			if copy {
				h, mode = append([]oOp{copies}, h...), "copy"
			}
			out[fmt.Sprintf("%s: the new place of a pending move emptied, then %s while writes fail", mode, opNames[then])] = append(h,
				oOp{Kind: opEmptyPending, Then: then, Skill: "s0", Target: ag, Targets: on})
		}
	}
	rollback := oOp{Kind: opRollback, Skill: "s0"}
	explicit := oOp{Kind: opRollback, Skill: "s0", Explicit: true}
	fix := oOp{Kind: opDoctor, Fix: true}
	uninstall := oOp{Kind: opUninstall, Skill: "s0"}
	upgrade := oOp{Kind: opUpgrade, Skill: "s0"}
	busy, free := oOp{Kind: opTargetFail, Target: "codex", On: true}, oOp{Kind: opTargetFail, Target: "codex"}
	everywhere := []oOp{{Kind: opInstall, Skill: "s0", Targets: oTargets}, upstream(2), upgrade, upstream(3), upgrade}
	for name, ops := range map[string][]oOp{
		"rollback, run again":                                            {busy, rollback, free, rollback, rollback},
		"rollback, run again while it still fails":                       {busy, rollback, rollback, free, rollback},
		"rollback, then doctor --fix":                                    {busy, rollback, free, fix, rollback},
		"explicit rollback, then doctor --fix":                           {busy, explicit, free, fix},
		"explicit rollback, then one with no revision":                   {busy, explicit, free, rollback},
		"rollback, then the target disabled and one more rollback":       {busy, rollback, free, {Kind: opDisable, Skill: "s0", Targets: []string{"codex"}}, rollback},
		"rollback, then an upgrade and one more rollback":                {busy, rollback, free, upstream(4), upgrade, rollback},
		"rollback, then an upgrade that fails too and one more rollback": {busy, rollback, upstream(4), upgrade, free, rollback},
		"upgrade, then a rollback":                                       {upstream(4), busy, upgrade, free, rollback, rollback},
		"upgrade, then doctor --fix":                                     {upstream(4), busy, upgrade, free, fix},
		"uninstall, run again":                                           {busy, uninstall, free, uninstall, uninstall},
		"uninstall, run again while it still fails, then doctor":         {busy, uninstall, uninstall, free, fix, uninstall},
	} {
		for _, copy := range []bool{false, true} {
			var start []oOp
			mode := "symlink"
			if copy {
				start, mode = []oOp{copies}, "copy"
			}
			out[mode+": a target fails during "+name] = append(append(start, everywhere...), ops...)
		}
	}
	all := map[string]oHistory{}
	for name, ops := range out {
		all[name] = oHistory{ops: ops}
	}
	all["the user takes over a pending entry, then a skills directory below its parent through two junctions"] = oHistory{gitS2: true,
		preUser: []dKey{{"claude", "s1", 1}, {"codex", "s0", 1}, {"antigravity", "s2", 1}},
		ops: []oOp{
			{Kind: opEditSource, Skill: "s0", Targets: []string{"codex", "antigravity"}},
			{Kind: opNest, Target: ag, Skill: "s1", Anchor: "pending", Layers: 2, Parent: true, Junction: runtime.GOOS == "windows", Fail: true, Then: opInstall, Targets: []string{"claude", "codex"}, Src: 1},
		}}
	return all
}

func TestOracles_FixedHistoriesKeepTheSixLaws(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range fixedHistories() {
		t.Run(name, func(t *testing.T) {
			ops := h.ops
			ran := map[string]int{}
			fail, _, err := runHistory(parent, h, ran)
			if err != nil {
				t.Fatal(err)
			}
			if fail != nil {
				var b strings.Builder
				for j, op := range ops[:fail.step+1] {
					fmt.Fprintf(&b, "  %d. %s\n", j+1, op)
				}
				t.Fatalf("failed at step %d:\n%s%s", fail.step+1, b.String(), strings.Join(fail.msgs, "\n"))
			}
			if strings.Contains(name, "--force while writes fail") && ran["hashless-forced-pending"] == 0 {
				t.Errorf("the history did not force a pending without its source_hash: ran %v", ran)
			}
			for _, want := range []string{"busy", "save-failure", "hashless", "rollback", "empty-pending", "nest"} {
				if strings.Contains(name, map[string]string{"busy": "unreadable", "save-failure": "commit 1 ", "hashless": "source_hash", "rollback": "rollback to", "empty-pending": "emptied", "nest": "two junctions"}[want]) &&
					!hasPrefixKey(ran, map[string]string{"busy": "busy-locked", "save-failure": "save-failure-fired", "hashless": "hashless-", "rollback": "rollback-explicit", "empty-pending": "empty-pending-fired", "nest": "pending/2-links/parent"}[want]) {
					t.Errorf("the history did not reach its fault: ran %v", ran)
				}
			}
		})
	}
}

func hasPrefixKey(m map[string]int, prefix string) bool {
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}
