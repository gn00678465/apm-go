package globalskill

import (
	"slices"
	"strconv"
	"strings"
)

var (
	oTargets = []string{"claude", "codex", "antigravity"}
	oSkills  = []string{"s0", "s1", "s2", "s3"}
)

const (
	oLinkSkill  = "s3"
	oSources    = 2
	oSourceStep = 1000
)

func versionCode(src, v int) int { return src*oSourceStep + v }

type mKey struct{ t, s string }

type dKey struct {
	t, s string
	d    int
}

const (
	eAbsent = iota
	eOurs
	eUser
)

type mEntry struct {
	kind     int
	version  int
	mode     string
	userKind string
}

type mRec struct {
	dir     int
	version int
	mode    string
	status  string
	pend    bool
	pdir    int
	pver    int
	pmode   string
}

func (r mRec) pending() mRec { return mRec{dir: r.pdir, version: r.pver, mode: r.pmode} }

type mSkill struct {
	link   bool
	src    int
	revs   []int
	active int
}

type model struct {
	windows    bool
	canSym     bool
	symOK      bool
	failing    map[string]bool
	rmFailing  map[string]bool
	alias      map[string]bool
	nested     map[string]bool
	cfg        map[string]bool
	cfgSrc     map[string]int
	enabled    map[string]map[string]bool
	tEnabled   map[string]bool
	dir        map[string]int
	st         map[string]*mSkill
	objects    map[string]map[int]bool
	recs       map[mKey]mRec
	disk       map[dKey]mEntry
	src        map[string][]int
	discovered []string
}

func newModel(windows, canSym bool) *model {
	m := &model{
		windows: windows, canSym: canSym, symOK: true,
		failing: map[string]bool{}, rmFailing: map[string]bool{}, alias: map[string]bool{}, nested: map[string]bool{}, cfg: map[string]bool{}, cfgSrc: map[string]int{}, enabled: map[string]map[string]bool{},
		tEnabled: map[string]bool{}, dir: map[string]int{},
		st: map[string]*mSkill{}, objects: map[string]map[int]bool{},
		recs: map[mKey]mRec{}, disk: map[dKey]mEntry{}, src: map[string][]int{},
		discovered: []string{},
	}
	for _, t := range oTargets {
		m.enabled[t] = map[string]bool{}
	}
	for _, s := range oSkills {
		m.src[s] = make([]int, oSources)
		for i := range m.src[s] {
			m.src[s][i] = 1
		}
		m.objects[s] = map[int]bool{}
	}
	return m
}

func (m *model) allKeys() []mKey {
	var out []mKey
	for _, t := range oTargets {
		for _, s := range oSkills {
			out = append(out, mKey{t, s})
		}
	}
	return out
}

const dNested = 2

func (m *model) here(k mKey) dKey {
	if m.nested[k.t] {
		return dKey{k.t, k.s, dNested}
	}
	return dKey{k.t, k.s, m.dir[k.t]}
}

func (m *model) desired(k mKey) bool { return m.cfg[k.s] && m.enabled[k.t][k.s] }

func (m *model) newMode(t string) string {
	switch {
	case m.symOK && m.canSym:
		return "symlink"
	case m.windows && t != "antigravity":
		return "junction"
	}
	return "copy"
}

func (m *model) allowed(t, mode string) bool {
	switch mode {
	case "symlink", "copy":
		return true
	case "junction":
		return m.windows && t != "antigravity"
	}
	return false
}

func isLinkMode(mode string) bool { return mode == "symlink" || mode == "junction" }

func (m *model) sourceVersion(s string) (int, bool) {
	if s == oLinkSkill {
		return versionCode(m.cfgSrc[s], 1), true
	}
	sk, ok := m.st[s]
	if !ok || sk.active == 0 || !m.objects[s][sk.active] {
		return 0, false
	}
	return sk.active, true
}

func (m *model) reconcile(in func(mKey) bool, force bool) []mKey {
	var keys []mKey
	for _, k := range m.allKeys() {
		_, has := m.recs[k]
		if in(k) && (m.desired(k) || has) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		if _, has := m.recs[k]; has && !m.desired(k) {
			m.remove(k, force)
		}
	}
	for _, k := range keys {
		if m.desired(k) {
			m.project(k, force)
		}
	}
	for _, s := range oSkills {
		if _, ok := m.st[s]; !ok || m.cfg[s] || m.deployed(s) {
			continue
		}
		if slices.ContainsFunc(oTargets, func(t string) bool { return in(mKey{t, s}) }) {
			delete(m.st, s)
		}
	}
	return keys
}

func (m *model) deployed(s string) bool {
	for k := range m.recs {
		if k.s == s {
			return true
		}
	}
	return false
}

func matchesRecord(e mEntry, rec mRec) bool {
	return e.kind == eOurs && e.version == rec.version && isLinkMode(e.mode) == isLinkMode(rec.mode)
}

func (m *model) unproject(k mKey, rec mRec, force bool) (removed bool) {
	at := dKey{k.t, k.s, rec.dir}
	e := m.disk[at]
	if e.kind == eAbsent {
		return true
	}
	if force || matchesRecord(e, rec) {
		m.disk[at] = mEntry{}
		return true
	}
	return false
}

func (m *model) remove(k mKey, force bool) {
	rec := m.recs[k]
	if m.failing[k.t] || m.rmFailing[k.t] {
		rec.status = "error"
		m.recs[k] = rec
		return
	}
	if rec.pend {
		m.unproject(k, rec.pending(), force)
	}
	m.unproject(k, rec, force)
	delete(m.recs, k)
}

func (m *model) place(t string, e mEntry, ver int, rec *mRec, force bool) (mEntry, bool) {
	linkHere := e.kind == eOurs && isLinkMode(e.mode) && e.version == ver
	switch {
	case e.kind == eAbsent:
		return mEntry{kind: eOurs, version: ver, mode: m.newMode(t)}, true
	case linkHere && m.allowed(t, e.mode):
		return e, true
	case linkHere, force:
		return mEntry{kind: eOurs, version: ver, mode: m.newMode(t)}, true
	case rec == nil:
		return e, false
	case e.kind == eOurs && isLinkMode(e.mode) && isLinkMode(rec.mode) && e.version == rec.version:
		return mEntry{kind: eOurs, version: ver, mode: m.newMode(t)}, true
	case e.kind == eOurs && e.mode == "copy" && rec.mode == "copy" && e.version == rec.version:
		if e.version == ver {
			return e, true
		}
		return mEntry{kind: eOurs, version: ver, mode: m.newMode(t)}, true
	}
	return e, false
}

func (r *mRec) dropPending() { r.pend, r.pdir, r.pver, r.pmode = false, 0, 0, "" }

func (m *model) project(k mKey, force bool) {
	rec, has := m.recs[k]
	fail := func(status string) {
		if has {
			rec.status = status
			m.recs[k] = rec
		}
	}
	ver, ok := m.sourceVersion(k.s)
	if !ok {
		fail("error")
		return
	}
	at := m.here(k)
	if m.failing[k.t] || at.d == dNested {
		fail("error")
		return
	}
	if has && at.d == rec.dir {
		e, ok := m.place(k.t, m.disk[at], ver, &rec, force)
		if !ok {
			fail("conflict")
			return
		}
		m.disk[at] = e
		next := mRec{dir: at.d, version: ver, mode: e.mode, status: "ok"}
		if rec.pend {
			next.pend, next.pdir, next.pver, next.pmode = true, rec.pdir, rec.pver, rec.pmode
			if m.rmFailing[k.t] {
				next.status = "error"
				m.recs[k] = next
				return
			}
			m.unproject(k, rec.pending(), force)
			next.dropPending()
		}
		m.recs[k] = next
		return
	}
	if has && rec.pend && rec.pdir != at.d {
		if _, ok := m.place(k.t, m.disk[at], ver, nil, force); !ok {
			fail("conflict")
			return
		}
		if m.rmFailing[k.t] {
			fail("error")
			return
		}
		m.unproject(k, rec.pending(), force)
		rec.dropPending()
		m.recs[k] = rec
	}
	var recorded *mRec
	if has && rec.pend {
		p := rec.pending()
		recorded = &p
	}
	e, ok := m.place(k.t, m.disk[at], ver, recorded, force)
	if !ok {
		if recorded != nil {
			rec.dropPending()
		}
		fail("conflict")
		return
	}
	m.disk[at] = e
	if has {
		rec.pend, rec.pdir, rec.pver, rec.pmode = true, at.d, ver, e.mode
		if m.rmFailing[k.t] {
			fail("error")
			return
		}
		m.unproject(k, rec, force)
	}
	m.recs[k] = mRec{dir: at.d, version: ver, mode: e.mode, status: "ok"}
}

func (m *model) fetch(s string, fresh bool) {
	v := versionCode(m.cfgSrc[s], m.src[s][m.cfgSrc[s]])
	m.objects[s][v] = true
	sk, ok := m.st[s]
	if !ok || fresh {
		sk = &mSkill{}
		m.st[s] = sk
	}
	sk.src = m.cfgSrc[s]
	sk.revs = append([]int{v}, slices.DeleteFunc(slices.Clone(sk.revs), func(r int) bool { return r == v })...)
	sk.active = v
}

func inScope(targets []string, skill string) func(mKey) bool {
	return func(k mKey) bool { return k.s == skill && (len(targets) == 0 || slices.Contains(targets, k.t)) }
}

func onTarget(t string) func(mKey) bool { return func(k mKey) bool { return k.t == t } }

type mResult struct {
	err     bool
	fetches int
	scope   []mKey
	force   bool
}

func (m *model) install(op oOp) mResult {
	var r mResult
	if m.cfg[op.Skill] && m.cfgSrc[op.Skill] != op.Src {
		r.err = true
		return r
	}
	m.cfgSrc[op.Skill] = op.Src
	if sk, ok := m.st[op.Skill]; !m.cfg[op.Skill] || !ok || sk.src != op.Src {
		if op.Skill == oLinkSkill {
			m.st[op.Skill] = &mSkill{link: true, src: op.Src}
		} else {
			m.fetch(op.Skill, true)
			r.fetches = 1
		}
	}
	m.cfg[op.Skill] = true
	for _, t := range op.Targets {
		m.enabled[t][op.Skill] = true
		m.tEnabled[t] = true
	}
	r.scope, r.force = m.reconcile(inScope(op.Targets, op.Skill), op.Force), op.Force
	return r
}

func (m *model) uninstall(s string, force bool) mResult {
	var r mResult
	if !m.cfg[s] {
		r.err = true
		return r
	}
	delete(m.cfg, s)
	for _, t := range oTargets {
		delete(m.enabled[t], s)
	}
	r.scope, r.force = m.reconcile(inScope(nil, s), force), force
	m.gc(2)
	return r
}

func (m *model) apply(op oOp) mResult {
	var r mResult
	switch op.Kind {
	case opInstall:
		return m.install(op)
	case opReinstall:
		was := m.failing[op.Target]
		if op.Fail {
			m.failing[op.Target] = true
		}
		u := m.uninstall(op.Skill, false)
		m.failing[op.Target] = was
		i := m.install(op)
		r = mResult{err: u.err || i.err, fetches: i.fetches, scope: union(u.scope, i.scope)}
	case opEditSource:
		if m.cfg[op.Skill] {
			m.cfgSrc[op.Skill] = op.Src
		}
		return m.install(op)
	case opEnable, opDisable:
		if !m.cfg[op.Skill] {
			r.err = true
			return r
		}
		for _, t := range op.Targets {
			m.enabled[t][op.Skill] = op.Kind == opEnable
			if op.Kind == opEnable {
				m.tEnabled[t] = true
			}
		}
		force := op.Force && op.Kind == opEnable
		r.scope, r.force = m.reconcile(inScope(op.Targets, op.Skill), force), force
	case opUpgrade:
		if !m.cfg[op.Skill] {
			r.err = true
			return r
		}
		if op.Skill == oLinkSkill {
			return r
		}
		m.fetch(op.Skill, m.st[op.Skill].src != m.cfgSrc[op.Skill])
		r.fetches = 1
		r.scope = m.reconcile(inScope(nil, op.Skill), false)
	case opRollback:
		if !m.cfg[op.Skill] || op.Skill == oLinkSkill || m.st[op.Skill].src != m.cfgSrc[op.Skill] {
			r.err = true
			return r
		}
		sk := m.st[op.Skill]
		start := slices.Index(sk.revs, sk.active) + 1
		found := 0
		for _, v := range sk.revs[start:] {
			if v != sk.active && m.objects[op.Skill][v] {
				found = v
				break
			}
		}
		if found == 0 {
			r.err = true
			return r
		}
		sk.active = found
		r.scope = m.reconcile(inScope(nil, op.Skill), false)
	case opUninstall:
		return m.uninstall(op.Skill, op.Force)
	case opMove:
		if op.Fail {
			m.rmFailing[op.Target] = true
		}
		m.dir[op.Target] = 1 - m.dir[op.Target]
		m.alias[op.Target] = false
		m.tEnabled[op.Target] = true
		r.scope = m.reconcile(onTarget(op.Target), false)
	case opAlias:
		m.alias[op.Target] = true
		m.tEnabled[op.Target] = true
		r.scope = m.reconcile(onTarget(op.Target), false)
	case opNest:
		if op.Anchor == "pending" {
			r = m.preparePending(op)
		}
		s, ok := m.anchor(op)
		if !ok {
			return r
		}
		if op.Anchor == "pending" {
			m.rmFailing[op.Target] = false
		}
		m.tEnabled[op.Target] = true
		m.nested[op.Target] = true
		r.scope = union(r.scope, m.reconcile(onTarget(op.Target), false))
		then := m.apply(op.then(s))
		m.nested[op.Target] = false
		r.scope = union(union(r.scope, then.scope), m.reconcile(onTarget(op.Target), false))
		r.err, r.fetches = r.err || then.err, r.fetches+then.fetches
	case opLoop:
		return m.install(oOp{Kind: opInstall, Skill: op.Skill, Targets: op.Targets, Src: op.Src})
	case opGC:
		m.gc(op.Keep)
	case opDoctor:
		if op.Fix {
			var flagged []mKey
			for _, k := range m.allKeys() {
				_, has := m.recs[k]
				if (m.desired(k) && m.disk[m.here(k)].kind == eAbsent) || (has && !m.desired(k)) {
					flagged = append(flagged, k)
				}
			}
			if len(flagged) > 0 {
				r.scope = m.reconcile(func(k mKey) bool { return slices.Contains(flagged, k) }, false)
			}
		}
		m.discovered = []string{}
		for _, t := range oTargets {
			for _, s := range oSkills {
				k := mKey{t, s}
				rec, has := m.recs[k]
				managed := has && (rec.dir == m.dir[t] || rec.pend && rec.pdir == m.dir[t])
				e := m.disk[m.here(k)]
				if (e.kind == eUser && e.userKind != "file" || e.kind == eOurs) && !managed {
					m.discovered = append(m.discovered, t+":"+s)
				}
			}
		}
	}
	return r
}

func (m *model) preparePending(op oOp) mResult {
	for _, s := range oSkills {
		if rec, has := m.recs[mKey{op.Target, s}]; has && rec.pend {
			return mResult{}
		}
	}
	r := m.apply(oOp{Kind: opMove, Target: op.Target, Fail: true})
	if !op.Fail {
		return r
	}
	for _, s := range nestCandidates(op.Skill) {
		rec, has := m.recs[mKey{op.Target, s}]
		if !has || !rec.pend {
			continue
		}
		at := dKey{op.Target, s, m.dir[op.Target]}
		if m.disk[at].kind != eUser {
			m.disk[at] = mEntry{kind: eUser, userKind: "dir"}
		}
		break
	}
	return r
}

func (m *model) anchor(op oOp) (string, bool) {
	switch op.Anchor {
	case "entry", "pending":
		for _, s := range nestCandidates(op.Skill) {
			rec, has := m.recs[mKey{op.Target, s}]
			switch {
			case !has || !m.desired(mKey{op.Target, s}):
			case op.Anchor == "pending" && rec.pend:
				return s, true
			case op.Anchor == "entry" && m.disk[dKey{op.Target, s, rec.dir}].kind != eAbsent:
				return s, true
			}
		}
	case "object":
		sk, ok := m.st[op.Skill]
		return op.Skill, ok && !sk.link && sk.active != 0 && m.objects[op.Skill][sk.active]
	case "link-source":
		return op.Skill, m.cfg[oLinkSkill]
	case "store":
		return op.Skill, true
	}
	return "", false
}

func union(a, b []mKey) []mKey {
	out := slices.Clone(a)
	for _, k := range b {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func (m *model) gc(keep int) {
	for _, s := range oSkills {
		kept := map[int]bool{}
		if sk, ok := m.st[s]; ok && !sk.link {
			kept[sk.active] = true
			n := 0
			for _, v := range sk.revs {
				if n >= keep {
					break
				}
				if v == sk.active || !m.objects[s][v] {
					continue
				}
				kept[v] = true
				n++
			}
		}
		for k, rec := range m.recs {
			if k.s == s && s != oLinkSkill {
				kept[rec.version] = true
				if rec.pend {
					kept[rec.pver] = true
				}
			}
		}
		for v := range m.objects[s] {
			if kept[v] {
				continue
			}
			delete(m.objects[s], v)
			if sk, ok := m.st[s]; ok {
				sk.revs = slices.DeleteFunc(sk.revs, func(r int) bool { return r == v })
			}
		}
	}
}

func (m *model) clone() *model {
	c := *m
	c.failing = cloneMap(m.failing)
	c.rmFailing = cloneMap(m.rmFailing)
	c.alias = cloneMap(m.alias)
	c.nested = cloneMap(m.nested)
	c.cfg = cloneMap(m.cfg)
	c.cfgSrc = cloneMap(m.cfgSrc)
	c.enabled = map[string]map[string]bool{}
	for t, set := range m.enabled {
		c.enabled[t] = cloneMap(set)
	}
	c.tEnabled = cloneMap(m.tEnabled)
	c.dir = cloneMap(m.dir)
	c.st = map[string]*mSkill{}
	for s, sk := range m.st {
		cp := *sk
		cp.revs = slices.Clone(sk.revs)
		c.st[s] = &cp
	}
	c.objects = map[string]map[int]bool{}
	for s, set := range m.objects {
		c.objects[s] = cloneMap(set)
	}
	c.recs = cloneMap(m.recs)
	c.disk = cloneMap(m.disk)
	c.src = map[string][]int{}
	for s, v := range m.src {
		c.src[s] = slices.Clone(v)
	}
	c.discovered = slices.Clone(m.discovered)
	return &c
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func versionContent(s string, v int) map[string]string {
	return map[string]string{
		"SKILL.md":         s + " v" + strconv.Itoa(v) + "\n",
		"notes/detail.txt": strings.Repeat(s+"-"+strconv.Itoa(v)+" ", 3),
	}
}
