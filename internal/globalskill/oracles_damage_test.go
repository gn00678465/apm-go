package globalskill

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var usedFiles = map[string]string{"notes/__pycache__/a.pyc": "x", ".DS_Store": "x"}

func genDamage(rng *rand.Rand) oOp {
	return oOp{Kind: opDamage, Skill: oSkills[rng.IntN(len(oSkills)-1)], Broken: oDamages[rng.IntN(len(oDamages))], On: rng.IntN(3) != 0, Keep: rng.IntN(4)}
}

func (m *model) userBroke(s string, v int) bool {
	return v > 0 && (!m.objects[s][v] || m.damaged[s][v] == dmgNoSkill)
}

func (w *oWorld) objectVersion(dir, s string) int {
	if v, ok := w.objectVer[dir]; ok {
		return v
	}
	return readVersion(dir, s)
}

func (m *model) damageFindings() map[string]string {
	out := map[string]string{}
	for _, s := range oSkills {
		sk, ok := m.st[s]
		if !m.cfg[s] || s == oLinkSkill || !ok {
			continue
		}
		vs := []int{sk.active}
		for k, rec := range m.recs {
			if k.s != s {
				continue
			}
			if vs = append(vs, rec.version); rec.pend {
				vs = append(vs, rec.pver)
			}
		}
		for _, v := range vs {
			at := fmt.Sprintf("%s v%d", s, v)
			switch {
			case !m.objects[s][v] && v == sk.active:
				out[at] = "missing-object"
			case m.objects[s][v] && !m.whole(s, v):
				out[at] = "modified-object"
			}
		}
	}
	return out
}

func (r mRec) blaming(v int) mRec {
	if r = r.marked("error"); !r.unproven() {
		r.blames = v
	}
	return r
}

func (m *model) stillDeployed(k mKey, rec mRec) bool {
	here := func(r mRec) bool { return matchesRecord(m.disk[dKey{k.t, k.s, r.dir}], r) }
	return here(rec) || rec.pend && here(rec.pending())
}

func (m *model) stopBlaming(k mKey, rec mRec) {
	if rec.blames = 0; !rec.pend {
		rec.status = "ok"
	}
	m.recs[k] = rec
}

func (m *model) contentIsWhole(skills []string, reconciled []mKey) {
	for k, rec := range m.recs {
		sk := m.st[k.s]
		if k.s == oLinkSkill || !slices.Contains(skills, k.s) || slices.Contains(reconciled, k) {
			continue
		}
		uses := rec.version == sk.active || rec.pend && rec.pver == sk.active
		if uses && rec.blames == sk.active && m.stillDeployed(k, rec) {
			m.stopBlaming(k, rec)
		}
	}
}

func (m *model) markDamaged(reconciled []mKey) {
	found := m.damageFindings()
	for k, rec := range m.recs {
		if k.s == oLinkSkill || !m.desired(k) || slices.Contains(reconciled, k) || !m.stillDeployed(k, rec) {
			continue
		}
		used := []int{rec.version}
		if rec.pend {
			used = append(used, rec.pver)
		}
		damaged := slices.IndexFunc(used, func(v int) bool { return found[fmt.Sprintf("%s v%d", k.s, v)] != "" })
		switch {
		case damaged >= 0:
			m.recs[k] = rec.blaming(used[damaged])
		case rec.blames != 0 && slices.Contains(used, rec.blames) && m.whole(k.s, rec.blames):
			m.stopBlaming(k, rec)
		}
	}
}

func (w *oWorld) damageDiffs(op oOp, rep DoctorReport, want map[string]string) []string {
	got := map[string]string{}
	for _, f := range rep.Findings {
		if kind := string(f.Kind); strings.HasSuffix(kind, "-object") {
			got[fmt.Sprintf("%s v%d", f.Key.Skill, w.objectVersion(f.Path, string(f.Key.Skill)))] = kind
		}
	}
	w.damages["doctor-reported"] += len(got)
	if maps.Equal(got, want) {
		return nil
	}
	return []string{fmt.Sprintf("Law 4 (Immutable Upgrade & Rollback): %s reports the damaged objects %v, want %v", op, got, want)}
}

func (w *oWorld) damageObject(op oOp) error {
	v, ok := w.m.damage(op)
	if !ok {
		return nil
	}
	for p, ver := range w.objectVer {
		if ver != v || filepath.Base(filepath.Dir(p)) != op.Skill {
			continue
		}
		var err error
		switch op.Broken {
		case dmgChanged:
			err = os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("changed by the user\n"), 0o644)
		case dmgNoSkill:
			err = os.Remove(filepath.Join(p, "SKILL.md"))
		case dmgLost:
			err = os.Remove(filepath.Join(p, "notes", "detail.txt"))
		case dmgExtra:
			err = writeFiles(p, map[string]string{"notes/mine.txt": "mine"})
		case dmgUsed:
			err = writeFiles(p, usedFiles)
		case dmgGone:
			err = os.RemoveAll(p)
		case dmgLink:
			err = linkToSameContent(filepath.Join(p, "notes", "detail.txt"), filepath.Join(filepath.Dir(w.home), "elsewhere"))
		}
		w.damages[op.Broken]++
		if op.Broken == dmgGone {
			delete(w.hurt, p)
		} else {
			w.hurt[p] = fingerprint(p)
		}
		return err
	}
	return nil
}

func linkToSameContent(file, elsewhere string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := writeFiles(elsewhere, map[string]string{"same.txt": string(data)}); err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	if !canMakeSymlinks(elsewhere) {
		return os.WriteFile(file, []byte("changed by the user\n"), 0o644)
	}
	return os.Symlink(filepath.Join(elsewhere, "same.txt"), file)
}

func TestOracles_FixedHistoriesOverDamagedObjects(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	on := []string{"claude", "antigravity"}
	install := oOp{Kind: opInstall, Skill: "s0", Targets: on}
	enable := oOp{Kind: opEnable, Skill: "s0", Targets: []string{"codex"}}
	upgrade := oOp{Kind: opUpgrade, Skill: "s0"}
	next := oOp{Kind: opUpstream, Skill: "s0", Version: 2}
	for _, broken := range oDamages {
		damage := oOp{Kind: opDamage, Skill: "s0", Broken: broken, On: true}
		older := oOp{Kind: opDamage, Skill: "s0", Broken: broken}
		for name, ops := range map[string][]oOp{
			"install puts it back":              {install, damage, enable, {Kind: opDoctor, Fix: true}, install, enable},
			"install --force puts it back":      {install, damage, {Kind: opInstall, Skill: "s0", Targets: on, Force: true}},
			"upgrade puts it back":              {install, damage, enable, upgrade},
			"an upgrade to another revision":    {install, damage, next, upgrade, {Kind: opRollback, Skill: "s0"}, {Kind: opGC}},
			"an install after the source moved": {install, damage, next, install},
			"rollback to it":                    {install, next, upgrade, older, {Kind: opRollback, Skill: "s0"}, {Kind: opDoctor, Fix: true}},
			"a move of the skills directory":    {install, damage, {Kind: opMove, Target: "claude"}, {Kind: opMove, Target: "claude"}, install},
			"disable and uninstall":             {install, damage, {Kind: opDisable, Skill: "s0", Targets: []string{"claude"}}, {Kind: opUninstall, Skill: "s0"}},
			"copies":                            {{Kind: opSymFail, On: true}, install, damage, enable, {Kind: opDoctor, Fix: true}, install},
			"another target puts it back":       {install, damage, {Kind: opDoctor, Fix: true}, {Kind: opInstall, Skill: "s0", Targets: []string{"claude"}}, {Kind: opDoctor, Fix: true}},
			"a copy on another target": {{Kind: opSymFail, On: true}, install, damage, {Kind: opDoctor, Fix: true},
				{Kind: opInstall, Skill: "s0", Targets: []string{"claude"}}},
			"a batch on another target": {{Kind: opBatchInstall, Skills: []string{"s0", "s2"}, Targets: on}, damage, {Kind: opDoctor, Fix: true},
				{Kind: opBatchInstall, Skills: []string{"s0", "s2"}, Targets: []string{"claude"}}},
			"a batch": {{Kind: opBatchInstall, Skills: []string{"s0", "s2"}, Targets: on}, damage,
				{Kind: opBatchInstall, Skills: []string{"s0", "s2"}, Targets: on}},
		} {
			t.Run(broken+"/"+name, func(t *testing.T) {
				t.Parallel()
				h, ran := oHistory{ops: ops}, map[string]int{}
				fail, _, err := runHistory(parent, h, ran)
				if err != nil {
					t.Fatal(err)
				}
				if fail != nil {
					t.Fatalf("failed at step %d: %s%s", fail.step+1, historyText(h, fail.step+1), strings.Join(fail.msgs, "\n"))
				}
				if ran["damage:"+broken] == 0 {
					t.Error("the history damaged no object")
				}
				puts := strings.HasSuffix(name, "puts it back") || slices.Contains([]string{"copies", "a batch", "a copy on another target", "a batch on another target"}, name)
				if want := puts && broken != dmgUsed && broken != dmgGone; want != (ran["damage:put-back"] > 0) && puts {
					t.Errorf("put back %d objects, want one: %v", ran["damage:put-back"], want)
				}
			})
		}
	}
}
