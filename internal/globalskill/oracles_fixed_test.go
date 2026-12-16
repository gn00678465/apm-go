package globalskill

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func fixedHistories() map[string][]oOp {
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
	for _, then := range []opKind{opUpgrade, opDisable, opUninstall, opMove, opDoctor} {
		out["copy: a record without its source_hash beside a normal one, then "+opNames[then]] = []oOp{copies, install("s0"), install("s1"), upstream(2),
			{Kind: opHashless, Then: then, Skill: "s0", Target: ag, Targets: on}, {Kind: opUpgrade, Skill: "s1"}, {Kind: opDisable, Skill: "s1", Targets: on},
			{Kind: opEnable, Skill: "s0", Targets: on, Force: true}}
	}
	return out
}

func TestOracles_FixedHistoriesKeepTheSixLaws(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, ops := range fixedHistories() {
		t.Run(name, func(t *testing.T) {
			ran := map[string]int{}
			fail, _, err := runHistory(parent, oHistory{ops: ops}, ran)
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
			for _, want := range []string{"busy", "save-failure", "hashless", "rollback"} {
				if strings.Contains(name, map[string]string{"busy": "unreadable", "save-failure": "commit 1 ", "hashless": "source_hash", "rollback": "rollback to"}[want]) &&
					!hasPrefixKey(ran, map[string]string{"busy": "busy-locked", "save-failure": "save-failure-fired", "hashless": "hashless-", "rollback": "rollback-explicit"}[want]) {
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
