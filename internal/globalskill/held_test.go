package globalskill

import (
	"errors"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type heldOp func(e svcEnv, target projector.TargetKey, id SkillID) (ReconcileReport, []HeldEntry, error)

func withdrawals() map[string]heldOp {
	return map[string]heldOp{
		"Disable": func(e svcEnv, target projector.TargetKey, id SkillID) (ReconcileReport, []HeldEntry, error) {
			res, err := e.svc.Disable(id, on(target))
			return res.Reconcile, res.Held, err
		},
		"DisableGroup": func(e svcEnv, target projector.TargetKey, _ SkillID) (ReconcileReport, []HeldEntry, error) {
			res, err := e.svc.DisableGroup("g", on(target))
			return res.Reconcile, res.Held, err
		},
		"RemoveGroupSkills": func(e svcEnv, _ projector.TargetKey, id SkillID) (ReconcileReport, []HeldEntry, error) {
			res, err := e.svc.RemoveGroupSkills("g", []SkillID{id})
			return res.Reconcile, res.Held, err
		},
	}
}

func TestHeld_AWithdrawalNamesEveryPlaceWithoutItsHash(t *testing.T) {
	t.Parallel()
	for op, run := range withdrawals() {
		for name, lacks := range lackingHashes() {
			for _, why := range []heldWhy{{}, {target: true}, {skill: true}} {
				t.Run(op+", "+name, func(t *testing.T) {
					t.Parallel()
					m, want := unprovenMove(t, lacks, why)
					m.env.edit(t, func(c *Config) {
						tc := c.Targets[m.target]
						tc.Skills = nil
						c.Targets[m.target] = tc
					})
					before := homeSnapshot(m.env.home)
					rep, held, err := run(m.env, m.target, "demo")
					if err != nil || len(rep.Results) != 1 || rep.Results[0].Outcome != OutcomeConflict || len(held) != 1 {
						t.Fatalf("%+v, %+v, %v; want one conflict held", rep.Results, held, err)
					}
					h := held[0]
					if !slices.Equal(h.Paths, want) || h.Result.Key != m.key || !errors.Is(h.Result.Err, errUnproven) {
						t.Errorf("held = %+v, want the places without a source_hash %v", h, want)
					}
					if got := (heldWhy{h.Excluded, h.TargetDisabled, h.SkillDisabled}); got != (heldWhy{op == "Disable", why.target, why.skill}) {
						t.Errorf("held because of %+v, want %+v", got, why)
					}
					after := homeSnapshot(m.env.home)
					for _, k := range diffKeys(after, before) {
						if k != m.env.svc.Paths.ConfigFile() {
							t.Errorf("%s changed", k)
						}
					}
				})
			}
		}
	}
}

func TestHeld_AConflictWhereTheSkillIsStillWantedIsNotHeld(t *testing.T) {
	t.Parallel()
	for op, run := range withdrawals() {
		if op == "Disable" {
			continue
		}
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			e, _ := takenOver(t, heldWhy{})
			e.edit(t, func(c *Config) {
				c.Groups["h"] = GroupConfig{Skills: ids("x")}
				tc := c.Targets[tClaude]
				tc.Groups = append(tc.Groups, "h")
				c.Targets[tClaude] = tc
			})
			rep, held, err := run(e, tClaude, "x")
			if err != nil || len(rep.Results) != 1 || rep.Results[0].Outcome != OutcomeConflict || len(held) != 0 {
				t.Errorf("%+v, held %+v, %v; want a conflict that is not held", rep.Results, held, err)
			}
		})
	}
}
