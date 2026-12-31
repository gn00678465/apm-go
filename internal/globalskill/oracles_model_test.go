package globalskill

import (
	"maps"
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

const (
	dmgChanged = "SKILL.md is changed"
	dmgNoSkill = "SKILL.md is deleted"
	dmgLost    = "another file is deleted"
	dmgExtra   = "a file is added"
	dmgUsed    = "a __pycache__ directory and a .DS_Store file are added"
	dmgGone    = "the whole object is deleted"
	dmgLink    = "a file becomes a link to the same content"
)

var oDamages = []string{dmgChanged, dmgNoSkill, dmgLost, dmgExtra, dmgUsed, dmgGone, dmgLink}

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
	used     bool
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
	nohash  bool
	pnohash bool
	blames  int
}

func (r mRec) pending() mRec {
	return mRec{dir: r.pdir, version: r.pver, mode: r.pmode, nohash: r.pnohash}
}

func (r mRec) unproven() bool {
	return r.nohash && r.mode == "copy" || r.pend && r.pnohash && r.pmode == "copy"
}

func (r mRec) marked(status string) mRec {
	if !r.unproven() {
		r.status, r.blames = status, 0
	}
	return r
}

const (
	pOK = iota
	pConflict
	pError
)

type mSkill struct {
	link   bool
	src    int
	revs   []int
	active int
	back   bool
}

type model struct {
	windows    bool
	canSym     bool
	symOK      bool
	failing    map[string]bool
	rmFailing  map[string]bool
	pjFailing  map[string]bool
	alias      map[string]bool
	nested     map[string]bool
	busy       map[dKey]bool
	cfg        map[string]bool
	cfgSrc     map[string]int
	enabled    map[string]map[string]bool
	tEnabled   map[string]bool
	groups     map[string][]string
	tGroups    map[string][]string
	exclude    map[string]map[string]bool
	sOff       map[string]bool
	tOff       map[string]bool
	dir        map[string]int
	st         map[string]*mSkill
	objects    map[string]map[int]bool
	damaged    map[string]map[int]string
	recs       map[mKey]mRec
	disk       map[dKey]mEntry
	src        map[string][]int
	discovered []string
	linked     map[string]bool
	emptied    map[string]bool
}

func newModel(windows, canSym bool) *model {
	m := &model{
		windows: windows, canSym: canSym, symOK: true,
		failing: map[string]bool{}, rmFailing: map[string]bool{}, pjFailing: map[string]bool{}, alias: map[string]bool{}, nested: map[string]bool{}, busy: map[dKey]bool{}, cfg: map[string]bool{}, cfgSrc: map[string]int{}, enabled: map[string]map[string]bool{},
		tEnabled: map[string]bool{}, dir: map[string]int{},
		st: map[string]*mSkill{}, objects: map[string]map[int]bool{}, damaged: map[string]map[int]string{},
		recs: map[mKey]mRec{}, disk: map[dKey]mEntry{}, src: map[string][]int{},
		discovered: []string{}, linked: map[string]bool{}, emptied: map[string]bool{},
		groups: map[string][]string{}, tGroups: map[string][]string{}, exclude: map[string]map[string]bool{}, sOff: map[string]bool{}, tOff: map[string]bool{},
	}
	for _, t := range oTargets {
		m.enabled[t] = map[string]bool{}
		m.exclude[t] = map[string]bool{}
	}
	for _, s := range oSkills {
		m.src[s] = make([]int, oSources+1)
		for i := range m.src[s] {
			m.src[s][i] = 1
		}
		m.objects[s] = map[int]bool{}
		m.damaged[s] = map[int]string{}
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

func (m *model) desired(k mKey) bool { return m.assigned(k) && !m.sOff[k.s] && !m.tOff[k.t] }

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
	if !ok || sk.active == 0 || !m.whole(s, sk.active) {
		return 0, false
	}
	return sk.active, true
}

func (m *model) whole(s string, v int) bool {
	return m.objects[s][v] && (m.damaged[s][v] == "" || m.damaged[s][v] == dmgUsed)
}

func (m *model) dangling(k mKey) bool {
	rec, has := m.recs[k]
	e := m.disk[dKey{k.t, k.s, rec.dir}]
	return has && k.s != oLinkSkill && isLinkMode(rec.mode) && e.kind == eOurs && isLinkMode(e.mode) && !m.objects[k.s][e.version]
}

func (m *model) damage(op oOp) (int, bool) {
	vs := slices.Sorted(maps.Keys(m.objects[op.Skill]))
	if len(vs) == 0 {
		return 0, false
	}
	v := vs[op.Keep%len(vs)]
	if sk, ok := m.st[op.Skill]; ok && op.On && m.objects[op.Skill][sk.active] {
		v = sk.active
	}
	if !m.whole(op.Skill, v) || op.Broken == dmgUsed && m.damaged[op.Skill][v] == dmgUsed {
		return 0, false
	}
	if op.Broken == dmgGone {
		delete(m.objects[op.Skill], v)
		delete(m.damaged[op.Skill], v)
	} else {
		m.damaged[op.Skill][v] = op.Broken
	}
	return v, true
}

func (m *model) reconcile(in func(mKey) bool, force bool) []mKey {
	var keys []mKey
	for _, k := range m.allKeys() {
		_, has := m.recs[k]
		if in(k) && (m.desired(k) || has) {
			keys = append(keys, k)
		}
	}
	skip := func(k mKey) bool {
		rec, has := m.recs[k]
		return has && !force && rec.unproven()
	}
	for _, k := range keys {
		if _, has := m.recs[k]; has && !m.desired(k) && !skip(k) {
			m.remove(k, force)
		}
	}
	for _, k := range keys {
		if m.desired(k) && !skip(k) {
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
	m.settleRollbacks(in)
	return keys
}

func (m *model) settleRollbacks(in func(mKey) bool) {
	for s, sk := range m.st {
		covered, done := false, true
		for _, t := range oTargets {
			k := mKey{t, s}
			rec, has := m.recs[k]
			covered = covered || in(k)
			if (has || m.desired(k)) && (!has || !m.desired(k) || rec.pend || rec.status != "ok" || rec.version != sk.active) {
				done = false
			}
		}
		if covered && done {
			sk.back = false
		}
	}
}

func (m *model) stale(k mKey) bool {
	rec, has := m.recs[k]
	sk, ok := m.st[k.s]
	return has && ok && k.s != oLinkSkill && m.desired(k) && (rec.version != sk.active || rec.pend && rec.pver != sk.active)
}

func (m *model) adoptable(k mKey) (mRec, bool) {
	at := m.here(k)
	e := m.disk[at]
	_, has := m.recs[k]
	_, known := m.st[k.s]
	return mRec{dir: at.d, version: e.version, mode: e.mode, status: "ok"},
		!has && !known && !m.linked[k.s] && m.placed(k.s) && k.s != oLinkSkill && e.kind == eOurs && isLinkMode(e.mode) && m.allowed(k.t, e.mode)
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

func (m *model) unproject(k mKey, rec mRec, force bool) int {
	if m.failing[k.t] || m.rmFailing[k.t] {
		return pError
	}
	at := dKey{k.t, k.s, rec.dir}
	e := m.disk[at]
	switch {
	case e.kind == eAbsent:
		return pOK
	case force:
		m.disk[at] = mEntry{}
		return pOK
	case m.busy[at] && e.kind == eOurs && e.mode == "copy" && rec.mode == "copy":
		return pError
	case matchesRecord(e, rec):
		m.disk[at] = mEntry{}
	}
	return pOK
}

func (m *model) remove(k mKey, force bool) {
	rec := m.recs[k]
	if rec.pend {
		if m.unproject(k, rec.pending(), force) != pOK {
			m.recs[k] = rec.marked("error")
			return
		}
		rec.dropPending()
	}
	if m.unproject(k, rec, force) != pOK {
		m.recs[k] = rec.marked("error")
		return
	}
	delete(m.recs, k)
}

func (m *model) place(at dKey, ver int, rec *mRec, force bool) (mEntry, int) {
	e := m.disk[at]
	linkHere := e.kind == eOurs && isLinkMode(e.mode) && e.version == ver
	fresh := mEntry{kind: eOurs, version: ver, mode: m.newMode(at.t)}
	fresh.used = fresh.mode == "copy" && m.damaged[at.s][ver] == dmgUsed
	switch {
	case e.kind == eAbsent:
		return fresh, pOK
	case linkHere && m.allowed(at.t, e.mode):
		return e, pOK
	case linkHere, force:
		return fresh, pOK
	case rec == nil:
		return e, pConflict
	case e.kind == eOurs && isLinkMode(e.mode) && isLinkMode(rec.mode) && e.version == rec.version:
		return fresh, pOK
	case m.busy[at] && e.kind == eOurs && e.mode == "copy" && rec.mode == "copy":
		return e, pError
	case e.kind == eOurs && e.mode == "copy" && rec.mode == "copy" && e.version == rec.version:
		if e.version == ver && e.used == (m.damaged[at.s][ver] == dmgUsed) {
			return e, pOK
		}
		return fresh, pOK
	}
	return e, pConflict
}

func (r *mRec) dropPending() { r.pend, r.pdir, r.pver, r.pmode, r.pnohash = false, 0, 0, "", false }

func (m *model) project(k mKey, force bool) {
	rec, has := m.recs[k]
	fail := func(outcome int) {
		if has {
			m.recs[k] = rec.marked(map[int]string{pConflict: "conflict", pError: "error"}[outcome])
		}
	}
	ver, ok := m.sourceVersion(k.s)
	if !ok {
		if has {
			m.recs[k] = rec.blaming(m.st[k.s].active)
		}
		return
	}
	at := m.here(k)
	newFirst := has && rec.pend && rec.pdir != at.d && rec.dir == at.d && force
	if has && rec.pend && rec.pdir != at.d && m.disk[dKey{k.t, k.s, rec.dir}].kind == eAbsent {
		pAt := dKey{k.t, k.s, rec.pdir}
		pe := m.disk[pAt]
		switch {
		case m.busy[pAt] && pe.kind == eOurs && pe.mode == "copy" && rec.pmode == "copy":
			fail(pError)
			return
		case matchesRecord(pe, rec.pending()) && !rec.pending().unproven():
			status, blames := rec.status, rec.blames
			rec = rec.pending()
			rec.status, rec.blames = status, blames
			m.recs[k] = rec
			newFirst = false
		default:
			newFirst = force
		}
	}
	if m.failing[k.t] || at.d == dNested {
		fail(pError)
		return
	}
	if has && rec.pend && !newFirst {
		unwritten := false
		switch at.d {
		case rec.dir:
			if _, st := m.place(at, ver, &rec, force); st != pOK {
				fail(st)
				return
			}
			if m.unproject(k, rec.pending(), force) != pOK {
				fail(pError)
				return
			}
		case rec.pdir:
			p := rec.pending()
			if _, st := m.place(at, ver, &p, force); st != pOK {
				if st == pConflict {
					rec.dropPending()
					m.recs[k] = rec
				}
				fail(st)
				return
			}
			if unwritten = m.disk[at].kind == eAbsent || force; unwritten {
				break
			}
			if m.unproject(k, rec, force) != pOK {
				fail(pError)
				return
			}
			status, blames := rec.status, rec.blames
			rec = p
			rec.status, rec.blames = status, blames
			m.recs[k] = rec
		default:
			if _, st := m.place(at, ver, nil, force); st != pOK {
				fail(st)
				return
			}
			if m.unproject(k, rec.pending(), force) != pOK {
				fail(pError)
				return
			}
		}
		if !unwritten {
			rec.dropPending()
			m.recs[k] = rec
		}
	}
	if m.pjFailing[k.t] {
		fail(pError)
		return
	}
	inPlace := has && at.d == rec.dir
	var recorded *mRec
	if inPlace {
		recorded = &rec
	}
	e, st := m.place(at, ver, recorded, force)
	if st != pOK {
		fail(st)
		return
	}
	m.disk[at] = e
	next := mRec{dir: at.d, version: ver, mode: e.mode, status: "ok"}
	if newFirst {
		left := rec.pending()
		rec = next
		rec.pend, rec.pdir, rec.pver, rec.pmode, rec.pnohash = true, left.dir, left.version, left.mode, left.nohash
		if rec.unproven() {
			rec.status = "conflict"
		}
		if m.unproject(k, left, force) != pOK {
			fail(pError)
			return
		}
	} else if has && !inPlace {
		rec.pend, rec.pdir, rec.pver, rec.pmode, rec.pnohash = true, at.d, ver, e.mode, false
		if m.unproject(k, rec, force) != pOK {
			fail(pError)
			return
		}
	}
	m.recs[k] = next
}

func (m *model) fetch(s string, fresh bool) {
	v := versionCode(m.cfgSrc[s], m.src[s][m.cfgSrc[s]])
	m.objects[s][v] = true
	if !m.whole(s, v) {
		delete(m.damaged[s], v)
	}
	sk, ok := m.st[s]
	if !ok || fresh {
		sk = &mSkill{}
		m.st[s] = sk
	}
	sk.src = m.cfgSrc[s]
	sk.revs = append([]int{v}, slices.DeleteFunc(slices.Clone(sk.revs), func(r int) bool { return r == v })...)
	sk.active, sk.back = v, false
}

func inScope(targets []string, skill string) func(mKey) bool {
	return func(k mKey) bool { return k.s == skill && (len(targets) == 0 || slices.Contains(targets, k.t)) }
}

func onTarget(t string) func(mKey) bool { return func(k mKey) bool { return k.t == t } }

type mResult struct {
	err     bool
	why     string
	fetches int
	scope   []mKey
	force   bool
	split   bool
	forced  []mKey
}

func (r mResult) forcedKeys() []mKey {
	switch {
	case !r.force:
		return nil
	case r.split:
		return r.forced
	}
	return r.scope
}

func fetchesOf(s string) int {
	if s == oLinkSkill {
		return 0
	}
	return 1
}

func (m *model) register(op oOp) mResult {
	r := mResult{fetches: fetchesOf(op.Skill)}
	if m.cfg[op.Skill] && m.cfgSrc[op.Skill] != op.Src {
		r.err = true
		return r
	}
	m.cfgSrc[op.Skill] = op.Src
	sk, ok := m.st[op.Skill]
	switch fresh := !m.cfg[op.Skill] || !ok || sk.src != op.Src; {
	case fresh && op.Skill == oLinkSkill:
		m.st[op.Skill] = &mSkill{link: true, src: op.Src}
	case fresh, op.Skill != oLinkSkill && !m.whole(op.Skill, sk.active):
		m.fetch(op.Skill, fresh)
	}
	m.cfg[op.Skill] = true
	return r
}

func (m *model) install(op oOp) mResult {
	reg := m.register(op)
	if reg.err {
		return reg
	}
	for _, t := range op.Targets {
		m.enableKey(t, op.Skill)
	}
	r := m.reconcileNamed(product(op.Targets, []string{op.Skill}), op.Force)
	m.contentIsWhole([]string{op.Skill}, r.scope)
	r.fetches = reg.fetches
	return r
}

func (m *model) uninstall(s string, force bool) mResult {
	var r mResult
	_, known := m.st[s]
	left := m.cfg[s] || known || m.deployed(s) || m.stored(s)
	for _, t := range oTargets {
		if rec, ok := m.adoptable(mKey{t, s}); ok {
			m.recs[mKey{t, s}] = rec
			left = true
		}
	}
	if !left {
		r.err = true
		return r
	}
	delete(m.cfg, s)
	delete(m.sOff, s)
	for _, t := range oTargets {
		delete(m.enabled[t], s)
		delete(m.exclude[t], s)
	}
	for g, members := range m.groups {
		m.groups[g] = without2(members, s)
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
			if op.Kind == opEnable {
				m.enableKey(t, op.Skill)
			} else {
				m.disableKey(t, op.Skill)
			}
		}
		return m.reconcileNamed(product(op.Targets, []string{op.Skill}), op.Force && op.Kind == opEnable)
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
		found := m.previous(op.Skill)
		if op.Rev != 0 {
			found = op.Rev
		}
		if found == 0 || !m.whole(op.Skill, found) {
			r.err = true
			return r
		}
		sk.back = sk.back || sk.active != found
		sk.active = found
		r.scope = m.reconcile(inScope(nil, op.Skill), false)
	case opUninstall:
		if op.Denied == ownStoreDenied || op.Denied != "" && m.placed(op.Skill) {
			r.err = true
			return r
		}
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
				if rec, ok := m.adoptable(k); ok && op.Denied == "" && !m.objects[k.s][rec.version] {
					m.recs[k] = rec
					flagged = append(flagged, k)
					continue
				}
				_, has := m.recs[k]
				if (m.desired(k) && m.disk[m.here(k)].kind == eAbsent) || (has && !m.desired(k)) || m.dangling(k) || m.stale(k) {
					flagged = append(flagged, k)
				}
			}
			if len(flagged) > 0 {
				r.scope = m.reconcile(func(k mKey) bool { return slices.Contains(flagged, k) }, false)
			}
			m.markDamaged(flagged)
			m.settleRollbacks(func(mKey) bool { return true })
		}
		m.discovered = []string{}
		for _, t := range oTargets {
			for _, s := range oSkills {
				k := mKey{t, s}
				rec, has := m.recs[k]
				managed := has && (rec.dir == m.dir[t] || rec.pend && rec.pdir == m.dir[t])
				e := m.disk[m.here(k)]
				if (e.kind == eUser && e.userKind != "file" && e.userKind != ownStoreLinkEntry || e.kind == eOurs && m.shows(s, e)) && !managed {
					m.discovered = append(m.discovered, t+":"+s)
				}
			}
		}
	case opBatchInstall:
		return m.batchInstall(op)
	default:
		return m.applyGroup(op)
	}
	return r
}

func (m *model) shows(s string, e mEntry) bool {
	return !isLinkMode(e.mode) || s == oLinkSkill || m.objects[s][e.version] && m.damaged[s][e.version] != dmgNoSkill
}

func (m *model) previous(s string) int {
	sk := m.st[s]
	if sk.back {
		return sk.active
	}
	start := slices.Index(sk.revs, sk.active) + 1
	for _, v := range sk.revs[start:] {
		if v != sk.active && m.objects[s][v] {
			return v
		}
	}
	return 0
}

func (m *model) explicitRevs(s string) []int {
	sk, ok := m.st[s]
	if !ok || sk.link || !m.cfg[s] || sk.src != m.cfgSrc[s] {
		return nil
	}
	prev := m.previous(s)
	var out []int
	for _, v := range sk.revs {
		if v != sk.active && v != prev && m.objects[s][v] {
			out = append(out, v)
		}
	}
	return out
}

func (m *model) lockable(t string, first string) (string, []dKey) {
	for _, s := range nestCandidates(first) {
		rec, has := m.recs[mKey{t, s}]
		if !has {
			continue
		}
		var out []dKey
		for _, r := range []mRec{rec, rec.pending()} {
			if r.mode == "" {
				continue
			}
			at := dKey{t, s, r.dir}
			if e := m.disk[at]; e.kind == eOurs && e.mode == "copy" {
				out = append(out, at)
			}
		}
		if len(out) > 0 {
			return s, out
		}
	}
	return first, nil
}

func (m *model) hashless(t string, first string, pending bool) (string, dKey, bool) {
	for _, s := range nestCandidates(first) {
		rec, has := m.recs[mKey{t, s}]
		if !has {
			continue
		}
		mainOK := rec.mode == "copy" && !rec.nohash
		pendOK := rec.pend && rec.pmode == "copy" && !rec.pnohash
		switch {
		case pending && pendOK, !mainOK && pendOK:
			return s, dKey{t, s, rec.pdir}, true
		case mainOK:
			return s, dKey{t, s, rec.dir}, false
		}
	}
	return "", dKey{}, false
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
		if _, ok := m.st[s]; m.cfg[s] && !ok || m.linked[s] {
			continue
		}
		delete(m.emptied, s)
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
			delete(m.damaged[s], v)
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
	c.pjFailing = cloneMap(m.pjFailing)
	c.alias = cloneMap(m.alias)
	c.nested = cloneMap(m.nested)
	c.busy = cloneMap(m.busy)
	c.cfg = cloneMap(m.cfg)
	c.cfgSrc = cloneMap(m.cfgSrc)
	c.enabled = map[string]map[string]bool{}
	for t, set := range m.enabled {
		c.enabled[t] = cloneMap(set)
	}
	c.tEnabled = cloneMap(m.tEnabled)
	c.groups = cloneMap(m.groups)
	c.tGroups = cloneMap(m.tGroups)
	c.exclude = map[string]map[string]bool{}
	for t, set := range m.exclude {
		c.exclude[t] = cloneMap(set)
	}
	c.sOff = cloneMap(m.sOff)
	c.tOff = cloneMap(m.tOff)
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
	c.damaged = map[string]map[int]string{}
	for s, set := range m.damaged {
		c.damaged[s] = cloneMap(set)
	}
	c.recs = cloneMap(m.recs)
	c.disk = cloneMap(m.disk)
	c.src = map[string][]int{}
	for s, v := range m.src {
		c.src[s] = slices.Clone(v)
	}
	c.discovered = slices.Clone(m.discovered)
	c.linked = cloneMap(m.linked)
	c.emptied = cloneMap(m.emptied)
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
