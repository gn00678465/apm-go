package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestForce_TheOnlyWholeSkillOutlivesAFailedStateWrite(t *testing.T) {
	t.Parallel()
	for goal, c := range map[string]struct {
		lacks  lacksHash
		broken string
	}{
		"moved": {lacksHash{main: true}, "moved"},
		"old":   {lacksHash{pending: true}, "old"},
		"third": {lacksHash{pending: true}, "old"},
	} {
		t.Run(goal, func(t *testing.T) {
			t.Parallel()
			x := breakMove(t, brokenMove{pending: "moved", goal: goal}, "copy", c.lacks, false)
			if err := removeEntry2(filepath.Join(x.places[c.broken], "SKILL.md")); err != nil {
				t.Fatal(err)
			}
			writes := 0
			x.env.svc.commitFault = func() error {
				if writes++; writes == 1 {
					return errCommitFault
				}
				return nil
			}
			if _, err := x.force(); !errors.Is(err, errCommitFault) {
				t.Fatalf("Enable with force = %v, want the failed write", err)
			}
			x.wantWhole(t, "the failed write")
			x.env.svc.commitFault = nil
			x.wantConverged(t)
		})
	}
}

func TestForce_TheOnlyWholeSkillOutlivesAnInterruptedRunAndAFailedRerun(t *testing.T) {
	t.Parallel()
	x := breakMove(t, brokenMove{"moved", "third", true}, "copy", lacksHash{pending: true}, false)
	writeTree(t, x.goal, map[string]string{"other.txt": "mine"})
	inner, aborted := x.env.svc.NewProjector, false
	x.env.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return commitAbort{inner(reg), &aborted} }
	x.env.svc.commitFault = func() error {
		if aborted {
			return errCommitFault
		}
		return nil
	}
	if _, err := x.force(); !aborted || err == nil {
		t.Fatalf("the first run was not interrupted: %v", err)
	}
	if rec := x.env.state(t).Projections[x.key]; rec.TargetPath != x.goal || rec.Pending == nil || rec.Pending.TargetPath != x.places["moved"] {
		t.Fatalf("after the interrupted run the record is %+v, want the new place with the pending kept", rec)
	}
	x.env.svc.NewProjector = inner
	if _, err := x.force(); !errors.Is(err, errCommitFault) {
		t.Fatalf("the rerun = %v, want the failed write", err)
	}
	x.wantWhole(t, "the failed rerun")
	x.env.svc.commitFault = nil
	x.wantConverged(t)
}

func (x brokenEnv) whole(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, p := range x.places {
		if got := readSkill(t, p); got == "A" || got == "B" {
			out = append(out, p)
		}
	}
	return out
}

func (x brokenEnv) wantWhole(t *testing.T, after string) {
	t.Helper()
	if len(x.whole(t)) == 0 {
		t.Errorf("after %s no place holds the whole skill", after)
	}
	x.wantKept(t, after)
}

type damagedMove struct {
	goal, main, pending string
	mineAtGoal          bool
	link                bool
	lacks               lacksHash
}

func (d damagedMove) String() string {
	out := fmt.Sprintf("to %s: the record's place %s, the pending's %s: hash lost by the record %v, by the pending %v", d.goal, d.main, d.pending, d.lacks.main, d.lacks.pending)
	if d.link {
		out += ": the pending a link"
	}
	if d.mineAtGoal {
		out += ": the user's directory at the goal"
	}
	return out
}

func damagedMoves() []damagedMove {
	var out []damagedMove
	onePending := lacksHash{pending: true}
	for _, goal := range []string{"old", "moved", "third"} {
		for _, main := range []string{"whole", "broken", "empty"} {
			for _, pending := range []string{"whole", "broken"} {
				each := []lacksHash{{main: true}, onePending, {true, true}}
				if main != pending && main != "empty" {
					each = append(each, lacksHash{})
				}
				for _, lacks := range each {
					out = append(out, damagedMove{goal: goal, main: main, pending: pending, lacks: lacks})
				}
				switch goal {
				case "old":
					if main == "broken" {
						out = append(out, damagedMove{goal: goal, main: "taken", pending: pending, lacks: onePending})
					}
				case "moved":
					if pending == "broken" {
						out = append(out, damagedMove{goal: goal, main: main, pending: "taken", lacks: onePending})
					}
				default:
					out = append(out, damagedMove{goal: goal, main: main, pending: pending, mineAtGoal: true, lacks: onePending})
				}
			}
			out = append(out, damagedMove{goal: goal, main: main, pending: "whole", link: true, lacks: onePending})
		}
	}
	return out
}

func (d damagedMove) start(t *testing.T) brokenEnv {
	t.Helper()
	kind := map[bool]string{false: "copy", true: "symlink"}[d.link]
	x := breakMove(t, brokenMove{"moved", d.goal, d.main == "empty"}, kind, d.lacks, false)
	for name, is := range map[string]string{"old": d.main, "moved": d.pending} {
		p := x.places[name]
		if d.lacks == (lacksHash{}) && is != "empty" {
			if err := os.RemoveAll(filepath.Join(p, "notes")); err != nil {
				t.Fatal(err)
			}
		}
		switch is {
		case "broken":
			if err := removeEntry2(filepath.Join(p, "SKILL.md")); err != nil {
				t.Fatal(err)
			}
			writeTree(t, p, map[string]string{"notes/keep.txt": "mine"})
		case "taken":
			if err := removeEntry2(p); err != nil {
				t.Fatal(err)
			}
			writeTree(t, p, map[string]string{"other.txt": "mine"})
		}
	}
	if d.mineAtGoal {
		writeTree(t, x.goal, map[string]string{"other.txt": "mine"})
	}
	return x
}

func copyHome(t *testing.T, from, to string) {
	t.Helper()
	if err := errors.Join(os.RemoveAll(to), os.CopyFS(to, os.DirFS(from))); err != nil {
		t.Fatal(err)
	}
}

var messages = regexp.MustCompile(`"(synced_at|last_error)": "([^"\\]|\\.)*"`)

func homeText(home string) string {
	var b strings.Builder
	snap := homeSnapshot(home)
	for _, p := range slices.Sorted(maps.Keys(snap)) {
		fmt.Fprintf(&b, "%s = %s\n", p, messages.ReplaceAllString(snap[p], ""))
	}
	return b.String()
}

func TestForce_NoChainOfFailuresLosesTheLastWholeSkill(t *testing.T) {
	t.Parallel()
	disk := map[string]func(inner Projector, aborted *bool) Projector{
		"nothing can be written":   func(inner Projector, _ *bool) Projector { return reviewNoProject{inner} },
		"nothing can be removed":   func(inner Projector, _ *bool) Projector { return removeFails{inner, true} },
		"the run ends at the swap": func(inner Projector, aborted *bool) Projector { return commitAbort{inner, aborted} },
	}
	for _, d := range damagedMoves() {
		t.Run(d.String(), func(t *testing.T) {
			t.Parallel()
			x := d.start(t)
			inner := x.env.svc.NewProjector
			type failure struct{ after, home string }
			seen := map[string]bool{homeText(x.env.home): true}
			queue := []failure{{"the start", filepath.Join(t.TempDir(), "0")}}
			copyHome(t, x.env.home, queue[0].home)
			for i := 0; i < len(queue); i++ {
				from := queue[i]
				run := func(fault string) bool {
					had := len(x.whole(t)) > 0
					rep, err := x.force()
					x.env.svc.NewProjector, x.env.svc.commitFault = inner, nil
					if err == nil && len(rep.Problems()) == 0 {
						x.wantDone(t)
						return true
					}
					after := from.after + ", then " + fault
					if x.wantKept(t, after); had && len(x.whole(t)) == 0 {
						t.Errorf("after %s no place holds the whole skill", after)
					}
					if text := homeText(x.env.home); !seen[text] {
						seen[text] = true
						queue = append(queue, failure{after, filepath.Join(filepath.Dir(queue[0].home), fmt.Sprint(len(queue)))})
						copyHome(t, x.env.home, queue[len(queue)-1].home)
					}
					return false
				}
				for name, fault := range disk {
					copyHome(t, from.home, x.env.home)
					aborted := false
					x.env.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return fault(inner(reg), &aborted) }
					x.env.svc.commitFault = func() error {
						if aborted {
							return errCommitFault
						}
						return nil
					}
					run(name)
				}
				for n, writes := 1, 1; writes >= n; n++ {
					copyHome(t, from.home, x.env.home)
					writes = 0
					x.env.svc.commitFault = func() error {
						if writes++; writes == n {
							return errCommitFault
						}
						return nil
					}
					if done := run(fmt.Sprintf("write %d of state.json fails", n)); !done && writes < n {
						t.Error("with every fault gone the command did not converge")
					}
				}
				if t.Failed() {
					t.Fatalf("from %s", from.after)
				}
			}
			if len(queue) < 2 {
				t.Error("no failure left anything behind")
			}
		})
	}
}

func TestForce_AnUnreadableCopyIsNotTakenForAnIncompleteOne(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		unreadable, broken string
		other, spare       bool
		kept               []string
	}{
		"the record's place unreadable, the pending whole":         {unreadable: "old", spare: true, kept: []string{"moved"}},
		"the record's place unreadable, the pending incomplete":    {unreadable: "old", broken: "moved", kept: []string{"old"}},
		"the record's place incomplete, the pending unreadable":    {unreadable: "moved", broken: "old", kept: []string{"moved"}},
		"the record's place whole, the pending unreadable":         {unreadable: "moved", spare: true, kept: []string{"old"}},
		"another revision at the record's, the pending unreadable": {unreadable: "moved", other: true, spare: true, kept: []string{"old"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := breakMove(t, brokenMove{pending: "moved", goal: "third"}, "copy", lacksHash{main: !c.other, pending: c.other}, c.other)
			if c.other {
				sk := x.env.state(t).Skills[x.key.Skill]
				editRecord(t, x.env, x.key, func(rec map[string]any) {
					rec["source_path"] = x.env.svc.Paths.ObjectDir(x.key.Skill, sk.ActiveRev)
					rec["source_hash"] = string(sk.ActiveRev)
				})
			}
			if c.broken != "" {
				if err := removeEntry2(filepath.Join(x.places[c.broken], "SKILL.md")); err != nil {
					t.Fatal(err)
				}
			}
			removed := c.spare && runtime.GOOS != "windows"
			if c.spare && !removed {
				c.kept = append(c.kept, c.unreadable)
			}
			before := map[string]map[string]string{}
			for _, place := range c.kept {
				before[place] = homeSnapshot(x.places[place])
			}
			free := lockSkillFile(t, x.places[c.unreadable])
			inner := x.env.svc.NewProjector
			x.env.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return reviewNoProject{inner(reg)} }
			if rep, err := x.force(); err == nil && len(rep.Problems()) == 0 {
				t.Fatalf("Enable with force while nothing can be written = %+v, want a problem", rep.Results)
			}
			if !removed {
				free()
			} else if _, err := os.Lstat(x.places[c.unreadable]); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: %v, want it removed, as the other place is whole", x.places[c.unreadable], err)
			}
			for place, want := range before {
				if got := homeSnapshot(x.places[place]); !mapsEqual(got, want) {
					t.Errorf("%s changed: %v", x.places[place], diffKeys(got, want))
				}
			}
			x.env.svc.NewProjector = inner
			x.wantConverged(t)
		})
	}
}

func TestForceWarnsAboutUnreadableMove(t *testing.T) {
	for how, hide := range unreadableKinds() {
		if how == "open elsewhere" {
			continue
		}
		for _, dangling := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dangling=%v", how, dangling), func(t *testing.T) {
				x := breakMove(t, brokenMove{pending: "moved", goal: "third"}, "copy", lacksHash{}, false)
				if dangling {
					symlink(t, filepath.Join(x.env.home, "gone"), filepath.Join(x.old, "a-link"))
				}
				file := filepath.Join(x.old, "SKILL.md")
				if dangling {
					file = filepath.Join(x.old, "notes", "keep.txt")
				}
				if !canHoldUnreadable(x.env.home) {
					t.Skip("read permissions are not enforced")
				}
				free, err := hide(file)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if _, err := os.Stat(file); err == nil {
						free()
					}
				}()
				var warned []string
				x.env.svc.WarnUnreadable = func(p string) { warned = append(warned, p) }
				rep, err := x.force()
				t.Logf("force: %+v, %v, warnings=%v", rep, err, warned)
				if err != nil || len(rep.Problems()) != 0 || !slices.Equal(warned, []string{file}) {
					t.Errorf("expected warning for %s and no failure", file)
				}
				if _, err := os.Stat(x.old); !os.IsNotExist(err) {
					t.Errorf("old remains: %v", err)
				}
				if got := readSkill(t, x.goal); got != "A" {
					t.Errorf("destination holds %q", got)
				}
			})
		}
	}
}
