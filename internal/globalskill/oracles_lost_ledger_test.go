package globalskill

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	ownLedgerLost     = "state.json is deleted"
	ownOtherCase      = "the user puts a link of the same name in upper case there"
	ownSameName       = "the user makes the link by hand"
	ownObjectsLinked  = "objects becomes a link to another directory"
	ownSkillLinked    = "the skill's directory in objects becomes a link to another directory"
	ownLinkedEmptied  = "that other directory is emptied"
	ownFileInObjects  = "the user puts a file at the skill's place in objects"
	ownLinkInObjects  = "the user puts a link at the skill's place in objects"
	ownStoreLinkEntry = "link into the store"
	ownContentGone    = "the skill's directory in objects is deleted"
	ownRevisionGone   = "the revisions in the skill's directory in objects are deleted"
	ownStoreDenied    = "objects cannot be read"
	ownSkillDenied    = "the skill's directory in objects cannot be read"
)

func (m *model) placed(s string) bool { return len(m.objects[s]) > 0 || m.emptied[s] }

func (m *model) stored(s string) bool { return m.placed(s) && !m.linked[s] }

func (m *model) ownership(op oOp) {
	switch op.Edit {
	case ownLedgerLost:
		m.st, m.recs, m.discovered = map[string]*mSkill{}, map[mKey]mRec{}, []string{}
	case ownOtherCase, ownSameName:
		m.disk[m.here(mKey{op.Target, op.Skill})] = mEntry{kind: eUser, userKind: ownStoreLinkEntry}
	case ownObjectsLinked:
		for _, s := range oSkills {
			m.linked[s] = true
		}
	case ownSkillLinked:
		m.linked[op.Skill] = true
	case ownLinkedEmptied, ownContentGone, ownRevisionGone:
		m.objects[op.Skill] = map[int]bool{}
		m.emptied[op.Skill] = op.Edit != ownContentGone
	}
}

func (w *oWorld) ownership(op oOp) error {
	outside := filepath.Join(w.base, "outside")
	place := filepath.Join(w.objectsDir(), op.Skill)
	linkAway := func(p string) error {
		return errors.Join(os.Rename(p, outside), makeDirLink(outside, p, op.Junction || !w.canSym))
	}
	defer w.m.ownership(op)
	switch op.Edit {
	case ownLedgerLost:
		return os.Remove(w.svc.Paths.StateFile())
	case ownOtherCase, ownSameName:
		p := w.pathAt(w.tamperAt(op))
		made := p
		if op.Edit == ownOtherCase {
			made = filepath.Join(filepath.Dir(p), strings.ToUpper(op.Skill))
		}
		object := ""
		for o, v := range w.objectVer {
			if filepath.Dir(o) == place && w.m.objects[op.Skill][v] {
				object = o
			}
		}
		if err := errors.Join(removeEntry2(p), os.MkdirAll(filepath.Dir(p), 0o755)); err != nil {
			return err
		}
		if err := makeDirLink(object, made, op.Junction || !w.canSym); err != nil {
			return err
		}
		w.users[p], w.userKinds[p] = fingerprint(p), ownStoreLinkEntry
		return nil
	case ownObjectsLinked:
		return linkAway(w.objectsDir())
	case ownSkillLinked:
		return linkAway(place)
	case ownContentGone:
		return os.RemoveAll(place)
	case ownLinkedEmptied, ownRevisionGone:
		revs, err := filepath.Glob(filepath.Join(place, "*"))
		for _, p := range revs {
			err = errors.Join(err, os.RemoveAll(p))
		}
		return err
	case ownFileInObjects:
		if err := os.WriteFile(place, []byte("mine"), 0o644); err != nil {
			return err
		}
	case ownLinkInObjects:
		if err := errors.Join(os.Mkdir(outside, 0o755), makeDirLink(outside, place, op.Junction || !w.canSym)); err != nil {
			return err
		}
	}
	w.users[place] = fingerprint(place)
	return nil
}

func TestOracles_FixedHistoriesWithoutARecord(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folds := ignoresCase(t)
	kinds := []bool{false}
	if runtime.GOOS == "windows" {
		kinds = append(kinds, true)
	}
	for _, junction := range kinds {
		own := func(what string) oOp {
			return oOp{Kind: opOwnership, Skill: "s0", Target: "claude", Edit: what, Junction: junction}
		}
		never := func(what string) oOp { op := own(what); op.Skill = "s1"; return op }
		uninstall, fix := oOp{Kind: opUninstall, Skill: "s0"}, oOp{Kind: opDoctor, Fix: true}
		denied := func(op oOp, what string) oOp { op.Denied = what; return op }
		start := []oOp{{Kind: opInstall, Skill: "s2", Targets: oTargets}, {Kind: opInstall, Skill: "s0", Targets: oTargets}}
		if junction {
			start = slices.Insert(start, 0, oOp{Kind: opSymFail, On: true})
		}
		some := slices.Clone(start)
		some[len(some)-1].Targets = []string{"codex"}
		histories := map[string][]oOp{
			"uninstall":                                 append(slices.Clone(start), own(ownLedgerLost), uninstall, uninstall),
			"a link in another case":                    append(slices.Clone(start), own(ownLedgerLost), own(ownOtherCase), uninstall, uninstall),
			"a link the ledger would have":              append(slices.Clone(some), own(ownSameName), uninstall),
			"objects linked":                            append(slices.Clone(start), own(ownLedgerLost), own(ownObjectsLinked), uninstall, uninstall),
			"the skill's objects linked":                append(slices.Clone(start), own(ownLedgerLost), own(ownSkillLinked), uninstall, uninstall),
			"the skill's objects linked, doctor":        append(slices.Clone(start), own(ownLedgerLost), own(ownSkillLinked), uninstall, own(ownLinkedEmptied), fix),
			"a file in objects":                         append(slices.Clone(start), never(ownFileInObjects), oOp{Kind: opUninstall, Skill: "s1"}, oOp{Kind: opUninstall, Skill: "s1"}),
			"a link in another case, then doctor":       append(slices.Clone(start), own(ownLedgerLost), own(ownOtherCase), uninstall, oOp{Kind: opGC}, fix, fix),
			"a link the ledger would have, then doctor": append(slices.Clone(some), own(ownSameName), uninstall, oOp{Kind: opGC}, fix, uninstall),
			"the content deleted too":                   append(slices.Clone(start), own(ownLedgerLost), own(ownContentGone), fix, uninstall, uninstall, fix),
			"the revisions deleted too":                 append(slices.Clone(start), own(ownLedgerLost), own(ownRevisionGone), uninstall, uninstall, fix),
			"objects denied, a link in another case":    append(slices.Clone(start), own(ownLedgerLost), own(ownOtherCase), denied(uninstall, ownStoreDenied), uninstall),
			"objects denied, doctor":                    append(slices.Clone(start), own(ownLedgerLost), own(ownRevisionGone), denied(fix, ownStoreDenied), denied(uninstall, ownStoreDenied), uninstall),
			"the skill's objects denied":                append(slices.Clone(start), denied(uninstall, ownSkillDenied), own(ownLedgerLost), denied(uninstall, ownSkillDenied), uninstall),
			"the content deleted, objects denied":       append(slices.Clone(start), own(ownContentGone), denied(uninstall, ownStoreDenied), uninstall),
			"never installed, objects denied":           append(slices.Clone(start), denied(oOp{Kind: opUninstall, Skill: "s1"}, ownStoreDenied), oOp{Kind: opUninstall, Skill: "s1"}),
			"a link in objects":                         append(slices.Clone(start), never(ownLinkInObjects), oOp{Kind: opUninstall, Skill: "s1"}, oOp{Kind: opUninstall, Skill: "s1"}),
		}
		for _, name := range slices.Sorted(maps.Keys(histories)) {
			t.Run(fmt.Sprintf("junction=%t/%s", junction, name), func(t *testing.T) {
				if strings.Contains(name, "case") && !folds {
					t.Skip("this file system tells names apart by case")
				}
				if strings.Contains(name, "denied") && os.Geteuid() == 0 {
					t.Skip("file modes do not bind root")
				}
				t.Parallel()
				h := oHistory{ops: histories[name]}
				fail, _, err := runHistory(parent, h, map[string]int{})
				if err != nil {
					t.Fatal(err)
				}
				if fail != nil {
					t.Fatalf("failed at step %d: %s%s", fail.step+1, historyText(h, fail.step+1), strings.Join(fail.msgs, "\n"))
				}
			})
		}
	}
}
