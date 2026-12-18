package globalskill

import (
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

const (
	tClaude      = projector.TargetClaude
	tCodex       = projector.TargetCodex
	tAntigravity = projector.TargetAntigravity
)

func pk(t projector.TargetKey, id SkillID) ProjectionKey { return ProjectionKey{Target: t, Skill: id} }

func on(ts ...projector.TargetKey) []projector.TargetKey { return ts }

func ids(s ...SkillID) []SkillID { return s }

func (e svcEnv) copySource(t *testing.T, name string) Source {
	t.Helper()
	return Source{Type: SourceLocalCopy, Ref: e.skillDir(t, name, map[string]string{"SKILL.md": name + " one"})}
}

func (e svcEnv) edit(t *testing.T, fn func(*Config)) {
	t.Helper()
	cfg := e.config(t)
	if cfg.Groups == nil {
		cfg.Groups = map[GroupID]GroupConfig{}
	}
	fn(&cfg)
	if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func (e svcEnv) register(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		e.install(t, e.copySource(t, name), name, tClaude)
		if _, err := e.svc.Disable(SkillID(name), on(tClaude)); err != nil {
			t.Fatal(err)
		}
	}
	e.edit(t, func(c *Config) { c.Targets = map[projector.TargetKey]TargetConfig{} })
	*e.requests = nil
}

func clean(t *testing.T, what string, rep ReconcileReport, err error) {
	t.Helper()
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("%s = %+v, %v", what, rep.Results, err)
	}
}

func wantTarget(t *testing.T, e svcEnv, target projector.TargetKey, want TargetConfig) {
	t.Helper()
	got := e.config(t).Targets[target]
	if !sameTarget(got, want) {
		t.Errorf("targets.%s = %+v, want %+v", target, got, want)
	}
}

func wantKeys(t *testing.T, what string, got []ProjectionKey, want ...ProjectionKey) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func sourceKeys(s []KeySource) []ProjectionKey {
	var out []ProjectionKey
	for _, k := range s {
		out = append(out, k.Key)
	}
	return out
}

type storeFiles struct{ config, state string }

func files(t *testing.T, e svcEnv) storeFiles {
	t.Helper()
	return storeFiles{fileBytes(t, e.svc.Paths.ConfigFile()), fileBytes(t, e.svc.Paths.StateFile())}
}

func targetDirs(e svcEnv) map[string]string {
	out := map[string]string{}
	for _, t := range projector.TargetKeys() {
		maps.Copy(out, homeSnapshot(filepath.Dir(e.target(t, "x"))))
	}
	return out
}

func TestCreateGroup(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "a", "b")
	if err := e.svc.CreateGroup("empty", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CreateGroup("Go-Dev", ids("b", "a")); err != nil {
		t.Fatal(err)
	}
	want := map[GroupID]GroupConfig{"empty": {}, "Go-Dev": {Skills: ids("b", "a")}}
	if got := e.config(t).Groups; !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %+v, want %+v", got, want)
	}
	before := files(t, e)
	for name, c := range map[string]struct {
		g    GroupID
		ids  []SkillID
		want string
	}{
		"taken":                 {"empty", nil, "already exists"},
		"taken in another case": {"go-dev", nil, "group Go-Dev already exists"},
		"bad name":              {"a/b", nil, "invalid group name"},
		"unknown skill":         {"new", ids("a", "ghost"), "ghost"},
		"repeated skill":        {"new", ids("a", "a"), "listed twice"},
	} {
		if err := e.svc.CreateGroup(c.g, c.ids); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: CreateGroup = %v, want %q", name, err, c.want)
		}
	}
	if got := files(t, e); got != before {
		t.Errorf("a refused CreateGroup changed the files:\n%s", got.config)
	}
	if len(*e.requests) != 0 {
		t.Errorf("CreateGroup reconciled: %+v", *e.requests)
	}
}

func TestDeleteGroup(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "a")
	if err := e.svc.DeleteGroup("g"); err == nil {
		t.Error("DeleteGroup of a group that does not exist succeeded")
	}
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("a")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Exclude: ids("a")}
		c.Targets[tAntigravity] = TargetConfig{Groups: []GroupID{"g"}}
	})
	before := files(t, e)
	err := e.svc.DeleteGroup("g")
	var inUse *GroupInUseError
	if !errors.As(err, &inUse) {
		t.Fatalf("DeleteGroup = %v, want a GroupInUseError", err)
	}
	if inUse.Group != "g" || !slices.Equal(inUse.Targets, on(tClaude, tAntigravity)) {
		t.Errorf("error = %+v, want g on claude and the disabled antigravity", inUse)
	}
	if got := files(t, e); got != before {
		t.Error("the refused DeleteGroup changed a file")
	}
	for _, target := range on(tClaude, tAntigravity) {
		res, err := e.svc.DisableGroup("g", on(target))
		clean(t, "DisableGroup", res.Reconcile, err)
	}
	if err := e.svc.DeleteGroup("g"); err != nil {
		t.Fatal(err)
	}
	if got := e.config(t).Groups; len(got) != 0 {
		t.Errorf("groups = %+v", got)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Exclude: ids("a")})
}

func TestEnableGroup_HandsOverSkipsAndDeploys(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "a", "b", "c", "x")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("a", "b", "x")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Skills: ids("a", "c", "b"), Exclude: ids("x")}
		c.Targets[tAntigravity] = TargetConfig{Skills: ids("b")}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.EnableGroup("g", on(tClaude, tCodex, tAntigravity, tClaude), false)
	clean(t, "EnableGroup", res.Reconcile, err)
	g := []GroupID{"g"}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: g, Skills: ids("c"), Exclude: ids("x")})
	wantTarget(t, e, tCodex, TargetConfig{Enabled: true, Groups: g})
	wantTarget(t, e, tAntigravity, TargetConfig{Groups: g})
	wantKeys(t, "HandedOver", res.HandedOver, pk(tClaude, "a"), pk(tClaude, "b"), pk(tAntigravity, "b"))
	wantKeys(t, "Skipped", res.Skipped, pk(tClaude, "x"))
	if !slices.Equal(res.Inactive, on(tAntigravity)) || !slices.Equal(res.Targets, on(tClaude, tCodex, tAntigravity)) {
		t.Errorf("Inactive = %v, Targets = %v", res.Inactive, res.Targets)
	}
	for _, k := range []ProjectionKey{pk(tClaude, "a"), pk(tClaude, "b"), pk(tClaude, "c"), pk(tCodex, "a"), pk(tCodex, "b"), pk(tCodex, "x")} {
		if got := readSkill(t, e.target(k.Target, string(k.Skill))); got != string(k.Skill)+" one" {
			t.Errorf("%s holds %q", k, got)
		}
	}
	for _, k := range []ProjectionKey{pk(tClaude, "x"), pk(tAntigravity, "a"), pk(tAntigravity, "b"), pk(tCodex, "c")} {
		assertAbsent(t, e.target(k.Target, string(k.Skill)))
	}
	for name, bad := range map[string]func() error{
		"enable a missing group":   func() error { _, err := e.svc.EnableGroup("nope", on(tClaude), false); return err },
		"enable on no target":      func() error { _, err := e.svc.EnableGroup("g", nil, false); return err },
		"disable a missing group":  func() error { _, err := e.svc.DisableGroup("nope", on(tClaude)); return err },
		"disable on no target":     func() error { _, err := e.svc.DisableGroup("g", nil); return err },
		"add to a missing group":   func() error { _, err := e.svc.AddGroupSkills("nope", ids("a"), false); return err },
		"add a missing skill":      func() error { _, err := e.svc.AddGroupSkills("g", ids("c", "ghost"), false); return err },
		"add nothing":              func() error { _, err := e.svc.AddGroupSkills("g", nil, false); return err },
		"remove from none":         func() error { _, err := e.svc.RemoveGroupSkills("nope", ids("a")); return err },
		"remove a missing skill":   func() error { _, err := e.svc.RemoveGroupSkills("g", ids("a", "ghost")); return err },
		"remove nothing":           func() error { _, err := e.svc.RemoveGroupSkills("g", nil); return err },
		"enable on a wrong target": func() error { _, err := e.svc.EnableGroup("g", on("cursor"), false); return err },
	} {
		before := files(t, e)
		if err := bad(); err == nil {
			t.Errorf("%s succeeded", name)
		}
		if files(t, e) != before {
			t.Errorf("%s: the refused operation changed a file", name)
		}
	}
}

func TestAddGroupSkills_HandsOverTheNamedSkillsAlone(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x", "y", "z")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("y")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y", "x", "z")}
		c.Targets[tCodex] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Exclude: ids("x")}
		c.Targets[tAntigravity] = TargetConfig{Enabled: true, Skills: ids("x")}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.AddGroupSkills("g", ids("x", "x"), false)
	clean(t, "AddGroupSkills", res.Reconcile, err)
	if got := e.config(t).Groups["g"].Skills; !slices.Equal(got, ids("y", "x")) {
		t.Errorf("g holds %v", got)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y", "z")})
	wantTarget(t, e, tCodex, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Exclude: ids("x")})
	wantTarget(t, e, tAntigravity, TargetConfig{Enabled: true, Skills: ids("x")})
	wantKeys(t, "HandedOver", res.HandedOver, pk(tClaude, "x"))
	wantKeys(t, "Skipped", res.Skipped, pk(tCodex, "x"))
	if !slices.Equal(res.Targets, on(tClaude, tCodex)) {
		t.Errorf("Targets = %v", res.Targets)
	}
	off, err := e.svc.DisableGroup("g", on(tClaude))
	clean(t, "DisableGroup", off.Reconcile, err)
	wantKeys(t, "Removed", off.Removed, pk(tClaude, "x"))
	if want := []KeySource{{Key: pk(tClaude, "y"), Source: SkillSource{Direct: true}}}; !reflect.DeepEqual(off.Kept, want) {
		t.Errorf("Kept = %+v, want %+v", off.Kept, want)
	}
	if got := readSkill(t, e.target(tClaude, "y")); got != "y one" {
		t.Errorf("y, written by hand, holds %q after its group went", got)
	}
}

func TestRemoveGroupSkills_ReportsWhatWentAndWhatStays(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "a", "b", "c")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("a", "b")}
		c.Groups["h"] = GroupConfig{Skills: ids("b")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}}
		c.Targets[tCodex] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("a")}
		c.Targets[tAntigravity] = TargetConfig{Groups: []GroupID{"g"}}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.RemoveGroupSkills("g", ids("a", "b", "c"))
	clean(t, "RemoveGroupSkills", res.Reconcile, err)
	slices.SortFunc(res.Removed, compareKeys)
	wantKeys(t, "Removed", res.Removed, pk(tClaude, "a"), pk(tCodex, "b"))
	want := []KeySource{{pk(tClaude, "b"), SkillSource{Groups: []GroupID{"h"}}}, {pk(tCodex, "a"), SkillSource{Direct: true}}}
	if !reflect.DeepEqual(res.Kept, want) {
		t.Errorf("Kept = %+v, want %+v", res.Kept, want)
	}
	if !slices.Equal(res.Inactive, on(tAntigravity)) {
		t.Errorf("Inactive = %v", res.Inactive)
	}
	if g, ok := e.config(t).Groups["g"]; !ok || len(g.Skills) != 0 {
		t.Errorf("the emptied group = %+v, %v; want it kept", g, ok)
	}
	assertAbsent(t, e.target(tClaude, "a"))
	assertAbsent(t, e.target(tCodex, "b"))
	if readSkill(t, e.target(tClaude, "b")) != "b one" || readSkill(t, e.target(tCodex, "a")) != "a one" {
		t.Error("a skill another source gives was removed")
	}
}

func loseEntry(t *testing.T, e svcEnv) {
	t.Helper()
	if err := removeEntry2(e.target(tClaude, "a")); err != nil {
		t.Fatal(err)
	}
}

func hasEntry(t *testing.T, e svcEnv) {
	t.Helper()
	if got := readSkill(t, e.target(tClaude, "a")); got != "a one" {
		t.Errorf("claude holds %q after the rerun", got)
	}
}

func TestGroupCommands_ARerunKeepsTheConfigAndStillReconciles(t *testing.T) {
	t.Parallel()
	gone := func(t *testing.T, e svcEnv) { assertAbsent(t, e.target(tClaude, "a")) }
	for name, c := range map[string]struct {
		run    func(Service) (GroupResult, error)
		breaks func(t *testing.T, e svcEnv)
		mended func(t *testing.T, e svcEnv)
	}{
		"enable":  {func(s Service) (GroupResult, error) { return s.EnableGroup("g", on(tClaude), false) }, loseEntry, hasEntry},
		"add":     {func(s Service) (GroupResult, error) { return s.AddGroupSkills("g", ids("a"), false) }, loseEntry, hasEntry},
		"disable": {func(s Service) (GroupResult, error) { return s.DisableGroup("g", on(tClaude)) }, nil, gone},
		"remove":  {func(s Service) (GroupResult, error) { return s.RemoveGroupSkills("g", ids("a")) }, nil, gone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, true)
			e.register(t, "a")
			e.edit(t, func(c *Config) {
				c.Groups["g"] = GroupConfig{Skills: ids("a")}
				c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
			})
			if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
				t.Fatal(err)
			}
			if c.breaks == nil {
				e.fail[tClaude] = errors.New("injected: busy")
			}
			first, err := c.run(e.svc)
			if err != nil {
				t.Fatal(err)
			}
			if c.breaks == nil {
				if len(first.Reconcile.Problems()) != 1 || len(first.Removed) != 0 {
					t.Fatalf("with a busy target: %+v, want the failure reported and nothing removed", first)
				}
				delete(e.fail, tClaude)
			} else {
				c.breaks(t, e)
			}
			before := fileBytes(t, e.svc.Paths.ConfigFile())
			again, err := c.run(e.svc)
			clean(t, "the rerun", again.Reconcile, err)
			if got := fileBytes(t, e.svc.Paths.ConfigFile()); got != before {
				t.Errorf("the rerun changed config.yaml:\n%s\nwant\n%s", got, before)
			}
			c.mended(t, e)
		})
	}
}

func TestGroups_AVersionMismatchRefusesTheWholeBatch(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"enable", "add"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, true)
			reg := newFakeRegistry(t)
			reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
			e.register(t, "ok")
			src := Source{Type: SourceRegistry, Ref: reg.ref()}
			e.install(t, src, "r1", tCodex)
			e.install(t, src, "r2", tCodex)
			e.edit(t, func(c *Config) {
				for _, id := range ids("r1", "r2") {
					sk := c.Skills[id]
					sk.Source.Version = "^3.0.0"
					c.Skills[id] = sk
				}
				c.Groups["g"] = GroupConfig{Skills: ids("ok", "r1", "r2")}
				c.Groups["h"] = GroupConfig{}
				c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"h"}, Skills: ids("ok")}
			})
			before, home := files(t, e), homeSnapshot(e.home)
			var err error
			if op == "enable" {
				_, err = e.svc.EnableGroup("g", on(tClaude), true)
			} else {
				_, err = e.svc.AddGroupSkills("h", ids("ok", "r1", "r2"), true)
			}
			var mismatch *VersionMismatchError
			if !errors.As(err, &mismatch) {
				t.Fatalf("%s = %v, want a VersionMismatchError", op, err)
			}
			for _, id := range []string{"r1", "r2"} {
				if !strings.Contains(err.Error(), id) {
					t.Errorf("the error does not name %s: %v", id, err)
				}
			}
			if files(t, e) != before {
				t.Error("the refused batch changed config.yaml or state.json")
			}
			if got := homeSnapshot(e.home); !mapsEqual(got, home) {
				t.Errorf("HOME changed: %v", diffKeys(got, home))
			}
		})
	}
	t.Run("add to a group no target has", func(t *testing.T) {
		t.Parallel()
		e := newSvcEnv(t, true)
		reg := newFakeRegistry(t)
		reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
		e.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", tCodex)
		constrain(t, e, "^3.0.0", nil)
		if err := e.svc.CreateGroup("g", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AddGroupSkills("g", ids("demo"), false); err != nil {
			t.Errorf("AddGroupSkills = %v; nothing would be deployed, so no version matters", err)
		}
	})
}

func TestEmptyScope_SkipsTheReconcile(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(t *testing.T, e svcEnv) (ReconcileReport, error){
		"install, every default target excludes it": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.Install(InstallRequest{Source: e.copySource(t, "x"), Name: "x", Force: true})
			wantKeys(t, "Skipped", res.Skipped, pk(tClaude, "x"), pk(tCodex, "x"))
			if len(res.Skills[0].Targets) != 0 {
				t.Errorf("Targets = %v", res.Skills[0].Targets)
			}
			return res.Reconcile, err
		},
		"install into a group no target has": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.Install(InstallRequest{Source: e.copySource(t, "fresh"), Name: "fresh", Group: "unused", Force: true})
			if _, ok := e.state(t).Skills["fresh"]; !ok || !slices.Contains(e.config(t).Groups["unused"].Skills, "fresh") {
				t.Error("the skill was not registered in the group")
			}
			return res.Reconcile, err
		},
		"enable an empty group": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.EnableGroup("empty", on(tClaude, tCodex), true)
			return res.Reconcile, err
		},
		"disable an empty group": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.DisableGroup("empty", on(tClaude, tCodex))
			return res.Reconcile, err
		},
		"add to a group no target has": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.AddGroupSkills("unused", ids("x"), true)
			return res.Reconcile, err
		},
		"remove from a group no target has": func(t *testing.T, e svcEnv) (ReconcileReport, error) {
			res, err := e.svc.RemoveGroupSkills("unused", ids("x"))
			return res.Reconcile, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSvcEnv(t, true)
			e.register(t, "x")
			e.install(t, e.copySource(t, "orphan"), "orphan", tClaude)
			e.install(t, e.copySource(t, "clash"), "clash", tCodex)
			mine := e.target(tCodex, "clash")
			if err := removeEntry2(mine); err != nil {
				t.Fatal(err)
			}
			writeTree(t, mine, map[string]string{"SKILL.md": "mine"})
			e.edit(t, func(c *Config) {
				c.Groups["empty"] = GroupConfig{}
				c.Groups["unused"] = GroupConfig{}
				c.Targets[tClaude] = TargetConfig{Enabled: true, Exclude: ids("x")}
				c.Targets[tCodex] = TargetConfig{Enabled: true, Skills: ids("clash"), Exclude: ids("x")}
			})
			records := e.state(t).Projections
			before := targetDirs(e)
			*e.requests = nil
			rep, err := run(t, e)
			if err != nil || len(rep.Results) != 0 {
				t.Errorf("%s = %+v, %v", name, rep.Results, err)
			}
			if len(*e.requests) != 0 {
				t.Errorf("it reconciled: %+v", *e.requests)
			}
			if got := targetDirs(e); !mapsEqual(got, before) {
				t.Errorf("a skills directory changed: %v", diffKeys(got, before))
			}
			if got := e.state(t).Projections; !reflect.DeepEqual(got, records) {
				t.Errorf("the records changed: %+v, want %+v", got, records)
			}
			if _, err := e.svc.Reconcile(Scope{}, true); err != nil {
				t.Fatal(err)
			}
			assertAbsent(t, e.target(tClaude, "orphan"))
			if got := readSkill(t, mine); got != "clash one" {
				t.Errorf("a reconcile of everything leaves %q; the state this test starts from shows nothing", got)
			}
		})
	}
}

func TestInstall_DefaultTargetsRespectExclude(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x", "y")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("y")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Exclude: ids("x")}
		c.Targets[tCodex] = TargetConfig{Enabled: true}
		c.Targets[tAntigravity] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	*e.requests = nil
	res, err := e.svc.Install(InstallRequest{Source: e.copySource(t, "x"), Name: "x"})
	clean(t, "Install", res.Reconcile, err)
	wantKeys(t, "Skipped", res.Skipped, pk(tClaude, "x"))
	if !slices.Equal(res.Skills[0].Targets, on(tCodex, tAntigravity)) {
		t.Errorf("Targets = %v", res.Skills[0].Targets)
	}
	for _, r := range *e.requests {
		if r.Target == tClaude {
			t.Errorf("the excluded target was reconciled: %+v", r)
		}
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Exclude: ids("x")})
	assertAbsent(t, e.target(tClaude, "x"))
	if _, err := e.svc.Install(InstallRequest{Source: e.copySource(t, "y"), Name: "y"}); err != nil {
		t.Fatal(err)
	}
	wantTarget(t, e, tAntigravity, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("x")})
	res, err = e.svc.Install(InstallRequest{Source: e.copySource(t, "x"), Name: "x", Targets: on(tClaude)})
	clean(t, "Install --target claude", res.Reconcile, err)
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Skills: ids("y", "x")})
	if got := readSkill(t, e.target(tClaude, "x")); got != "x one" {
		t.Errorf("claude holds %q after an install that names it", got)
	}
}

func TestInstall_IntoAGroup(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x", "y")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("y")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y", "x")}
		c.Targets[tCodex] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Exclude: ids("x")}
		c.Targets[tAntigravity] = TargetConfig{Groups: []GroupID{"g"}}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Install(InstallRequest{Source: e.copySource(t, "x"), Name: "x", Group: "g"})
	clean(t, "Install", res.Reconcile, err)
	if got := e.config(t).Groups["g"].Skills; !slices.Equal(got, ids("y", "x")) {
		t.Errorf("g holds %v", got)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y")})
	wantKeys(t, "HandedOver", res.HandedOver, pk(tClaude, "x"))
	wantKeys(t, "Skipped", res.Skipped, pk(tCodex, "x"))
	if !slices.Equal(res.Skills[0].Targets, on(tClaude, tCodex, tAntigravity)) || !slices.Equal(res.Inactive, on(tAntigravity)) {
		t.Errorf("Targets = %v, Inactive = %v", res.Skills[0].Targets, res.Inactive)
	}
	assertAbsent(t, e.target(tCodex, "x"))
	assertAbsent(t, e.target(tAntigravity, "x"))
}

func TestInstall_ARefusalChangesNothing(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("x")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	fetches := 0
	e.svc.Fetchers[SourceLocalCopy] = countFetches{e.svc.Fetchers[SourceLocalCopy], &fetches}
	fresh, other := e.copySource(t, "new"), e.copySource(t, "other")
	for name, tc := range map[string]struct {
		req     InstallRequest
		fetches int
	}{
		"a group that is not there":                    {InstallRequest{Source: fresh, Name: "new", Group: "nope"}, 1},
		"a group and targets":                          {InstallRequest{Source: fresh, Name: "new", Group: "g", Targets: on(tClaude)}, 0},
		"another source":                               {InstallRequest{Source: other, Name: "x", Group: "g"}, 1},
		"a name taken in another case, into a group":   {InstallRequest{Source: fresh, Name: "X", Group: "g"}, 1},
		"a name taken in another case, onto a target":  {InstallRequest{Source: fresh, Name: "X", Targets: on(tClaude)}, 1},
		"a name taken in another case, with --force":   {InstallRequest{Source: fresh, Name: "X", Targets: on(tClaude), Force: true}, 1},
		"a group that is not there, the skill is here": {InstallRequest{Source: e.config(t).Skills["x"].Source, Name: "x", Group: "nope"}, 1},
	} {
		before, home := files(t, e), homeSnapshot(e.home)
		fetches = 0
		if _, err := e.svc.Install(tc.req); err == nil {
			t.Errorf("%s: Install succeeded", name)
		}
		if fetches != tc.fetches {
			t.Errorf("%s: fetched %d times, want %d", name, fetches, tc.fetches)
		}
		if files(t, e) != before {
			t.Errorf("%s: the refused install changed config.yaml or state.json", name)
		}
		if got := homeSnapshot(e.home); !mapsEqual(got, home) {
			t.Errorf("%s: HOME changed: %v", name, diffKeys(got, home))
		}
	}
}

type countFetches struct {
	inner Fetcher
	n     *int
}

func (c countFetches) Fetch(src Source, scratch string) (FetchResult, error) {
	*c.n++
	return c.inner.Fetch(src, scratch)
}

func (c countFetches) Check(src Source) (string, error) { return c.inner.Check(src) }

func TestInstall_AFailedConfigWriteConvergesOnARerun(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "y")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("y")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	good := fileBytes(t, e.svc.Paths.ConfigFile())
	e.svc.configFault = func() error {
		writeConfig(t, e.svc.Paths, "schema_version: 9\n")
		return nil
	}
	req := InstallRequest{Source: e.copySource(t, "x"), Name: "x", Group: "g"}
	if _, err := e.svc.Install(req); err == nil {
		t.Fatal("Install succeeded although config.yaml could not be written")
	}
	sk, ok := e.state(t).Skills["x"]
	if has, err := NewObjectStore(e.svc.Paths).Has("x", sk.ActiveRev); !ok || err != nil || !has {
		t.Errorf("state.json records x as %+v, %v; objects/ has it: %v, %v", sk, ok, has, err)
	}
	assertAbsent(t, e.target(tClaude, "x"))
	writeConfig(t, e.svc.Paths, good)
	e.svc.configFault = nil
	res, err := e.svc.Install(req)
	clean(t, "the rerun", res.Reconcile, err)
	if got := readSkill(t, e.target(tClaude, "x")); got != "x one" {
		t.Errorf("claude holds %q", got)
	}
	if got := e.config(t).Groups["g"].Skills; !slices.Equal(got, ids("y", "x")) {
		t.Errorf("g holds %v", got)
	}
}

func TestInstall_IntoAGroupUpdatesTheProjection(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	e.install(t, Source{Type: SourceRegistry, Ref: reg.ref(), Version: "1.0.0"}, "demo", tClaude)
	reg.publish(t, "2.0.0", map[string]string{"SKILL.md": "two"})
	src := constrain(t, e, "2.0.0", func(c *Config) { c.Groups = map[GroupID]GroupConfig{"g": {}} })
	if _, err := e.svc.EnableGroup("g", on(tClaude), false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Install(InstallRequest{Source: src, Name: "demo", Group: "g"})
	clean(t, "Install", res.Reconcile, err)
	if got := readSkill(t, e.target(tClaude, "demo")); !res.Skills[0].Fetched || got != "two" {
		t.Errorf("Fetched = %v, claude holds %q; want the new revision deployed", res.Skills[0].Fetched, got)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g"}})
}

func disableEnv(t *testing.T, edit func(*Config)) svcEnv {
	t.Helper()
	e := newSvcEnv(t, true)
	e.register(t, "x", "y")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("x")}
		c.Groups["h"] = GroupConfig{Skills: ids("x", "y")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}}
		c.Targets[tCodex] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y")}
		if edit != nil {
			edit(c)
		}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	return e
}

func setTargetEnabled(target projector.TargetKey, v bool) func(*Config) {
	return func(c *Config) {
		tc := c.Targets[target]
		tc.Enabled = v
		c.Targets[target] = tc
	}
}

func setSkillEnabled(id SkillID, v bool) func(*Config) {
	return func(c *Config) {
		sk := c.Skills[id]
		sk.Enabled = v
		c.Skills[id] = sk
	}
}

func TestDisable_ExcludesWhatAGroupGivesAndEnableRestoresIt(t *testing.T) {
	t.Parallel()
	e := disableEnv(t, nil)
	res, err := e.svc.Disable("x", on(tClaude, tAntigravity))
	clean(t, "Disable", res.Reconcile, err)
	want := []KeySource{{pk(tClaude, "x"), SkillSource{Groups: []GroupID{"g", "h"}, Excluded: true}}}
	if !reflect.DeepEqual(res.Excluded, want) {
		t.Errorf("Excluded = %+v, want %+v", res.Excluded, want)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}, Exclude: ids("x")})
	if _, ok := e.config(t).Targets[tAntigravity]; ok {
		t.Error("Disable made an entry for a target the config did not have")
	}
	assertAbsent(t, e.target(tClaude, "x"))
	if readSkill(t, e.target(tCodex, "x")) != "x one" || readSkill(t, e.target(tClaude, "y")) != "y one" {
		t.Error("Disable changed another target or skill")
	}
	before := files(t, e)
	again, err := e.svc.Disable("x", on(tClaude))
	clean(t, "a second Disable", again.Reconcile, err)
	if files(t, e) != before || len(again.Excluded) != 0 {
		t.Errorf("a second Disable changed something: %+v", again)
	}
	back, err := e.svc.Enable("x", on(tClaude, tAntigravity), false)
	clean(t, "Enable", back.Reconcile, err)
	if want := []KeySource{{pk(tClaude, "x"), SkillSource{Groups: []GroupID{"g", "h"}}}}; !reflect.DeepEqual(back.Restored, want) {
		t.Errorf("Restored = %+v, want %+v", back.Restored, want)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}})
	wantTarget(t, e, tAntigravity, TargetConfig{Enabled: true, Skills: ids("x")})
	if got := readSkill(t, e.target(tClaude, "x")); got != "x one" {
		t.Errorf("claude holds %q after Enable", got)
	}
}

func TestDisable_TakesTheSkillOutOfSkillsFirst(t *testing.T) {
	t.Parallel()
	e := disableEnv(t, func(c *Config) {
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y", "x")}
	})
	res, err := e.svc.Disable("x", on(tClaude))
	clean(t, "Disable", res.Reconcile, err)
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Skills: ids("y"), Exclude: ids("x")})
	res, err = e.svc.Disable("y", on(tCodex))
	clean(t, "Disable", res.Reconcile, err)
	wantTarget(t, e, tCodex, TargetConfig{Enabled: true, Groups: []GroupID{"g"}})
	if len(res.Excluded) != 0 {
		t.Errorf("Excluded = %+v for a skill only skills gave", res.Excluded)
	}
}

func TestDisable_HoldsWhileTheTargetOrTheSkillIsDisabled(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(bool) func(*Config){
		"target": func(v bool) func(*Config) { return setTargetEnabled(tClaude, v) },
		"skill":  func(v bool) func(*Config) { return setSkillEnabled("x", v) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := disableEnv(t, set(false))
			res, err := e.svc.Disable("x", on(tClaude))
			clean(t, "Disable", res.Reconcile, err)
			wantKeys(t, "Excluded", sourceKeys(res.Excluded), pk(tClaude, "x"))
			e.edit(t, set(true))
			rep, err := e.svc.Reconcile(Scope{}, false)
			clean(t, "Reconcile", rep, err)
			assertAbsent(t, e.target(tClaude, "x"))
			if got := readSkill(t, e.target(tCodex, "x")); got != "x one" {
				t.Errorf("codex holds %q", got)
			}
		})
	}
}

func TestExclude_OutlivesItsGroups(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x")
	if err := e.svc.CreateGroup("g", ids("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.EnableGroup("g", on(tClaude), false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Disable("x", on(tClaude)); err != nil {
		t.Fatal(err)
	}
	for name, step := range map[string]func() error{
		"remove, then add": func() error {
			_, err1 := e.svc.RemoveGroupSkills("g", ids("x"))
			_, err2 := e.svc.AddGroupSkills("g", ids("x"), true)
			return errors.Join(err1, err2)
		},
		"disable, then enable": func() error {
			_, err1 := e.svc.DisableGroup("g", on(tClaude))
			_, err2 := e.svc.EnableGroup("g", on(tClaude), true)
			return errors.Join(err1, err2)
		},
		"delete, then create": func() error {
			_, err1 := e.svc.DisableGroup("g", on(tClaude))
			err2 := e.svc.DeleteGroup("g")
			err3 := e.svc.CreateGroup("g", ids("x"))
			_, err4 := e.svc.EnableGroup("g", on(tClaude), true)
			return errors.Join(err1, err2, err3, err4)
		},
	} {
		if err := step(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g"}, Exclude: ids("x")})
		assertAbsent(t, e.target(tClaude, "x"))
	}
}

func TestUninstall_LeavesNoReferenceToTheSkill(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	e.register(t, "x", "y")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("x")}
		c.Groups["h"] = GroupConfig{Skills: ids("y", "x")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}}
		c.Targets[tCodex] = TargetConfig{Enabled: true, Skills: ids("x", "y")}
		c.Targets[tAntigravity] = TargetConfig{Groups: []GroupID{"h"}, Exclude: ids("x")}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Uninstall("x", false)
	clean(t, "Uninstall", res.Reconcile, err)
	if want := (map[GroupID]GroupConfig{"g": {}, "h": {Skills: ids("y")}}); !reflect.DeepEqual(e.config(t).Groups, want) {
		t.Errorf("groups = %+v, want %+v", e.config(t).Groups, want)
	}
	wantTarget(t, e, tClaude, TargetConfig{Enabled: true, Groups: []GroupID{"g", "h"}})
	wantTarget(t, e, tCodex, TargetConfig{Enabled: true, Skills: ids("y")})
	wantTarget(t, e, tAntigravity, TargetConfig{Groups: []GroupID{"h"}})
	for _, target := range projector.TargetKeys() {
		assertAbsent(t, e.target(target, "x"))
	}
	if _, ok := e.state(t).Skills["x"]; ok {
		t.Error("state.json still has x")
	}
	if got := readSkill(t, e.target(tClaude, "y")); got != "y one" {
		t.Errorf("claude holds %q for y", got)
	}
}
