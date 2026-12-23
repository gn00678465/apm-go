package globalskill

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestInstall_AfterAnUninstallThatLeftAProjectionAnotherSourceIsDeployed(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	ra := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude).Skills[0].Rev
	env.fail[projector.TargetClaude] = errors.New("busy")
	u, err := env.svc.Uninstall("demo", false)
	if err != nil || len(u.Reconcile.Problems()) != 1 {
		t.Fatalf("Uninstall = %+v, %v", u, err)
	}
	if _, ok := env.state(t).Skills["demo"]; !ok {
		t.Fatal("the uninstall dropped the ledger while a projection is still deployed")
	}
	delete(env.fail, projector.TargetClaude)
	if _, err := env.svc.Doctor(true); err != nil {
		t.Fatal(err)
	}
	st := env.state(t)
	if len(st.Projections) != 0 {
		t.Fatalf("doctor --fix left %v", st.Projections)
	}
	if _, ok := st.Skills["demo"]; ok {
		t.Error("removing the last orphan projection left the skill's ledger, so GC keeps its objects")
	}
	if _, err := env.svc.GC(0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(env.svc.Paths.ObjectDir("demo", ra)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GC kept the object of the uninstalled source: %v", err)
	}
	r := env.install(t, Source{Type: SourceLocalCopy, Ref: b}, "demo", projector.TargetClaude)
	data, err := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md"))
	if !r.Skills[0].Fetched || err != nil || string(data) != "B" {
		t.Errorf("reinstall from another source: fetched=%v deployed=%q, %v; want B fetched", r.Skills[0].Fetched, data, err)
	}
}

func TestInstall_AnOrphanOfAnotherSourceDoesNotStopAFreshFetch(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	ra := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude, projector.TargetCodex).Skills[0].Rev
	env.fail[projector.TargetCodex] = errors.New("busy")
	if _, err := env.svc.Uninstall("demo", false); err != nil {
		t.Fatal(err)
	}
	delete(env.fail, projector.TargetCodex)
	r := env.install(t, Source{Type: SourceLocalCopy, Ref: b}, "demo", projector.TargetClaude)
	if !r.Skills[0].Fetched || r.Skills[0].Rev == ra {
		t.Fatalf("Install = %+v, want a new revision of the new source", r)
	}
	if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md")); string(data) != "B" {
		t.Errorf("claude holds %q, want B", data)
	}
	sk := env.state(t).Skills["demo"]
	if sk.ActiveRev != r.Skills[0].Rev || len(sk.Revisions) != 1 || sk.Revisions[0].Rev != r.Skills[0].Rev {
		t.Errorf("a fresh install keeps the revisions of the old source: %+v", sk)
	}
	if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetCodex, Skill: "demo"}]; rec.SourcePath != env.svc.Paths.ObjectDir("demo", ra) {
		t.Errorf("the codex orphan lost its record: %+v", rec)
	}
	if _, err := env.svc.GC(0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(env.svc.Paths.ObjectDir("demo", ra)); err != nil {
		t.Errorf("Law 6 (GC Reachability Safety): GC removed the object the codex orphan links to: %v", err)
	}
}

func TestInstall_StateWithoutConfigIsFetchedAgain(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(map[bool]string{true: "same source", false: "another source"}[same], func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
			rev, _, err := NewObjectStore(env.svc.Paths).Ingest("demo", a)
			if err != nil {
				t.Fatal(err)
			}
			st := State{Skills: map[SkillID]SkillState{"demo": {
				SourceRefResolved: a, SourceRevision: string(rev), RemoteRevision: string(rev), ActiveRev: rev, ContentHash: rev,
				Status: SkillOK, UpdateStatus: UpdateUpToDate, Revisions: []SkillRevision{{Rev: rev, ResolvedRef: "local", ObjectPath: ObjectPath("demo", rev)}},
			}}, Projections: map[ProjectionKey]SkillProjection{}, Discovered: []DiscoveredSkill{}}
			if err := NewStateStore(env.svc.Paths).Save(st); err != nil {
				t.Fatal(err)
			}
			src, want := b, "B"
			if same {
				src, want = a, "A"
			}
			r := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "demo", projector.TargetClaude)
			if !r.Skills[0].Fetched {
				t.Error("the install reused the object an unfinished install left")
			}
			if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md")); string(data) != want {
				t.Errorf("claude holds %q, want %q", data, want)
			}
		})
	}
}

func TestReconcile_PrunesTheLedgerOfAnUninstalledSkillWithNoProjectionLeft(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	env.fail[projector.TargetClaude] = errors.New("busy")
	if _, err := env.svc.Uninstall("demo", false); err != nil {
		t.Fatal(err)
	}
	delete(env.fail, projector.TargetClaude)
	if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	if st := env.state(t); len(st.Projections) != 0 || len(st.Skills) != 0 {
		t.Errorf("after the orphan is removed the ledger holds %+v", st)
	}
}

func checkFields() []string {
	return []string{"remote_revision", "update_status", "last_checked_at", "last_check_error"}
}

func rawState(t *testing.T, env svcEnv) (map[string]any, []byte) {
	t.Helper()
	data, err := os.ReadFile(env.svc.Paths.StateFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out, data
}

var checkFieldValue = regexp.MustCompile(`"(remote_revision|update_status|last_checked_at|last_check_error)": (null|"[^"]*")`)

func maskCheckFields(data []byte) []byte {
	return checkFieldValue.ReplaceAll(data, []byte(`"$1": "<masked>"`))
}

func TestUpgradeCheck_WritesOnlyTheFourCheckFields(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "the check succeeds", true: "the check fails"}[fail], func(t *testing.T) {
			env := newSvcEnv(t, true)
			repo := filepath.Join(env.src, "demo")
			gitRepo(t, repo, map[string]string{"SKILL.md": "v1\n"})
			env.install(t, Source{Type: SourceGit, Ref: repo}, "", projector.TargetClaude)
			gitCommit(t, repo, map[string]string{"SKILL.md": "v2\n"})
			if fail {
				if err := os.RemoveAll(repo); err != nil {
					t.Fatal(err)
				}
			}
			before, beforeRaw := rawState(t, env)
			if _, err := env.svc.Upgrade(UpgradeRequest{All: true, Check: true}); err != nil {
				t.Fatal(err)
			}
			after, afterRaw := rawState(t, env)
			skBefore := before["skills"].(map[string]any)["demo"].(map[string]any)
			skAfter := after["skills"].(map[string]any)["demo"].(map[string]any)
			if reflect.DeepEqual(skBefore["last_checked_at"], skAfter["last_checked_at"]) {
				t.Error("--check did not record when it checked")
			}
			if n := len(checkFieldValue.FindAll(beforeRaw, -1)); n != len(checkFields()) {
				t.Fatalf("the state written by Save holds %d of the %d check fields:\n%s", n, len(checkFields()), beforeRaw)
			}
			if got, want := maskCheckFields(afterRaw), maskCheckFields(beforeRaw); !bytes.Equal(got, want) {
				t.Errorf("--check changed bytes outside %v:\nbefore %s\nafter  %s", checkFields(), want, got)
			}
		})
	}
}

func TestInstall_FromTheConfiguredSourceFetchesWhenTheLedgerHoldsAnother(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	cfg := env.config(t)
	sc := cfg.Skills["demo"]
	sc.Source.Ref = b
	cfg.Skills["demo"] = sc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	r := env.install(t, sc.Source, "demo", projector.TargetClaude)
	if !r.Skills[0].Fetched {
		t.Error("the install reused the object of the source the ledger records")
	}
	if data, err := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md")); err != nil || string(data) != "B" {
		t.Errorf("claude holds %q, %v, want B", data, err)
	}
	sk := env.state(t).Skills["demo"]
	if sk.ActiveRev != r.Skills[0].Rev || len(sk.Revisions) != 1 || sk.SourceRef != b || sk.SourceType != SourceLocalCopy {
		t.Errorf("ledger = %+v, want the new source with one revision", sk)
	}
	r = env.install(t, sc.Source, "demo", projector.TargetClaude)
	if r.Skills[0].Fetched {
		t.Error("a second install of the same source fetched again")
	}
}

func TestUpgradeAndRollback_DoNotMixARevisionOfTheSourceTheLedgerHolds(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A1"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	upgradeTo(t, env, a, "A2")
	cfg := env.config(t)
	sc := cfg.Skills["demo"]
	sc.Source.Ref = b
	cfg.Skills["demo"] = sc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Rollback("demo", ""); err == nil {
		t.Error("rollback went back to a revision of the source the config no longer names")
	}
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil || up.Skills[0].Err != nil {
		t.Fatalf("Upgrade = %+v, %v", up.Skills, err)
	}
	sk := env.state(t).Skills["demo"]
	if len(sk.Revisions) != 1 || sk.Revisions[0].Rev != up.Skills[0].To || sk.SourceRef != b {
		t.Errorf("ledger after the upgrade = %+v, want one revision of the new source", sk)
	}
	if _, err := env.svc.Rollback("demo", ""); err == nil {
		t.Error("rollback found a revision of the old source")
	}
	if data, err := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md")); err != nil || string(data) != "B" {
		t.Errorf("claude holds %q, %v, want B", data, err)
	}
}

func TestUpgradeCheck_WithNoLedgerWritesNothing(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	cfg := Config{Skills: map[SkillID]SkillConfig{"demo": {Kind: KindSkill, Name: "demo", Enabled: true, Source: Source{Type: SourceLocalCopy, Ref: src}}}, Targets: map[projector.TargetKey]TargetConfig{}}
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	res, err := env.svc.Upgrade(UpgradeRequest{All: true, Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 1 || res.Skills[0].Remote == "" {
		t.Errorf("Upgrade --check = %+v", res.Skills)
	}
	if _, data := rawState(t, env); data != nil {
		t.Errorf("--check created a ledger: %s", data)
	}
	if _, err := os.Stat(env.svc.Paths.ObjectsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--check wrote objects: %v", err)
	}
}
