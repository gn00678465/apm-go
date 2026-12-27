package globalskill

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestRegistrySkill_RepublishedVersionIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		damage  bool
		install bool
	}{
		"upgrade":                                     {},
		"upgrade with the object gone":                {damage: true},
		"install of the same source":                  {install: true},
		"install of the same source, the object gone": {install: true, damage: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reg := newFakeRegistry(t)
			reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
			e := newSvcEnv(t, false)
			stillClock(e)
			src := Source{Type: SourceRegistry, Ref: reg.ref()}
			first, err := e.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)})
			clean(t, "the first install", first.Reconcile, err)
			reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "two"})
			id := first.Skills[0].ID
			before := e.state(t).Skills[id]
			if tc.damage {
				if err := os.RemoveAll(e.svc.Paths.ObjectDir(id, before.ActiveRev)); err != nil {
					t.Fatal(err)
				}
			}
			objects, ledger := strings.Join(objectTree(e.svc.Paths), "\n"), ledgerFiles(t, e)
			if tc.install {
				_, err = e.svc.Install(InstallRequest{Source: src, Targets: on(tClaude, tOther)})
				if got := ledgerFiles(t, e); got != ledger {
					t.Errorf("config.yaml and state.json changed:\n%s\nwas\n%s", got, ledger)
				}
			} else {
				var res UpgradeResult
				res, err = e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{id}})
				if err != nil {
					t.Fatal(err)
				}
				err = res.Skills[0].Err
			}
			var republished *RepublishedError
			if !errors.As(err, &republished) {
				t.Fatalf("error = %v, want a *RepublishedError", err)
			}
			for _, want := range []string{"acme/demo", "1.0.0", string(before.ActiveRev), string(republished.Served), "uninstall"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not have %q: %v", want, err)
				}
			}
			after := e.state(t).Skills[id]
			if after.ActiveRev != before.ActiveRev || len(after.Revisions) != 1 {
				t.Errorf("the ledger took the content: %+v", after)
			}
			if got := strings.Join(objectTree(e.svc.Paths), "\n"); got != objects {
				t.Errorf("objects/ changed:\n%s\nwas\n%s", got, objects)
			}
		})
	}
}

func TestRegistrySkill_RepublishedVersionIsTakenAfterAnUninstall(t *testing.T) {
	t.Parallel()
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	e := newSvcEnv(t, false)
	src := Source{Type: SourceRegistry, Ref: reg.ref()}
	first, err := e.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)})
	clean(t, "the first install", first.Reconcile, err)
	id := first.Skills[0].ID
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "two"})
	if _, err := e.svc.Uninstall(id, false); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)})
	clean(t, "the install after the uninstall", again.Reconcile, err)
	if got := readSkill(t, e.svc.Paths.ObjectDir(id, again.Skills[0].Rev)); got != "two" {
		t.Errorf("installed %q, want two", got)
	}
}

func TestRegistrySkill_AContentTheLedgerHasForTheVersionIsTaken(t *testing.T) {
	t.Parallel()
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	e := newSvcEnv(t, false)
	first, err := e.svc.Install(InstallRequest{Source: Source{Type: SourceRegistry, Ref: reg.ref()}, Targets: on(tClaude)})
	clean(t, "the first install", first.Reconcile, err)
	id := first.Skills[0].ID
	reg.publish(t, "1.1.0", map[string]string{"SKILL.md": "next"})
	for _, want := range []string{"next", "next"} {
		res, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{id}})
		if err != nil || res.Skills[0].Err != nil {
			t.Fatal(err, res.Skills[0].Err)
		}
		if got := readSkill(t, e.svc.Paths.ObjectDir(id, e.state(t).Skills[id].ActiveRev)); got != want {
			t.Errorf("active content = %q, want %q", got, want)
		}
	}
	st := e.state(t)
	sk := st.Skills[id]
	for i := range sk.Revisions {
		sk.Revisions[i].ResolvedRef = "1.1.0"
	}
	st.Skills[id] = sk
	if err := NewStateStore(e.svc.Paths).Save(st); err != nil {
		t.Fatal(err)
	}
	for _, served := range []string{"next", "one"} {
		reg.publish(t, "1.1.0", map[string]string{"SKILL.md": served})
		res, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{id}})
		if err != nil || res.Skills[0].Err != nil {
			t.Errorf("a ledger with two contents of 1.1.0 refuses %q, one of them: %v, %v", served, err, res.Skills[0].Err)
		}
	}
}
