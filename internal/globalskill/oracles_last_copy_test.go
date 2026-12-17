package globalskill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

const lawLastCopy = "whole skill on disk"

var (
	oGoals      = []string{"main", "pending", "third"}
	oPlaces     = []string{"main", "pending"}
	oLostHashes = []string{"main", "pending", "both"}
	oFaults     = []string{"write 1", "write 2", "write 3", "projections", "removals", "swap"}
)

func (w *oWorld) thirdDir(t string) string { return filepath.Join(w.home, "third", t) }

func wholeAt(dir, s string) bool {
	for rel, want := range versionContent(s, readVersion(dir, s)) {
		if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || string(got) != want {
			return false
		}
	}
	return true
}

func (w *oWorld) wholePlaces() map[mKey][]string {
	out := map[mKey][]string{}
	for _, k := range w.m.allKeys() {
		for _, p := range []string{w.pathAt(dKey{k.t, k.s, 0}), w.pathAt(dKey{k.t, k.s, 1}), filepath.Join(w.thirdDir(k.t), k.s)} {
			if wholeAt(p, k.s) {
				out[k] = append(out[k], p)
			}
		}
	}
	return out
}

func (w *oWorld) runSUT(op oOp) error {
	if !op.Force {
		return w.command(op)
	}
	before := w.wholePlaces()
	err := w.command(op)
	after := w.wholePlaces()
	cfg, cfgErr := w.readConfig()
	if cfgErr != nil {
		w.lost = append(w.lost, fmt.Sprintf("config.yaml: %v", cfgErr))
		return err
	}
	for _, k := range w.m.allKeys() {
		if len(before[k]) > 0 && len(after[k]) == 0 && cfg.desired(k.t, k.s) {
			w.lost = append(w.lost, fmt.Sprintf("%s: %s left no whole %s on %s, it was whole at %v", lawLastCopy, op, k.s, k.t, before[k]))
		}
	}
	return err
}

func (m *model) twoCopies(t, first string) (mKey, bool) {
	for _, s := range nestCandidates(first) {
		k := mKey{t, s}
		rec, has := m.recs[k]
		if !has || !rec.pend || rec.dir == rec.pdir || rec.unproven() || !m.desired(k) || m.failing[t] {
			continue
		}
		main, pending := m.disk[dKey{t, s, rec.dir}], m.disk[dKey{t, s, rec.pdir}]
		if _, ok := m.sourceVersion(s); ok && main.kind == eOurs && main.mode == "copy" && pending.kind == eOurs && pending.mode == "copy" {
			return k, true
		}
	}
	return mKey{}, false
}

func (w *oWorld) arm(fault, t string) func() {
	fail := func() error {
		w.faulted++
		return errCommitFault
	}
	count, n := 0, 0
	switch fault {
	case "projections":
		w.pjFailing[t] = true
	case "removals":
		w.rmFailing[t] = true
	case "swap":
		w.svc.commitFault = func() error {
			if w.swapAborted {
				return fail()
			}
			return nil
		}
		w.swapAborts = true
	default:
		fmt.Sscanf(fault, "write %d", &n)
		w.svc.commitFault = func() error {
			if count++; count == n {
				return fail()
			}
			return nil
		}
	}
	return func() {
		w.pjFailing[t], w.rmFailing[t], w.swapAborts, w.swapAborted, w.svc.commitFault = false, false, false, false, nil
	}
}

func (w *oWorld) runLastCopy(op oOp, nests map[string]int) (oOp, mResult, []string, error) {
	var v []string
	bad := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	t := op.Target
	w.rmFailing[t], w.m.rmFailing[t] = false, false
	then := oOp{Kind: opEnable, Skill: op.Skill, Targets: []string{t}, Force: true}
	k, ok := w.m.twoCopies(t, op.Skill)
	if !ok {
		err := w.runSUT(then)
		return then, w.m.apply(then), v, err
	}
	then.Skill = k.s
	rec := w.m.recs[k]
	places := map[string]int{"main": rec.dir, "pending": rec.pdir, "third": w.m.dir[t]}
	for _, place := range oPlaces {
		if op.Lost == place || op.Lost == "both" {
			if err := w.dropHash(k, place == "pending"); err != nil {
				bad("%v", err)
			}
		}
	}
	rec.nohash, rec.pnohash, rec.status = op.Lost != "pending", op.Lost != "main", "conflict"
	w.m.recs[k] = rec
	if err := removeEntry2(filepath.Join(w.pathAt(dKey{k.t, k.s, places[op.Broken]}), "SKILL.md")); err != nil {
		bad("the harness cannot break the copy: %v", err)
	}
	d := places[op.Goal]
	w.dir[t], w.m.dir[t], w.m.alias[t] = d, d, false
	home := ""
	if d == 1 {
		home = w.skillsDir(t, 1)
	}
	goal := home
	if op.Goal == "third" {
		goal = w.thirdDir(t)
	}
	if err := w.writeOverride(t, goal); err != nil {
		bad("set the skills directory of %s: %v", t, err)
	}
	fired := 0
	for _, fault := range op.Faults {
		was, disarm := w.faulted, w.arm(fault, t)
		w.runSUT(then)
		disarm()
		if w.faulted > was {
			fired++
		}
		if _, err := w.ledger(); err != nil {
			bad("state.json cannot be read after %s failed: %v", fault, err)
		}
	}
	if nests != nil {
		nests["last-copy-to-"+op.Goal+"-broken-"+op.Broken+"-hashless-"+op.Lost]++
		if fired > 1 {
			nests["last-copy-to-"+op.Goal+"-failed-again"]++
		}
	}
	sutErr := w.runSUT(then)
	want := w.m.apply(then)
	if op.Goal == "third" {
		if p := filepath.Join(goal, k.s); !wholeAt(p, k.s) {
			bad("%s: once the faults are gone %s does not hold %s", lawLastCopy, p, k.s)
		}
	}
	if err := w.writeOverride(t, home); err != nil {
		bad("set the skills directory of %s back: %v", t, err)
	}
	if _, err := w.svc.Reconcile(Scope{Targets: []projector.TargetKey{projector.TargetKey(t)}}, false); err != nil {
		bad("Law 1 (Idempotence): the reconcile after the faults failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(w.thirdDir(t), k.s)); !errors.Is(err, os.ErrNotExist) {
		bad("%s is still in the third skills directory: %v", k.s, err)
	}
	want.scope = union(want.scope, w.m.reconcile(onTarget(t), false))
	return oOp{Kind: opMove, Target: t}, want, v, sutErr
}

func TestOracles_FixedHistoriesKeepTheLastWholeSkill(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const target = "antigravity"
	for _, goal := range oGoals {
		for _, broken := range oPlaces {
			for _, lost := range oLostHashes {
				for _, faults := range [][]string{{"write 1", "write 1"}, {"swap", "write 1"}, {"projections", "removals"}} {
					op := oOp{Kind: opLastCopy, Skill: "s0", Target: target, Goal: goal, Broken: broken, Lost: lost, Faults: slices.Clone(faults)}
					h := oHistory{ops: []oOp{{Kind: opSymFail, On: true}, {Kind: opInstall, Skill: "s0", Targets: []string{target}}, op, {Kind: opGC}}}
					t.Run(op.String(), func(t *testing.T) {
						t.Parallel()
						ran := map[string]int{}
						fail, _, err := runHistory(parent, h, ran)
						if err != nil {
							t.Fatal(err)
						}
						if fail != nil {
							t.Fatalf("failed at step %d: %s%s", fail.step+1, historyText(h, fail.step+1), strings.Join(fail.msgs, "\n"))
						}
						if ran["last-copy-to-"+goal+"-broken-"+broken+"-hashless-"+lost] == 0 || ran["last-copy-to-"+goal+"-failed-again"] == 0 {
							t.Errorf("the history did not fail twice with the incomplete copy: ran %v", ran)
						}
					})
				}
			}
		}
	}
}
