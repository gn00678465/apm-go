package globalskill

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestGroups_ASkillsDirectoryInAReservedPlaceIsRefused(t *testing.T) {
	ops := map[string]func(e svcEnv, src Source, force bool) (ReconcileReport, error){
		"EnableGroup": func(e svcEnv, _ Source, force bool) (ReconcileReport, error) {
			res, err := e.svc.EnableGroup("g", on(tCodex), force)
			return res.Reconcile, err
		},
		"AddGroupSkills": func(e svcEnv, _ Source, force bool) (ReconcileReport, error) {
			res, err := e.svc.AddGroupSkills("subscribed", ids("x"), force)
			return res.Reconcile, err
		},
		"Install into a group": func(e svcEnv, src Source, force bool) (ReconcileReport, error) {
			res, err := e.svc.Install(InstallRequest{Source: src, Name: "x", Group: "subscribed", Force: force})
			return res.Reconcile, err
		},
	}
	places := map[string]func(e svcEnv, t *testing.T, source string) string{
		"an object": func(e svcEnv, t *testing.T, _ string) string {
			return e.svc.Paths.ObjectDir("other", e.state(t).Skills["other"].ActiveRev)
		},
		"the store":           func(e svcEnv, _ *testing.T, _ string) string { return e.svc.Paths.Root() },
		"a linked projection": func(e svcEnv, _ *testing.T, _ string) string { return e.target(tClaude, "other") },
		"a copied projection": func(e svcEnv, _ *testing.T, _ string) string { return e.target(tAntigravity, "other") },
		"a local-link source": func(_ svcEnv, _ *testing.T, source string) string { return source },
	}
	for kind, link := range dirLinkKinds() {
		for op, run := range ops {
			for place, at := range places {
				for _, force := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, %s, %s, force=%v", op, place, kind, force), func(t *testing.T) {
						t.Parallel()
						copied := place == "a copied projection"
						e := newSvcEnv(t, !copied)
						e.register(t, "x")
						src := e.config(t).Skills["x"].Source
						e.install(t, e.copySource(t, "other"), "other", tClaude, tAntigravity)
						linked := e.skillDir(t, "linked", map[string]string{"SKILL.md": "linked"})
						e.install(t, Source{Type: SourceLocalLink, Ref: linked}, "linked", tClaude)
						alias := filepath.Join(e.home, "alias")
						link(t, at(e, t, linked), alias)
						e.edit(t, func(c *Config) {
							c.Groups["g"] = GroupConfig{Skills: ids("x")}
							c.Groups["subscribed"] = GroupConfig{}
							c.Targets[tCodex] = TargetConfig{Enabled: true, Groups: []GroupID{"subscribed"}, OverrideSkillsDir: filepath.Join(alias, "sub")}
						})
						protected := map[string]map[string]string{}
						for _, p := range []string{e.svc.Paths.ObjectsDir(), e.target(tClaude, "other"), e.target(tAntigravity, "other"), e.target(tClaude, "linked"), linked} {
							protected[p] = homeSnapshot(p)
						}
						rep, err := run(e, src, force)
						if copied {
							var taken *projector.SkillsDirError
							if !errors.As(err, &taken) || len(rep.Results) != 0 {
								t.Fatalf("%s = %+v, %v; want a SkillsDirError", op, rep.Results, err)
							}
						} else {
							if err != nil || len(rep.Results) != 1 || rep.Results[0].Key != pk(tCodex, "x") || rep.Results[0].Outcome != OutcomeFailed {
								t.Fatalf("%s = %+v, %v; want codex refused", op, rep.Results, err)
							}
							var reserved *projector.ReservedError
							if !errors.As(rep.Results[0].Err, &reserved) {
								t.Errorf("refused with %v, want a ReservedError", rep.Results[0].Err)
							}
						}
						for p, before := range protected {
							if got := homeSnapshot(p); !mapsEqual(got, before) {
								t.Errorf("%s changed: %v", p, diffKeys(got, before))
							}
						}
						assertAbsent(t, filepath.Join(alias, "sub"))
						if rec, has := e.state(t).Projections[pk(tCodex, "x")]; has {
							t.Errorf("the refused projection was recorded: %+v", rec)
						}
					})
				}
			}
		}
	}
}
