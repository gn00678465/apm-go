package globalskill

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func editRecord(t *testing.T, e svcEnv, key ProjectionKey, fn func(rec map[string]any)) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(fileBytes(t, e.svc.Paths.StateFile())), &doc); err != nil {
		t.Fatal(err)
	}
	fn(doc["projections"].(map[string]any)[keyText(t, key)].(map[string]any))
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.svc.Paths.StateFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type userDirs map[string]map[string]string

func besides(t *testing.T, places ...string) userDirs {
	t.Helper()
	out := userDirs{}
	for _, p := range places {
		mine := filepath.Join(filepath.Dir(p), "mine")
		writeTree(t, mine, map[string]string{"SKILL.md": "private"})
		out[mine] = homeSnapshot(mine)
	}
	return out
}

func (u userDirs) kept(t *testing.T, after string) {
	t.Helper()
	for p, want := range u {
		if got := homeSnapshot(p); len(want) < 2 || !mapsEqual(got, want) {
			t.Errorf("after %s %s changed: %v", after, p, diffKeys(got, want))
		}
	}
}

func unchangedWithoutForce(t *testing.T, e svcEnv, key ProjectionKey) {
	t.Helper()
	state := fileBytes(t, e.svc.Paths.StateFile())
	res, err := e.svc.Enable(key.Skill, on(key.Target), false)
	clean(t, "the same command without force", res.Reconcile, err)
	if len(res.Reconcile.Results) != 1 || res.Reconcile.Results[0].Outcome != OutcomeUnchanged {
		t.Errorf("the same command without force = %+v, want it unchanged", res.Reconcile.Results)
	}
	if got := fileBytes(t, e.svc.Paths.StateFile()); got != state {
		t.Errorf("the same command without force wrote state.json:\n%s\nwas\n%s", got, state)
	}
}

type brokenMove struct {
	pending, goal string
	oldGone       bool
}

func brokenMoves() map[string]brokenMove {
	return map[string]brokenMove{
		"a move to the pending":                            {pending: "moved", goal: "moved"},
		"a move to the pending with the old place empty":   {pending: "moved", goal: "moved", oldGone: true},
		"both records at one place":                        {pending: "old", goal: "old"},
		"both records at one place and a move":             {pending: "old", goal: "third"},
		"a move back":                                      {pending: "moved", goal: "old"},
		"a move back with the old place empty":             {pending: "moved", goal: "old", oldGone: true},
		"a move to a third place":                          {pending: "moved", goal: "third"},
		"a move to a third place with the old place empty": {pending: "moved", goal: "third", oldGone: true},
	}
}

type brokenEntry struct {
	kind     string
	upgraded bool
	lacks    map[string]lacksHash
}

func brokenEntries() []brokenEntry {
	links := lackingHashes()
	delete(links, "the record")
	out := []brokenEntry{{"copy", false, lackingHashes()}, {"symlink", false, links}, {"symlink", true, links}}
	if runtime.GOOS == "windows" {
		out = append(out, brokenEntry{"junction", true, links})
	}
	return out
}

type brokenEnv struct {
	lockedMove
	places map[string]string
	goal   string
	last   string
	want   string
	mine   userDirs
	store  map[string]string
}

func breakMove(t *testing.T, b brokenMove, kind string, lacks lacksHash, upgraded bool) brokenEnv {
	t.Helper()
	if kind == "symlink" && !canMakeSymlinks(t.TempDir()) {
		t.Skip("this account cannot make symbolic links")
	}
	m, _ := unprovenMove(t, lacks, heldWhy{})
	x := brokenEnv{lockedMove: m, want: "A", places: map[string]string{"old": m.old, "moved": m.moved, "third": filepath.Join(m.env.home, "third", "demo")}}
	x.goal, x.last = x.places[b.goal], x.places["old"]
	pending := x.places[b.pending]
	source := ""
	editRecord(t, m.env, m.key, func(rec map[string]any) {
		p := rec["pending"].(map[string]any)
		p["target_path"] = pending
		source = p["source_path"].(string)
	})
	for name, p := range x.places {
		if name != "old" && name != b.pending || b.oldGone && name == "old" {
			if err := removeEntry2(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b.oldGone {
		x.last = pending
	}
	if kind != "copy" {
		if err := errors.Join(removeEntry2(pending), makeDirLink(source, pending, kind == "junction")); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Dir(x.goal)
	if b.goal == "old" {
		dir = ""
	}
	setOverride(t, m.env, m.target, dir)
	if upgraded {
		writeTree(t, filepath.Join(m.env.src, "a"), map[string]string{"SKILL.md": "B"})
		res, err := m.env.svc.Upgrade(UpgradeRequest{Skills: ids("demo")})
		if err != nil || len(res.Skills) != 1 || len(res.Skills[0].Reconcile.Problems()) != 1 {
			t.Fatalf("Upgrade without force = %+v, %v; want the projection left alone", res, err)
		}
		x.want = "B"
	}
	x.mine = besides(t, x.places["old"], x.places["moved"], x.places["third"])
	x.store = homeSnapshot(filepath.Join(m.env.svc.Paths.Root(), "objects"))
	return x
}

func (x brokenEnv) force() (ReconcileReport, error) {
	res, err := x.env.svc.Enable(x.key.Skill, on(x.target), true)
	return res.Reconcile, err
}

func (x brokenEnv) wantKept(t *testing.T, after string) {
	t.Helper()
	x.mine.kept(t, after)
	if got := homeSnapshot(filepath.Join(x.env.svc.Paths.Root(), "objects")); !mapsEqual(got, x.store) {
		t.Errorf("after %s the object store changed: %v", after, diffKeys(got, x.store))
	}
}

func (x brokenEnv) wantConverged(t *testing.T) {
	t.Helper()
	rep, err := x.force()
	clean(t, "Enable with force", rep, err)
	x.wantDone(t)
}

func (x brokenEnv) wantDone(t *testing.T) {
	t.Helper()
	for _, p := range x.places {
		if p != x.goal {
			assertAbsent(t, p)
		}
	}
	if got := readSkill(t, x.goal); got != x.want {
		t.Errorf("%s holds %q, want %q", x.goal, got, x.want)
	}
	rec := x.env.state(t).Projections[x.key]
	if rec.Status != ProjectionOK || rec.SourceHash == "" || rec.Pending != nil || rec.TargetPath != x.goal {
		t.Errorf("record = %+v", rec)
	}
	if got := homeSnapshot(x.goal); rec.Mode == projector.ModeCopy && len(got) != 2 {
		t.Errorf("%s holds %v, want a fresh copy", x.goal, got)
	}
	x.wantKept(t, "the enable")
	unchangedWithoutForce(t, x.env, x.key)
}

func (x brokenEnv) wantDeployed(t *testing.T, before map[string]string) {
	t.Helper()
	var held []string
	for _, p := range x.places {
		if got := readSkill(t, p); got == "A" || got == "B" {
			held = append(held, p)
		}
	}
	if len(held) == 0 {
		t.Error("no place holds the whole skill")
	}
	rec := x.env.state(t).Projections[x.key]
	saved := rec.TargetPath == x.goal && !(rec.Mode == projector.ModeCopy && rec.SourceHash == "")
	if p := rec.Pending; p != nil && p.TargetPath == x.goal && !(p.Mode == projector.ModeCopy && p.SourceHash == "") {
		saved = true
	}
	if got := homeSnapshot(x.last); !saved && !mapsEqual(got, before) {
		t.Errorf("%s changed before state.json records the new place: %v", x.last, diffKeys(got, before))
	}
	x.wantKept(t, "the failure")
}

func eachBrokenMove(t *testing.T, run func(t *testing.T, start func(t *testing.T) brokenEnv)) {
	for name, b := range brokenMoves() {
		for _, c := range brokenEntries() {
			for what, lacks := range c.lacks {
				t.Run(fmt.Sprintf("%s: a %s: %s lacks its hash: upgraded %v", name, c.kind, what, c.upgraded), func(t *testing.T) {
					t.Parallel()
					run(t, func(t *testing.T) brokenEnv { return breakMove(t, b, c.kind, lacks, c.upgraded) })
				})
			}
		}
	}
}

func TestForce_ABrokenMoveConvergesAndKeepsADeploymentWhicheverStateWriteFails(t *testing.T) {
	t.Parallel()
	eachBrokenMove(t, func(t *testing.T, start func(t *testing.T) brokenEnv) {
		for n := 1; ; n++ {
			x := start(t)
			before, writes := homeSnapshot(x.last), 0
			x.env.svc.commitFault = func() error {
				if writes++; writes == n {
					return errCommitFault
				}
				return nil
			}
			rep, err := x.force()
			if writes < n {
				clean(t, "Enable with force and no failure", rep, err)
				x.wantDone(t)
				if n == 1 {
					t.Error("the enable never wrote state.json")
				}
				return
			}
			if !errors.Is(err, errCommitFault) {
				t.Fatalf("write %d fails: Enable with force = %+v, %v", n, rep.Results, err)
			}
			x.wantDeployed(t, before)
			x.env.svc.commitFault = nil
			x.wantConverged(t)
			if t.Failed() {
				t.Fatalf("with write %d of state.json failing", n)
			}
		}
	})
}

func TestForce_ABrokenMoveKeepsADeploymentWhenTheDiskFails(t *testing.T) {
	t.Parallel()
	faults := map[string]func(inner Projector, aborted *bool) Projector{
		"nothing can be written":   func(inner Projector, _ *bool) Projector { return reviewNoProject{inner} },
		"nothing can be removed":   func(inner Projector, _ *bool) Projector { return removeFails{inner, true} },
		"the run ends at the swap": func(inner Projector, aborted *bool) Projector { return commitAbort{inner, aborted} },
	}
	eachBrokenMove(t, func(t *testing.T, start func(t *testing.T) brokenEnv) {
		for name, fault := range faults {
			x := start(t)
			before, inner, aborted := homeSnapshot(x.last), x.env.svc.NewProjector, false
			x.env.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return fault(inner(reg), &aborted) }
			x.env.svc.commitFault = func() error {
				if aborted {
					return errCommitFault
				}
				return nil
			}
			rep, err := x.force()
			if err != nil && !aborted {
				t.Fatalf("%s: Enable with force = %+v, %v; want the failure in the report", name, rep.Results, err)
			}
			x.wantDeployed(t, before)
			x.env.svc.NewProjector, x.env.svc.commitFault = inner, nil
			x.wantConverged(t)
			if t.Failed() {
				t.Fatalf("with the fault %q", name)
			}
		}
	})
}
