package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func upgradeTo(t *testing.T, env svcEnv, src string, body string) projector.Digest {
	t.Helper()
	writeTree(t, src, map[string]string{"SKILL.md": body})
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil || up.Skills[0].Err != nil {
		t.Fatalf("upgrade: %v %+v", err, up.Skills)
	}
	return up.Skills[0].To
}

func objectRevs(t *testing.T, env svcEnv, id SkillID) []projector.Digest {
	t.Helper()
	entries, err := os.ReadDir(env.svc.Paths.SkillObjectsDir(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []projector.Digest
	for _, e := range entries {
		out = append(out, projector.Digest(e.Name()))
	}
	slices.Sort(out)
	return out
}

func sortedDigests(ds ...projector.Digest) []projector.Digest {
	out := slices.Clone(ds)
	slices.Sort(out)
	return out
}

func TestGC_KeepsActiveProjectedAndTheNewestRevisions(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetCodex).Skills[0].Rev
	env.fail[projector.TargetCodex] = errors.New("injected")
	r2 := upgradeTo(t, env, src, "v2\n")
	r3 := upgradeTo(t, env, src, "v3\n")
	r4 := upgradeTo(t, env, src, "v4\n")
	delete(env.fail, projector.TargetCodex)
	stray := env.svc.Paths.ObjectDir("gone", r1)
	writeTree(t, stray, map[string]string{"SKILL.md": "an object no skill records"})
	active := homeSnapshot(env.svc.Paths.ObjectDir("demo", r4))
	pinned := homeSnapshot(env.svc.Paths.ObjectDir("demo", r1))

	dry, err := env.svc.GC(1, true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || len(dry.Deleted) != 2 {
		t.Fatalf("dry run = %+v", dry)
	}
	if got := objectRevs(t, env, "demo"); !reflect.DeepEqual(got, sortedDigests(r1, r2, r3, r4)) {
		t.Fatalf("--dry-run deleted objects: %v", got)
	}

	rep, err := env.svc.GC(1, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Failed) != 0 {
		t.Fatalf("failures = %+v", rep.Failed)
	}
	if got := objectRevs(t, env, "demo"); !reflect.DeepEqual(got, sortedDigests(r1, r3, r4)) {
		t.Errorf("--keep 1 left %v, want active %s, newest other %s and %s, which codex still projects", got, r4, r3, r1)
	}
	if !reflect.DeepEqual(homeSnapshot(env.svc.Paths.ObjectDir("demo", r4)), active) || !reflect.DeepEqual(homeSnapshot(env.svc.Paths.ObjectDir("demo", r1)), pinned) {
		t.Error("Law 6 (GC Reachability Safety): a kept object changed")
	}
	if _, err := os.Stat(filepath.Dir(stray)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the objects of a skill no state records are still there: %v", err)
	}
	var revs []projector.Digest
	for _, r := range env.state(t).Skills["demo"].Revisions {
		revs = append(revs, r.Rev)
	}
	if !reflect.DeepEqual(revs, []projector.Digest{r4, r3, r1}) {
		t.Errorf("revisions = %v", revs)
	}
	if left := stagingLeftovers(t, env.svc.Paths); len(left) != 0 {
		t.Errorf("staging holds %v", left)
	}
}

func TestGC_AFailedDeleteIsReportedAndTheRestGoOn(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	r2 := upgradeTo(t, env, src, "v2\n")
	r3 := upgradeTo(t, env, src, "v3\n")
	locked := errors.New("locked")
	env.svc.rename = func(from, to string) error {
		if from == env.svc.Paths.ObjectDir("demo", r1) {
			return locked
		}
		return os.Rename(from, to)
	}
	rep, err := env.svc.GC(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Failed) != 1 || rep.Failed[0].Object.Rev != r1 || !errors.Is(rep.Failed[0].Err, locked) {
		t.Fatalf("failures = %+v", rep.Failed)
	}
	if len(rep.Deleted) != 1 || rep.Deleted[0].Rev != r2 {
		t.Errorf("deleted = %+v", rep.Deleted)
	}
	if got := objectRevs(t, env, "demo"); !reflect.DeepEqual(got, sortedDigests(r1, r3)) {
		t.Errorf("objects = %v", got)
	}
	if left := stagingLeftovers(t, env.svc.Paths); len(left) != 0 {
		t.Errorf("staging holds %v", left)
	}
}

func TestGC_AnObjectThatCannotBeRemovedAfterTheMoveIsALeftover(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude)
	r2 := upgradeTo(t, env, src, "v2\n")
	env.svc.removeAll = func(string) error { return errors.New("locked") }
	rep, err := env.svc.GC(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Deleted) != 1 || len(rep.Leftover) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if got := objectRevs(t, env, "demo"); !reflect.DeepEqual(got, []projector.Digest{r2}) {
		t.Errorf("objects = %v", got)
	}
	doc, err := env.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(doc.Cleaned, rep.Leftover[0]) {
		t.Errorf("doctor --fix cleaned %v, want %s", doc.Cleaned, rep.Leftover[0])
	}
}

func TestGCWarnsForUnreadableObject(t *testing.T) {
	for how, hide := range unreadableKinds() {
		if how == "open elsewhere" {
			continue
		}
		e := newSvcEnv(t, false)
		if !canHoldUnreadable(e.home) {
			t.Skip("read permissions are not enforced")
		}
		src := e.copySource(t, "demo")
		rev := e.install(t, src, "demo", tClaude).Skills[0].Rev
		upgradeTo(t, e, src.Ref, "next")
		dir := e.svc.Paths.ObjectDir("demo", rev)
		file := filepath.Join(dir, "SKILL.md")
		free, err := hide(file)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := os.Stat(file); err == nil {
				free()
			}
		}()
		for _, dry := range []bool{true, false} {
			rep, err := e.svc.GC(0, dry)
			t.Logf("dry=%t: %+v", dry, rep)
			if err != nil || len(rep.Deleted) != 1 || rep.Deleted[0].Fault != ObjectUnreadable || rep.Deleted[0].Path != dir {
				t.Fatalf("GC: %+v %v", rep, err)
			}
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("object remains: %v", err)
		}
	}
}
