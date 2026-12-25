package globalskill

import "slices"

var oGroups = []string{"g0", "g1", "g2"}

func (m *model) byGroup(t, s string) bool {
	return slices.ContainsFunc(m.tGroups[t], func(g string) bool { return slices.Contains(m.groups[g], s) })
}

func (m *model) given(t, s string) bool { return m.enabled[t][s] || m.byGroup(t, s) }

func (m *model) assigned(k mKey) bool {
	return m.cfg[k.s] && !m.exclude[k.t][k.s] && m.given(k.t, k.s)
}

func (m *model) enableKey(t, s string) {
	m.tEnabled[t] = true
	delete(m.exclude[t], s)
	if !m.given(t, s) {
		m.enabled[t][s] = true
	}
}

func (m *model) disableKey(t, s string) {
	if !m.assigned(mKey{t, s}) {
		return
	}
	delete(m.enabled[t], s)
	if m.byGroup(t, s) {
		m.exclude[t][s] = true
	}
}

func (m *model) reconcileNamed(named []mKey, force bool) mResult {
	in := func(want bool) func(mKey) bool {
		return func(k mKey) bool { return slices.Contains(named, k) && m.desired(k) == want }
	}
	r := mResult{force: force, split: true}
	out := m.reconcile(in(false), false)
	r.forced = m.reconcile(in(true), force)
	r.scope = union(out, r.forced)
	return r
}

func product(targets, skills []string) []mKey {
	var out []mKey
	for _, t := range targets {
		for _, s := range skills {
			out = append(out, mKey{t, s})
		}
	}
	return out
}

func (m *model) subscribers(g string) []string {
	var out []string
	for _, t := range oTargets {
		if slices.Contains(m.tGroups[t], g) {
			out = append(out, t)
		}
	}
	return out
}

func (m *model) allInstalled(skills []string) bool {
	return !slices.ContainsFunc(skills, func(s string) bool { return !m.cfg[s] })
}

func (m *model) dropDirect(targets, skills []string) {
	for _, k := range product(targets, skills) {
		delete(m.enabled[k.t], k.s)
	}
}

func (m *model) addMembers(g string, skills []string) {
	for _, s := range skills {
		if !slices.Contains(m.groups[g], s) {
			m.groups[g] = append(slices.Clone(m.groups[g]), s)
		}
	}
	m.dropDirect(m.subscribers(g), skills)
}

func without2(list []string, drop ...string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return slices.Contains(drop, s) })
}

func (m *model) applyGroup(op oOp) mResult {
	_, exists := m.groups[op.Group]
	refused := mResult{err: true}
	switch op.Kind {
	case opGroupCreate:
		if exists || !m.allInstalled(op.Skills) {
			return refused
		}
		m.groups[op.Group] = slices.Clone(op.Skills)
	case opGroupDelete:
		if !exists || len(m.subscribers(op.Group)) > 0 {
			return refused
		}
		delete(m.groups, op.Group)
	case opGroupAdd:
		if !exists || !m.allInstalled(op.Skills) {
			return refused
		}
		m.addMembers(op.Group, op.Skills)
		return m.reconcileNamed(product(m.subscribers(op.Group), op.Skills), op.Force)
	case opGroupRemove:
		if !exists || !m.allInstalled(op.Skills) {
			return refused
		}
		m.groups[op.Group] = without2(m.groups[op.Group], op.Skills...)
		return m.reconcileNamed(product(m.subscribers(op.Group), op.Skills), false)
	case opGroupEnable:
		if !exists {
			return refused
		}
		for _, t := range op.Targets {
			m.tEnabled[t] = true
			if !slices.Contains(m.tGroups[t], op.Group) {
				m.tGroups[t] = append(slices.Clone(m.tGroups[t]), op.Group)
			}
		}
		m.dropDirect(op.Targets, m.groups[op.Group])
		return m.reconcileNamed(product(op.Targets, m.groups[op.Group]), op.Force)
	case opGroupDisable:
		if !exists {
			return refused
		}
		for _, t := range op.Targets {
			m.tGroups[t] = without2(m.tGroups[t], op.Group)
		}
		return m.reconcileNamed(product(op.Targets, m.groups[op.Group]), false)
	case opInstallGroup:
		if !exists {
			return mResult{err: true, fetches: fetchesOf(op.Skill)}
		}
		reg := m.register(op)
		if reg.err {
			return reg
		}
		m.addMembers(op.Group, []string{op.Skill})
		r := m.reconcileNamed(product(m.subscribers(op.Group), []string{op.Skill}), op.Force)
		m.contentIsWhole([]string{op.Skill}, r.scope)
		r.fetches = reg.fetches
		return r
	case opInstallDefault:
		var found, targets []string
		for _, t := range oTargets {
			if m.tEnabled[t] && !m.tOff[t] || slices.Contains(op.Detected, t) {
				found = append(found, t)
				if !m.exclude[t][op.Skill] {
					targets = append(targets, t)
				}
			}
		}
		if len(found) == 0 {
			return mResult{err: true, fetches: fetchesOf(op.Skill)}
		}
		reg := m.register(op)
		if reg.err {
			return reg
		}
		for _, t := range targets {
			m.enableKey(t, op.Skill)
		}
		r := m.reconcileNamed(product(targets, []string{op.Skill}), op.Force)
		m.contentIsWhole([]string{op.Skill}, r.scope)
		r.fetches = reg.fetches
		return r
	case opEditConfig:
		return m.editConfig(op)
	}
	return mResult{}
}

func (m *model) editConfig(op oOp) mResult {
	in := onTarget(op.Target)
	switch op.Edit {
	case "skill-off", "skill-on":
		if !m.cfg[op.Skill] {
			return mResult{}
		}
		m.sOff[op.Skill] = op.Edit == "skill-off"
		in = inScope(nil, op.Skill)
	default:
		if !m.tEnabled[op.Target] {
			return mResult{}
		}
		switch op.Edit {
		case "target-off", "target-on":
			m.tOff[op.Target] = op.Edit == "target-off"
		case "exclude":
			if m.cfg[op.Skill] {
				m.exclude[op.Target][op.Skill] = true
				delete(m.enabled[op.Target], op.Skill)
			}
		case "direct":
			if m.cfg[op.Skill] && !m.exclude[op.Target][op.Skill] {
				m.enabled[op.Target][op.Skill] = true
			}
		case "order":
			m.tGroups[op.Target] = slices.Clone(m.tGroups[op.Target])
			slices.Reverse(m.tGroups[op.Target])
		}
	}
	if !op.Fix {
		return mResult{}
	}
	return mResult{scope: m.reconcile(in, false)}
}
