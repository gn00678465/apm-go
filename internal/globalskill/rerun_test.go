package globalskill

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func rerunFixture(t *testing.T, link bool) (svcEnv, projector.Digest) {
	t.Helper()
	e := newSvcEnv(t, link)
	src := e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})
	first := e.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetKeys()...).Skills[0].Rev
	for _, v := range []string{"v2", "v3"} {
		writeTree(t, src, map[string]string{"SKILL.md": v})
		if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
			t.Fatal(err)
		}
	}
	return e, first
}

func TestRerunEachWrite(t *testing.T) {
	for _, op := range []string{"rollback", "explicit", "uninstall", "lost", "lost-links"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			for n := 1; n <= 20; n++ {
				lost := op == "lost" || op == "lost-links"
				e, first := rerunFixture(t, op == "lost-links")
				copied, least := map[projector.TargetKey]bool{}, 2
				if lost {
					for _, tk := range projector.TargetKeys() {
						_, err := os.Readlink(e.target(tk, "demo"))
						copied[tk] = err != nil
					}
					if !slices.Contains(slices.Collect(maps.Values(copied)), false) {
						least = 1
					}
					if err := os.Remove(e.svc.Paths.StateFile()); err != nil {
						t.Fatal(err)
					}
				}
				calls := 0
				fault := func() error {
					calls++
					if calls == n {
						return errors.New("write stopped")
					}
					return nil
				}
				broken := e.svc
				broken.stateFault, broken.configFault = fault, fault
				remove := op == "uninstall" || lost
				run := func(s Service) error {
					if remove {
						res, err := s.Uninstall("demo", false)
						if len(res.Reconcile.Problems()) > 0 {
							t.Fatalf("%+v", res)
						}
						return err
					}
					var rev projector.Digest
					if op == "explicit" {
						rev = first
					}
					res, err := s.Rollback("demo", rev)
					if len(res.Reconcile.Problems()) > 0 {
						t.Fatalf("%+v", res)
					}
					return err
				}
				err := run(broken)
				if calls < n {
					if err != nil || n <= least {
						t.Fatalf("write %d: %v", n, err)
					}
					return
				}
				if err == nil {
					t.Fatalf("write %d failure ignored", n)
				}
				if err := run(e.svc); err != nil {
					t.Fatalf("retry after write %d: %v", n, err)
				}
				st := e.state(t)
				if remove && (len(st.Skills) != 0 || len(st.Projections) != 0 || len(e.config(t).Skills) != 0 || !isMissing(e.svc.Paths.SkillObjectsDir("demo"))) {
					t.Fatalf("write %d: incomplete removal", n)
				}
				for _, tk := range projector.TargetKeys() {
					p := e.target(tk, "demo")
					if remove {
						if copied[tk] {
							if b, err := os.ReadFile(filepath.Join(p, "SKILL.md")); err != nil || string(b) != "v3" {
								t.Fatalf("write %d: the copy %s has %q: %v", n, p, b, err)
							}
							continue
						}
						if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("write %d: %s remains", n, p)
						}
						continue
					}
					want := "v2"
					if op == "explicit" {
						want = "v1"
					}
					b, err := os.ReadFile(filepath.Join(p, "SKILL.md"))
					rec := st.Projections[ProjectionKey{Target: tk, Skill: "demo"}]
					if err != nil || string(b) != want || rec.Status != ProjectionOK || rec.Pending != nil || rec.SourceHash != st.Skills["demo"].ActiveRev {
						t.Fatalf("write %d: %s got %s, want %s (%v)", n, tk, b, want, err)
					}
				}
			}
			t.Fatal("unbounded writes")
		})
	}
}

func TestRerunDoctor(t *testing.T) {
	for _, fix := range []bool{true, false} {
		t.Run(fmt.Sprint(fix), func(t *testing.T) {
			e, _ := rerunFixture(t, true)
			e.fail[projector.TargetCodex] = errors.New("busy")
			res, err := e.svc.Rollback("demo", "")
			if err != nil || len(res.Reconcile.Problems()) != 1 {
				t.Fatalf("%+v %v", res, err)
			}
			clear(e.fail)
			rep, err := e.svc.Doctor(fix)
			if err != nil || !slices.ContainsFunc(rep.Findings, func(f Finding) bool {
				return f.Key.Target == projector.TargetCodex && f.Kind.Fixable() && f.Detail != ""
			}) {
				t.Errorf("findings %+v %v", rep.Findings, err)
			}
			if !fix {
				if _, err := e.svc.Rollback("demo", ""); err != nil {
					t.Fatal(err)
				}
			}
			for _, tk := range projector.TargetKeys() {
				b, err := os.ReadFile(filepath.Join(e.target(tk, "demo"), "SKILL.md"))
				if err != nil || string(b) != "v2" {
					t.Errorf("%s: %s %v", tk, b, err)
				}
			}
		})
	}
}

func TestRerunLostLedger(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			e, _ := rerunFixture(t, false)
			other := e.skillDir(t, "other", map[string]string{"SKILL.md": "keep"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: other}, "", projector.TargetClaude)
			if err := os.Remove(e.svc.Paths.StateFile()); err != nil {
				t.Fatal(err)
			}
			p := e.target(projector.TargetClaude, "demo")
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
			dir := e.svc.Paths.SkillObjectsDir("demo")
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(dir, entries[0].Name())
			link(t, src, p)
			copyPath := e.target(projector.TargetAntigravity, "demo")
			res, err := e.svc.Uninstall("demo", false)
			if err != nil || !strings.Contains(fmt.Sprint(res.Warnings), copyPath) {
				t.Errorf("uninstall %v %v", res.Warnings, err)
			}
			if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
				t.Error("link remains")
				return
			}
			for path, want := range map[string]string{copyPath: "v3", e.target(projector.TargetClaude, "other"): "keep"} {
				b, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
				if err != nil || string(b) != want {
					t.Fatalf("%s %s %v", path, b, err)
				}
			}
			if err := os.MkdirAll(src, 0755); err != nil {
				t.Fatal(err)
			}
			link(t, src, p)
			foreign := filepath.Join(filepath.Dir(p), "mine")
			link(t, src, foreign)
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			for _, fix := range []bool{false, true} {
				rep, err := e.svc.Doctor(fix)
				if err != nil || !slices.ContainsFunc(rep.Findings, func(f Finding) bool { return f.Kind == FindingDanglingLink && f.Path == p }) {
					t.Fatalf("doctor %+v %v", rep, err)
				}
				if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) != fix {
					t.Fatalf("fix=%t: %v", fix, err)
				}
				if _, err := os.Lstat(foreign); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRerunEachTarget(t *testing.T) {
	for _, tk := range projector.TargetKeys() {
		for _, op := range []string{"rollback", "explicit", "uninstall", "lost"} {
			for _, link := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/%t", tk, op, link), func(t *testing.T) {
					t.Parallel()
					e, first := rerunFixture(t, link)
					remove := op == "uninstall" || op == "lost"
					if op == "lost" {
						if err := os.Remove(e.svc.Paths.StateFile()); err != nil {
							t.Fatal(err)
						}
						if target, err := os.Readlink(e.target(tk, "demo")); err != nil || target == "" {
							t.Skip("a copy is not proven to be apm-go's")
						}
					}
					run := func() int {
						if remove {
							res, err := e.svc.Uninstall("demo", false)
							if err != nil {
								t.Fatal(err)
							}
							return len(res.Reconcile.Problems())
						}
						rev := projector.Digest("")
						if op == "explicit" {
							rev = first
						}
						res, err := e.svc.Rollback("demo", rev)
						if err != nil {
							t.Fatal(err)
						}
						return len(res.Reconcile.Problems())
					}
					e.fail[tk] = errors.New("busy")
					for range 2 {
						if n := run(); n != 1 {
							t.Fatalf("%d problems while %s fails, want 1", n, tk)
						}
					}
					clear(e.fail)
					if n := run(); n != 0 {
						t.Fatalf("the rerun has %d problems", n)
					}
					if remove {
						if _, err := os.Lstat(e.target(tk, "demo")); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("%s remains: %v", tk, err)
						}
						if !isMissing(e.svc.Paths.SkillObjectsDir("demo")) {
							t.Fatal("the objects remain")
						}
						return
					}
					want := map[string]string{"rollback": "v2", "explicit": "v1"}[op]
					for _, k := range projector.TargetKeys() {
						if b, err := os.ReadFile(filepath.Join(e.target(k, "demo"), "SKILL.md")); err != nil || string(b) != want {
							t.Errorf("%s has %q, want %s: %v", k, b, want, err)
						}
					}
				})
			}
		}
	}
}

func TestRerunRollbackAfterAPartialUpgradeGoesToThePreviousRevision(t *testing.T) {
	e, _ := rerunFixture(t, true)
	writeTree(t, filepath.Join(e.src, "demo"), map[string]string{"SKILL.md": "v4"})
	e.fail[projector.TargetCodex] = errors.New("busy")
	if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
		t.Fatal(err)
	}
	clear(e.fail)
	for _, want := range []string{"v3", "v2"} {
		if _, err := e.svc.Rollback("demo", ""); err != nil {
			t.Fatal(err)
		}
		for _, k := range projector.TargetKeys() {
			if b, err := os.ReadFile(filepath.Join(e.target(k, "demo"), "SKILL.md")); err != nil || string(b) != want {
				t.Errorf("%s has %q, want %s: %v", k, b, want, err)
			}
		}
	}
}

func TestRerunDoctorFinishesARollbackToARevisionOutsideTheConstraint(t *testing.T) {
	e := newSvcEnv(t, true)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "v1"})
	e.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", projector.TargetKeys()...)
	first := e.state(t).Skills["demo"].ActiveRev
	reg.publish(t, "2.0.0", map[string]string{"SKILL.md": "v2"})
	if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
		t.Fatal(err)
	}
	cfg := e.config(t)
	sk := cfg.Skills["demo"]
	sk.Source.Version = "^2.0.0"
	cfg.Skills["demo"] = sk
	if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	e.fail[projector.TargetCodex] = errors.New("busy")
	if _, err := e.svc.Rollback("demo", first); err != nil {
		t.Fatal(err)
	}
	clear(e.fail)
	if _, err := e.svc.Doctor(true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(e.target(projector.TargetCodex, "demo"), "SKILL.md")); err != nil || string(b) != "v1" {
		t.Errorf("codex has %q, want v1: %v", b, err)
	}
}

func TestRerunUninstallLeavesOtherSkills(t *testing.T) {
	e, _ := rerunFixture(t, true)
	if _, err := e.svc.Uninstall("DEMO", false); err == nil {
		t.Error("a skill id that differs in case was uninstalled")
	}
	if _, err := e.svc.Uninstall("never", false); err == nil {
		t.Error("a skill that was never installed was uninstalled")
	}
	if err := os.Remove(e.svc.Paths.StateFile()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Uninstall("DEMO", false); err == nil {
		t.Error("a skill id that differs in case was uninstalled without state.json")
	}
	if _, err := e.svc.GC(0, false); err != nil {
		t.Fatal(err)
	}
	for _, k := range projector.TargetKeys() {
		if b, err := os.ReadFile(filepath.Join(e.target(k, "demo"), "SKILL.md")); err != nil || string(b) != "v3" {
			t.Errorf("%s has %q, want v3: %v", k, b, err)
		}
	}
}

func TestRerunUninstallAfterTheStoreCouldNotBeEmptied(t *testing.T) {
	e, _ := rerunFixture(t, true)
	stuck := e.svc
	stuck.rename = func(string, string) error { return errors.New("busy") }
	res, err := stuck.Uninstall("demo", false)
	if err != nil || len(res.Warnings) == 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := e.svc.Uninstall("demo", false); err != nil {
		t.Fatal(err)
	}
	if !isMissing(e.svc.Paths.SkillObjectsDir("demo")) {
		t.Error("the objects remain")
	}
}
