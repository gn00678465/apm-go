package globalskill

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type Handover struct {
	HandedOver []ProjectionKey
	Skipped    []ProjectionKey
	Inactive   []projector.TargetKey
}

type GroupResult struct {
	Group   GroupID
	Skills  []SkillID
	Targets []projector.TargetKey
	Handover
	Removed   []ProjectionKey
	Kept      []KeySource
	Reconcile ReconcileReport
	Held      []HeldEntry
}

type GroupInUseError struct {
	Group   GroupID
	Targets []projector.TargetKey
}

func (e *GroupInUseError) Error() string {
	names := make([]string, len(e.Targets))
	for i, t := range e.Targets {
		names[i] = string(t)
	}
	return fmt.Sprintf("group %s is enabled on %s; disable it there first", e.Group, strings.Join(names, ", "))
}

func (ss *session) group(g GroupID) (GroupConfig, error) {
	gc, ok := ss.cfg.Groups[g]
	if !ok {
		return GroupConfig{}, fmt.Errorf("group %s does not exist", g)
	}
	return gc, nil
}

func (ss *session) installed(ids []SkillID) error {
	for _, id := range ids {
		if _, err := ss.skill(id); err != nil {
			return err
		}
	}
	return nil
}

func (ss *session) activeVersionErrors(ids []SkillID) error {
	var errs []error
	for _, id := range ids {
		errs = append(errs, ss.activeVersionError(id))
	}
	return errors.Join(errs...)
}

func (ss *session) handOver(targets []projector.TargetKey, ids []SkillID) (out Handover) {
	for _, k := range keysOf(targets, ids) {
		switch from := SkillSources(ss.cfg, k.Target, k.Skill); {
		case from.Direct:
			out.HandedOver = append(out.HandedOver, k)
		case from.Excluded:
			out.Skipped = append(out.Skipped, k)
		}
	}
	for _, t := range targets {
		tc := ss.cfg.Targets[t]
		tc.Skills = without(tc.Skills, ids...)
		ss.cfg.Targets[t] = tc
	}
	out.Inactive = ss.inactive(targets)
	return out
}

func (ss *session) inactive(targets []projector.TargetKey) (out []projector.TargetKey) {
	for _, t := range targets {
		if tc, ok := ss.cfg.Targets[t]; ok && !tc.Enabled {
			out = append(out, t)
		}
	}
	return out
}

func (ss *session) addMembers(g GroupID, ids []SkillID) Handover {
	gc := ss.cfg.Groups[g]
	gc.Skills = withAll(gc.Skills, ids)
	ss.cfg.Groups[g] = gc
	return ss.handOver(Subscribers(ss.cfg, g), ids)
}

func withAll(a, b []SkillID) []SkillID {
	out := slices.Clone(a)
	for _, id := range b {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func (ss *session) withdraw(res *GroupResult) (err error) {
	res.Inactive = ss.inactive(res.Targets)
	if err := ss.saveConfig(); err != nil {
		return err
	}
	desired := ss.policy().Desired(ss.cfg)
	keys := keysOf(res.Targets, res.Skills)
	for _, k := range keys {
		if desired[k] {
			res.Kept = append(res.Kept, KeySource{Key: k, Source: SkillSources(ss.cfg, k.Target, k.Skill)})
		}
	}
	res.Reconcile, err = ss.reconcileKeys(keys, false)
	res.Held = ss.heldEntries(res.Reconcile, desired)
	for _, r := range res.Reconcile.Results {
		if r.Outcome == OutcomeRemoved {
			res.Removed = append(res.Removed, r.Key)
		}
	}
	return err
}

func (s Service) CreateGroup(g GroupID, ids []SkillID) error {
	if _, err := ParseGroupID(string(g)); err != nil {
		return err
	}
	return s.locked(func(ss *session) error {
		for other := range ss.cfg.Groups {
			if strings.EqualFold(string(other), string(g)) {
				return fmt.Errorf("group %s already exists", other)
			}
		}
		if err := ss.installed(ids); err != nil {
			return err
		}
		if ss.cfg.Groups == nil {
			ss.cfg.Groups = map[GroupID]GroupConfig{}
		}
		ss.cfg.Groups[g] = GroupConfig{Skills: slices.Clone(ids)}
		return ss.saveConfig()
	})
}

func (s Service) DeleteGroup(g GroupID) error {
	return s.locked(func(ss *session) error {
		if _, err := ss.group(g); err != nil {
			return err
		}
		if on := Subscribers(ss.cfg, g); len(on) > 0 {
			return &GroupInUseError{Group: g, Targets: on}
		}
		delete(ss.cfg.Groups, g)
		return ss.saveConfig()
	})
}

func (s Service) AddGroupSkills(g GroupID, ids []SkillID, force bool) (res GroupResult, err error) {
	if len(ids) == 0 {
		return res, fmt.Errorf("name at least one skill")
	}
	res.Group, res.Skills = g, withAll(nil, ids)
	err = s.locked(func(ss *session) error {
		if _, err := ss.group(g); err != nil {
			return err
		}
		if err := ss.installed(res.Skills); err != nil {
			return err
		}
		res.Targets = Subscribers(ss.cfg, g)
		if len(res.Targets) > 0 {
			if err := ss.activeVersionErrors(res.Skills); err != nil {
				return err
			}
		}
		res.Handover = ss.addMembers(g, res.Skills)
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, res.Held, err = ss.reconcileNamed(res.Targets, res.Skills, force)
		return err
	})
	return res, err
}

func (s Service) RemoveGroupSkills(g GroupID, ids []SkillID) (res GroupResult, err error) {
	if len(ids) == 0 {
		return res, fmt.Errorf("name at least one skill")
	}
	res.Group, res.Skills = g, withAll(nil, ids)
	err = s.locked(func(ss *session) error {
		gc, err := ss.group(g)
		if err != nil {
			return err
		}
		if err := ss.installed(res.Skills); err != nil {
			return err
		}
		res.Targets = Subscribers(ss.cfg, g)
		gc.Skills = without(gc.Skills, res.Skills...)
		ss.cfg.Groups[g] = gc
		return ss.withdraw(&res)
	})
	return res, err
}

func (s Service) EnableGroup(g GroupID, targets []projector.TargetKey, force bool) (res GroupResult, err error) {
	res.Group = g
	if res.Targets, err = checkTargets(targets); err != nil {
		return res, err
	}
	err = s.locked(func(ss *session) error {
		gc, err := ss.group(g)
		if err != nil {
			return err
		}
		res.Skills = gc.Skills
		if err := ss.activeVersionErrors(res.Skills); err != nil {
			return err
		}
		for _, t := range res.Targets {
			tc := ss.target(t)
			if !slices.Contains(tc.Groups, g) {
				tc.Groups = append(slices.Clone(tc.Groups), g)
			}
			ss.cfg.Targets[t] = tc
		}
		res.Handover = ss.handOver(res.Targets, res.Skills)
		if err := ss.saveConfig(); err != nil {
			return err
		}
		res.Reconcile, res.Held, err = ss.reconcileNamed(res.Targets, res.Skills, force)
		return err
	})
	return res, err
}

func (s Service) DisableGroup(g GroupID, targets []projector.TargetKey) (res GroupResult, err error) {
	res.Group = g
	if res.Targets, err = checkTargets(targets); err != nil {
		return res, err
	}
	err = s.locked(func(ss *session) error {
		gc, err := ss.group(g)
		if err != nil {
			return err
		}
		res.Skills = gc.Skills
		for _, t := range res.Targets {
			if tc, ok := ss.cfg.Targets[t]; ok {
				tc.Groups = slices.DeleteFunc(slices.Clone(tc.Groups), func(o GroupID) bool { return o == g })
				ss.cfg.Targets[t] = tc
			}
		}
		return ss.withdraw(&res)
	})
	return res, err
}
