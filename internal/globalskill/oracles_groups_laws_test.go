package globalskill

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

const (
	lawSets      = "Law 7 (Set Equivalence & Order Independence)"
	lawHandover  = "Law 8 (Shared-Source Survival & Clean Handover)"
	lawExclude   = "Law 9 (Exclude & Clean Re-enable Across Disabled States)"
	lawScope     = "Law 10 (Named-Scope Blast Radius, Idempotent Retry & Force Convergence)"
	lawUninstall = "Law 11 (Uninstall Referential Integrity)"
)

func (c oConfig) byGroup(t, s string) bool {
	return slices.ContainsFunc(c.targets[t].groups, func(g string) bool { return slices.Contains(c.groups[g], s) })
}

func (c oConfig) sources(t, s string) int {
	n := 0
	for _, g := range c.targets[t].groups {
		if slices.Contains(c.groups[g], s) {
			n++
		}
	}
	if slices.Contains(c.targets[t].skills, s) {
		n++
	}
	return n
}

func (c oConfig) assigned(t, s string) bool {
	return c.sources(t, s) > 0 && !slices.Contains(c.targets[t].exclude, s)
}

func (c oConfig) desired(t, s string) bool {
	return c.assigned(t, s) && c.targets[t].enabled && c.skills[s].enabled
}

func (c oConfig) subscribers(g string) []string {
	var out []string
	for _, t := range oTargets {
		if slices.Contains(c.targets[t].groups, g) {
			out = append(out, t)
		}
	}
	return out
}

func (c oConfig) mentions(s string) []string {
	var out []string
	for _, g := range slices.Sorted(maps.Keys(c.groups)) {
		if slices.Contains(c.groups[g], s) {
			out = append(out, "groups."+g+".skills")
		}
	}
	for _, t := range slices.Sorted(maps.Keys(c.targets)) {
		if slices.Contains(c.targets[t].skills, s) {
			out = append(out, "targets."+t+".skills")
		}
		if slices.Contains(c.targets[t].exclude, s) {
			out = append(out, "targets."+t+".exclude")
		}
	}
	if _, ok := c.skills[s]; ok {
		out = append(out, "skills")
	}
	return out
}

type lawsBefore struct {
	cfg   oConfig
	raw   string
	recs  map[string]any
	disk  map[dKey]string
	stat  map[dKey]fs.FileInfo
	users map[string]string
	m     *model
}

func (w *oWorld) rawConfig() string {
	data, err := os.ReadFile(filepath.Join(w.home, ".apm", "global", "config.yaml"))
	if err != nil {
		return ""
	}
	return string(data)
}

func (w *oWorld) rawRecords() (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(w.home, ".apm", "global", "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Projections map[string]any `json:"projections"`
	}
	return doc.Projections, json.Unmarshal(data, &doc)
}

func entryIdentity(p string) fs.FileInfo {
	info, err := os.Lstat(p)
	if err != nil {
		return nil
	}
	os.SameFile(info, info)
	return info
}

func sameEntry(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

func (w *oWorld) eachPlace(visit func(k mKey, at dKey, p string)) {
	for _, k := range w.m.allKeys() {
		for d := range 2 {
			at := dKey{k.t, k.s, d}
			visit(k, at, w.pathAt(at))
		}
	}
}

func (w *oWorld) beforeLaws(on bool) (*lawsBefore, error) {
	if !on {
		return nil, nil
	}
	b := &lawsBefore{raw: w.rawConfig(), disk: map[dKey]string{}, stat: map[dKey]fs.FileInfo{}, users: maps.Clone(w.users), m: w.m.clone()}
	var err error
	if b.cfg, err = w.readConfig(); err != nil {
		return nil, err
	}
	if b.recs, err = w.rawRecords(); err != nil {
		return nil, err
	}
	w.eachPlace(func(_ mKey, at dKey, p string) { b.disk[at], b.stat[at] = fingerprint(p), entryIdentity(p) })
	return b, nil
}

func (b *lawsBefore) emptied(places []dKey) {
	if b == nil {
		return
	}
	for _, at := range places {
		b.disk[at], b.stat[at] = "absent", nil
	}
}

func (b *lawsBefore) refused(w *oWorld, op oOp) bool {
	_, exists := b.cfg.groups[op.Group]
	missing := slices.ContainsFunc(op.Skills, func(s string) bool { _, ok := b.cfg.skills[s]; return !ok })
	sk, known := b.cfg.skills[op.Skill]
	switch op.Kind {
	case opGroupCreate:
		return exists || missing
	case opGroupDelete:
		return !exists || len(b.cfg.subscribers(op.Group)) > 0
	case opGroupAdd, opGroupRemove:
		return !exists || missing
	case opGroupEnable, opGroupDisable:
		return !exists
	case opInstallGroup:
		src := w.source(op.Skill, op.Src)
		return !exists || known && (sk.ref != src.Ref || sk.subpath != src.Subpath)
	}
	return false
}

func (b *lawsBefore) named(op oOp) []mKey {
	switch op.Kind {
	case opGroupEnable, opGroupDisable:
		return product(op.Targets, b.cfg.groups[op.Group])
	case opGroupAdd, opGroupRemove:
		return product(b.cfg.subscribers(op.Group), op.Skills)
	case opInstallGroup:
		return product(b.cfg.subscribers(op.Group), []string{op.Skill})
	}
	return nil
}

func (op oOp) onGroup() bool {
	switch op.Kind {
	case opGroupAdd, opGroupRemove, opGroupEnable, opGroupDisable, opInstallGroup:
		return true
	}
	return false
}

func (op oOp) command() string {
	return fmt.Sprintf("%d %s %s %v %v %d", op.Kind, op.Group, op.Skill, op.Skills, op.Targets, op.Src)
}

const noFault = opKind(-1)

type lawsCheck struct {
	w     *oWorld
	op    oOp
	b     *lawsBefore
	a     oConfig
	recs  map[string]any
	want  mResult
	fault opKind
	cover map[string]int
	out   []string
}

func (c *lawsCheck) bad(law, format string, args ...any) {
	c.out = append(c.out, fmt.Sprintf("%s: %s: %s", law, c.op, fmt.Sprintf(format, args...)))
}

func (c *lawsCheck) ran(what string) {
	if c.cover != nil {
		c.cover[what]++
	}
}

func (w *oWorld) checkGroupLaws(op oOp, b *lawsBefore, sutErr error, want mResult, fault opKind, cover map[string]int) []string {
	if b == nil {
		return nil
	}
	c := &lawsCheck{w: w, op: op, b: b, want: want, fault: fault, cover: cover}
	var err error
	if c.a, err = w.readConfig(); err != nil {
		return []string{fmt.Sprintf("reference model: config.yaml after %s: %v", op, err)}
	}
	if c.recs, err = w.rawRecords(); err != nil {
		return []string{fmt.Sprintf("reference model: state.json after %s: %v", op, err)}
	}
	c.uninstalled(sutErr)
	c.sets()
	c.excluded(sutErr)
	if b.refused(w, op) {
		if got := w.rawConfig(); got != b.raw {
			c.bad("reference model", "the refused command changed config.yaml:\n%s\nwas\n%s", got, b.raw)
		}
	} else {
		c.handedOver()
		c.survived()
		c.scoped(sutErr)
	}
	w.lastGroup, w.lastConfig = op.command(), w.rawConfig()
	return c.out
}

func (c *lawsCheck) sets() {
	if c.w.rawConfig() == "" {
		return
	}
	cfg, err := NewConfigStore(c.w.svc.Paths).Load()
	if err != nil {
		c.bad(lawSets, "config.yaml no longer loads: %v", err)
		return
	}
	for _, d := range setDiffs(cfg, c.a) {
		c.bad(lawSets, "%s", d)
	}
}

func setDiffs(cfg Config, own oConfig) []string {
	var out []string
	turned := cfg
	turned.Targets = maps.Clone(cfg.Targets)
	for t, tc := range turned.Targets {
		tc.Groups = slices.Clone(tc.Groups)
		slices.Reverse(tc.Groups)
		turned.Targets[t] = tc
	}
	for order, in := range map[string]Config{"as written": cfg, "with the groups of each target reversed": turned} {
		desired := TargetListPolicy{}.Desired(in)
		n := 0
		for _, t := range oTargets {
			assigned := TargetListPolicy{}.Assigned(in, projector.TargetKey(t))
			count := 0
			for _, s := range oSkills {
				if got, want := assigned[SkillID(s)], own.assigned(t, s); got != want {
					out = append(out, fmt.Sprintf("Assigned(%s) has %s: %v, (groups ∪ skills) \\ exclude says %v (%s)", t, s, got, want, order))
				}
				if own.assigned(t, s) {
					count++
				}
				got, want := desired[ProjectionKey{Target: projector.TargetKey(t), Skill: SkillID(s)}], own.desired(t, s)
				if got != want {
					out = append(out, fmt.Sprintf("Desired has %s:%s: %v, want %v (target enabled %v, skill enabled %v, %s)", t, s, got, want, own.targets[t].enabled, own.skills[s].enabled, order))
				}
				if want {
					n++
				}
			}
			if len(assigned) != count {
				out = append(out, fmt.Sprintf("Assigned(%s) = %v holds %d entries, want %d (%s)", t, assigned, len(assigned), count, order))
			}
		}
		if len(desired) != n {
			out = append(out, fmt.Sprintf("Desired = %v holds %d entries, want %d (%s)", desired, len(desired), n, order))
		}
	}
	return out
}

func (c *lawsCheck) handedOver() {
	var targets, names []string
	switch c.op.Kind {
	case opGroupEnable:
		targets, names = c.op.Targets, c.b.cfg.groups[c.op.Group]
	case opGroupAdd:
		targets, names = c.b.cfg.subscribers(c.op.Group), c.op.Skills
	case opInstallGroup:
		targets, names = c.b.cfg.subscribers(c.op.Group), []string{c.op.Skill}
	default:
		return
	}
	for _, t := range targets {
		was, is := c.b.cfg.targets[t].skills, c.a.targets[t].skills
		if want := without2(was, names...); !slices.Equal(is, want) {
			c.bad(lawHandover, "targets.%s.skills went from %v to %v, want %v once %s gives %v", t, was, is, want, c.op.Group, names)
		}
		for _, s := range was {
			switch {
			case slices.Contains(names, s):
				c.ran("law8:handed-over-by-" + opNames[c.op.Kind])
			case slices.Contains(c.b.cfg.groups[c.op.Group], s):
				c.ran("law8:unnamed-overlap-kept-by-" + opNames[c.op.Kind])
			}
		}
	}
}

func (c *lawsCheck) survived() {
	if c.fault != noFault || !c.op.onGroup() && c.op.Kind != opEditConfig {
		return
	}
	forced := c.want.forcedKeys()
	for _, k := range c.w.m.allKeys() {
		was, has := c.b.m.recs[k]
		is, still := c.w.m.recs[k]
		at := dKey{k.t, k.s, was.dir}
		if !has || !still || was != is || was.status != "ok" || was.pend || slices.Contains(forced, k) ||
			!c.b.m.desired(k) || !c.w.m.desired(k) || c.b.m.disk[at].kind != eOurs || c.b.m.disk[at] != c.w.m.disk[at] {
			continue
		}
		key, p := k.t+":"+k.s, c.w.pathAt(at)
		if got := fingerprint(p); got != c.b.disk[at] {
			c.bad(lawHandover, "%s keeps a source, its projection changed: %q -> %q", key, c.b.disk[at], got)
		} else if !sameEntry(c.b.stat[at], entryIdentity(p)) {
			c.bad(lawHandover, "%s keeps a source, its projection %s was built again", key, p)
		}
		if !reflect.DeepEqual(c.b.recs[key], c.recs[key]) {
			c.bad(lawHandover, "%s keeps a source, its record changed: %v -> %v", key, c.b.recs[key], c.recs[key])
		}
		before, after := c.b.cfg.sources(k.t, k.s), c.a.sources(k.t, k.s)
		direct := slices.Contains(c.b.cfg.targets[k.t].skills, k.s)
		switch {
		case after < before && direct && slices.Contains(c.a.targets[k.t].skills, k.s):
			c.ran("law8:survived-on-its-own-entry")
		case after < before && c.op.Kind == opGroupDisable || after < before && c.op.Kind == opGroupRemove:
			c.ran("law8:survived-on-another-group")
		case direct && !slices.Contains(c.a.targets[k.t].skills, k.s):
			c.ran("law8:untouched-handover-by-" + opNames[c.op.Kind])
		}
	}
}

func (c *lawsCheck) excluded(sutErr error) {
	for _, k := range c.w.m.allKeys() {
		if c.w.m.exclude[k.t][k.s] && (c.a.assigned(k.t, k.s) || !slices.Contains(c.a.targets[k.t].exclude, k.s)) {
			c.bad(lawExclude, "%s was disabled on %s and nothing enabled it again, config.yaml gives it: groups %v, skills %v, exclude %v", k.s, k.t, c.a.targets[k.t].groups, c.a.targets[k.t].skills, c.a.targets[k.t].exclude)
		}
	}
	s := c.op.Skill
	if sk, ok := c.b.cfg.skills[s]; ok && c.op.Kind == opEditConfig && c.op.Fix {
		on := c.op.Edit == "skill-on" && !sk.enabled || c.op.Edit == "target-on" && !c.b.cfg.targets[c.op.Target].enabled
		if on && slices.Contains(c.a.targets[c.op.Target].exclude, s) && c.a.byGroup(c.op.Target, s) {
			c.ran("law9:stays-out-after-" + c.op.Edit)
			for d := range 2 {
				if o := c.w.observe(dKey{c.op.Target, s, d}); o.entry.kind == eOurs && c.b.m.disk[dKey{c.op.Target, s, d}].kind != eOurs {
					c.bad(lawExclude, "%s came back on %s", s, c.op.Target)
				}
			}
		}
	}
	if c.op.Kind != opEnable && c.op.Kind != opDisable || c.want.err && c.fault == noFault {
		return
	}
	if _, installed := c.b.cfg.skills[s]; !installed {
		return
	}
	if sutErr != nil && !c.want.err {
		c.bad(lawExclude, "failed: %v", sutErr)
		return
	}
	for _, t := range c.op.Targets {
		was, is := c.b.cfg.targets[t], c.a.targets[t]
		given := c.b.cfg.byGroup(t, s)
		if c.op.Kind == opEnable {
			direct := slices.Contains(was.skills, s)
			if slices.Contains(is.exclude, s) {
				c.bad(lawExclude, "%s is still excluded on %s", s, t)
			}
			if want := direct || !given; slices.Contains(is.skills, s) != want {
				c.bad(lawExclude, "targets.%s.skills is %v, want %s there: %v, since a group gives it: %v", t, is.skills, s, want, given)
			}
			if given && slices.Contains(was.exclude, s) {
				c.ran("law9:restored")
			}
		} else {
			switch {
			case !c.b.cfg.assigned(t, s):
				if !reflect.DeepEqual(was, is) {
					c.bad(lawExclude, "%s was not assigned to %s, its config changed from %+v to %+v", s, t, was, is)
				}
				c.ran("law9:not-assigned")
			case given && !slices.Contains(is.exclude, s):
				c.bad(lawExclude, "a group gives %s to %s, exclude is %v", s, t, is.exclude)
			case !given && !slices.Equal(is.exclude, was.exclude):
				c.bad(lawExclude, "only skills gave %s to %s, exclude went from %v to %v", s, t, was.exclude, is.exclude)
			case given:
				state := "on"
				if !was.enabled {
					state = "target-off"
				} else if !c.b.cfg.skills[s].enabled {
					state = "skill-off"
				}
				c.ran("law9:excluded-while-" + state)
			}
			if slices.Contains(is.skills, s) {
				c.bad(lawExclude, "targets.%s.skills still has %s", t, s)
			}
		}
		if c.fault != noFault {
			continue
		}
		for d := range 2 {
			at := dKey{t, s, d}
			if got, want := c.w.observe(at).entry.kind, c.w.m.disk[at].kind; got != want && (got == eOurs || want == eOurs) {
				c.bad(lawExclude, "%s is there: %v, want it there: %v", c.w.pathAt(at), got == eOurs, want == eOurs)
			}
		}
	}
	if c.fault != noFault {
		return
	}
	for _, t := range oTargets {
		if slices.Contains(c.op.Targets, t) {
			continue
		}
		for d := range 2 {
			at := dKey{t, s, d}
			if got := fingerprint(c.w.pathAt(at)); got != c.b.disk[at] {
				c.bad(lawExclude, "%s on %s, which the command does not name, changed: %q -> %q", s, t, c.b.disk[at], got)
			}
		}
		if !reflect.DeepEqual(c.b.cfg.targets[t], c.a.targets[t]) {
			c.bad(lawExclude, "targets.%s, which the command does not name, changed", t)
		}
		if c.op.Kind == opDisable && c.b.cfg.byGroup(t, s) && c.b.cfg.desired(t, s) && c.b.m.recs[mKey{t, s}].status == "ok" {
			c.ran("law9:other-target-kept")
		}
	}
}

func (c *lawsCheck) sameRecord(k mKey) bool {
	was, is := c.b.recs[k.t+":"+k.s], c.recs[k.t+":"+k.s]
	if rec, has := c.b.m.recs[k]; has && rec.unproven() {
		was, is = withoutMark(was), withoutMark(is)
	}
	return reflect.DeepEqual(was, is)
}

func (c *lawsCheck) contentPutBack(k mKey) bool {
	was, _ := c.b.recs[k.t+":"+k.s].(map[string]any)
	is, _ := c.recs[k.t+":"+k.s].(map[string]any)
	text, _ := was["last_error"].(string)
	blamed := strings.Contains(text, "the stored content of revision") || strings.HasSuffix(text, "is no longer in the object store")
	healed := is["status"] == "ok" && is["last_error"] == nil && is["pending"] == nil || is["pending"] != nil && is["last_error"] == unfinishedText
	put := c.op.Kind == opInstallGroup && c.op.Skill == k.s && was["status"] == "error" && blamed && healed &&
		reflect.DeepEqual(withoutMark(was), withoutMark(is))
	if put {
		c.ran("law10:outside-record-healed")
		if is["pending"] != nil {
			c.ran("law10:outside-unfinished-move-kept")
		}
	}
	return put
}

func withoutMark(rec any) any {
	fields, ok := rec.(map[string]any)
	if !ok {
		return rec
	}
	out := maps.Clone(fields)
	delete(out, "status")
	delete(out, "last_error")
	return out
}

func (c *lawsCheck) scoped(sutErr error) {
	if !c.op.onGroup() {
		return
	}
	named := c.b.named(c.op)
	c.w.eachPlace(func(k mKey, at dKey, p string) {
		if slices.Contains(named, k) {
			return
		}
		if got := fingerprint(p); got != c.b.disk[at] {
			c.bad(lawScope, "%s is outside the named scope %v, it changed: %q -> %q", p, named, c.b.disk[at], got)
		}
		if key := k.t + ":" + k.s; at.d == 0 && c.fault != opHashless && !c.sameRecord(k) && !c.contentPutBack(k) {
			c.bad(lawScope, "the record of %s is outside the named scope %v, it changed: %v -> %v", key, named, c.b.recs[key], c.recs[key])
		}
		if c.op.Force && c.b.m.desired(k) && at == c.b.m.here(k) && c.b.m.disk[at].kind == eUser {
			if slices.ContainsFunc(named, func(n mKey) bool { return n.t == k.t }) {
				c.ran("law10:outside-conflict-kept")
			}
			if slices.ContainsFunc(named, func(n mKey) bool { return n.s == k.s && c.b.m.desired(n) }) && !slices.Contains(c.b.cfg.subscribers(c.op.Group), k.t) {
				c.ran("law10:other-target-conflict-kept-by-" + opNames[c.op.Kind])
			}
		}
	})
	if len(named) == 0 {
		all := c.b.m.clone()
		all.reconcile(func(mKey) bool { return true }, c.op.Force)
		if !reflect.DeepEqual(all.disk, c.b.m.disk) || !reflect.DeepEqual(all.recs, c.b.m.recs) {
			c.ran("law10:empty-scope-of-" + opNames[c.op.Kind])
		}
	}
	if c.w.lastGroup == c.op.command() && c.w.lastConfig == c.b.raw {
		if got := c.w.rawConfig(); got != c.b.raw {
			c.bad(lawScope, "the same command again changed config.yaml:\n%s\nwas\n%s", got, c.b.raw)
		}
		c.ran("law10:rerun-of-" + opNames[c.op.Kind])
	}
	if c.fault != noFault || c.want.err {
		return
	}
	if sutErr != nil {
		c.bad(lawScope, "failed: %v", sutErr)
		return
	}
	for _, k := range named {
		at := c.w.m.here(k)
		rec, recorded := c.recs[k.t+":"+k.s].(map[string]any)
		if own, has := c.w.m.recs[k]; has != recorded || has && !own.unproven() && rec["status"] != own.status {
			c.bad(lawScope, "%s:%s is named, a reconcile of it leaves the record there: %v, status %q; it is there: %v, status %v", k.t, k.s, has, own.status, recorded, rec["status"])
		}
		if c.w.m.desired(k) {
			if at.d == dNested || c.w.m.recs[k].status != "ok" {
				continue
			}
			if o := c.w.observe(at); o.entry != c.w.m.disk[at] || rec["status"] != "ok" {
				c.bad(lawScope, "%s:%s is named and wanted, it did not converge: the disk holds %s, the record is %v", k.t, k.s, entryString(o.entry), rec)
			}
			if c.op.Force && c.b.m.disk[at].kind == eUser {
				c.ran("law10:forced-by-" + opNames[c.op.Kind])
			}
			continue
		}
		old, had := c.b.m.recs[k]
		for d := range 2 {
			place := dKey{k.t, k.s, d}
			p := c.w.pathAt(place)
			_, isUser := c.b.users[p]
			unproven := had && old.unproven() && place.d == old.dir
			if !isUser && !unproven {
				continue
			}
			if got := fingerprint(p); got != c.b.disk[place] {
				c.bad(lawScope, "%s:%s is not to be deployed, the content apm-go cannot prove it made at %s changed: %q -> %q", k.t, k.s, p, c.b.disk[place], got)
			}
			if c.op.Force && had && place.d == old.dir {
				kind := "released"
				if unproven {
					kind = "conflict"
				}
				c.ran("law10:held-" + kind)
			}
		}
	}
}

func (c *lawsCheck) uninstalled(sutErr error) {
	s := c.op.Skill
	if _, had := c.b.cfg.skills[s]; c.op.Kind != opUninstall || !had {
		return
	}
	if sutErr != nil && c.fault == noFault {
		c.bad(lawUninstall, "the uninstall of an installed skill failed: %v", sutErr)
	}
	if left := c.a.mentions(s); len(left) > 0 {
		c.bad(lawUninstall, "config.yaml still names %s in %s", s, strings.Join(left, ", "))
	}
	was := strings.Join(c.b.cfg.mentions(s), " ")
	if strings.Count(was, "groups.") > 1 && strings.Contains(was, ".skills targets.") && strings.Contains(was, ".exclude") && strings.Count(was, "targets.") > 1 {
		c.ran("law11:named-in-groups-skills-and-exclude")
	}
	if c.w.problems > 0 || c.fault != noFault {
		return
	}
	c.w.eachPlace(func(k mKey, at dKey, p string) {
		if k.s != s {
			return
		}
		if rec, has := c.recs[k.t+":"+s]; has {
			c.bad(lawUninstall, "state.json still records %s:%s: %v", k.t, s, rec)
		}
		if old, had := c.b.m.recs[k]; had && old.dir == at.d && c.w.observe(at).entry.kind == eOurs {
			c.bad(lawUninstall, "%s is still there", p)
		}
	})
}

func (w *oWorld) groupConfigDiffs(cfg oConfig) []string {
	var out []string
	bad := func(format string, args ...any) { out = append(out, "config.yaml "+fmt.Sprintf(format, args...)) }
	same := func(a, b []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
	}
	for _, g := range oGroups {
		got, has := cfg.groups[g]
		want, wants := w.m.groups[g]
		if has != wants || !same(got, want) {
			bad("group %s is %v (there: %v), the model expects %v (there: %v)", g, got, has, want, wants)
		}
	}
	for _, t := range oTargets {
		tc := cfg.targets[t]
		if !slices.Equal(tc.groups, w.m.tGroups[t]) {
			bad("target %s has groups %v, the model expects %v", t, tc.groups, w.m.tGroups[t])
		}
		var want []string
		for _, s := range oSkills {
			if w.m.exclude[t][s] {
				want = append(want, s)
			}
		}
		if !same(tc.exclude, want) {
			bad("target %s excludes %v, the model expects %v", t, tc.exclude, want)
		}
	}
	return out
}

func skillIDs(names []string) []SkillID {
	var out []SkillID
	for _, s := range names {
		out = append(out, SkillID(s))
	}
	return out
}

func (w *oWorld) runGroupSUT(op oOp) error {
	g, names, targets := GroupID(op.Group), skillIDs(op.Skills), targetKeys(op.Targets)
	var err error
	switch op.Kind {
	case opGroupCreate:
		err = w.svc.CreateGroup(g, names)
	case opGroupDelete:
		err = w.svc.DeleteGroup(g)
	case opGroupAdd:
		_, err = w.svc.AddGroupSkills(g, names, op.Force)
	case opGroupRemove:
		_, err = w.svc.RemoveGroupSkills(g, names)
	case opGroupEnable:
		_, err = w.svc.EnableGroup(g, targets, op.Force)
	case opGroupDisable:
		_, err = w.svc.DisableGroup(g, targets)
	case opInstallGroup:
		_, err = w.svc.Install(InstallRequest{Source: w.source(op.Skill, op.Src), Name: op.Skill, Group: g, Force: op.Force})
	case opInstallDefault:
		_, err = w.svc.Install(InstallRequest{Source: w.source(op.Skill, op.Src), Name: op.Skill, Force: op.Force})
	case opEditConfig:
		err = w.editConfig(op)
	}
	return err
}

func (w *oWorld) detect(op *oOp) {
	if op.Kind != opInstallDefault {
		return
	}
	for t, dirs := range map[string][]string{"claude": {".claude"}, "codex": {".codex"}, "antigravity": {".gemini/antigravity", ".gemini/antigravity-cli"}} {
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(w.home, filepath.FromSlash(d))); err == nil && info.IsDir() && !slices.Contains(op.Detected, t) {
				op.Detected = append(op.Detected, t)
			}
		}
	}
}

func (w *oWorld) editConfig(op oOp) error {
	store := NewConfigStore(w.svc.Paths)
	cfg, err := store.Load()
	if err != nil {
		return err
	}
	id, t := SkillID(op.Skill), projector.TargetKey(op.Target)
	sk, installed := cfg.Skills[id]
	tc, present := cfg.Targets[t]
	scope := Scope{Targets: []projector.TargetKey{t}}
	switch op.Edit {
	case "skill-off", "skill-on":
		if !installed {
			return nil
		}
		sk.Enabled = op.Edit == "skill-on"
		cfg.Skills[id] = sk
		scope = Scope{Skills: []SkillID{id}}
	default:
		if !present {
			return nil
		}
		switch op.Edit {
		case "target-off", "target-on":
			tc.Enabled = op.Edit == "target-on"
		case "exclude":
			if installed && !slices.Contains(tc.Exclude, id) {
				tc.Exclude = append(slices.Clone(tc.Exclude), id)
				tc.Skills = slices.DeleteFunc(slices.Clone(tc.Skills), func(s SkillID) bool { return s == id })
			}
		case "direct":
			if installed && !slices.Contains(tc.Exclude, id) && !slices.Contains(tc.Skills, id) {
				tc.Skills = append(slices.Clone(tc.Skills), id)
			}
		case "order":
			tc.Groups = slices.Clone(tc.Groups)
			slices.Reverse(tc.Groups)
		}
		cfg.Targets[t] = tc
	}
	if err := store.Save(cfg); err != nil || !op.Fix {
		return err
	}
	_, err = w.svc.Reconcile(scope, false)
	return err
}
