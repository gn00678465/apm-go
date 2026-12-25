package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func (e *groupEnv) followItsDirectory(skill string) {
	e.t.Helper()
	e.edit(func(c *globalskill.Config) {
		sk := c.Skills[globalskill.SkillID(skill)]
		sk.Source.Type = globalskill.SourceLocalLink
		c.Skills[globalskill.SkillID(skill)] = sk
	})
}

func (e *groupEnv) objectNote() string {
	e.t.Helper()
	text := e.runCode(1, "global", "doctor")
	var out globalDoctorOutput
	if err := json.Unmarshal([]byte(e.runCode(1, "global", "doctor", "--json")), &out); err != nil {
		e.t.Fatal(err)
	}
	var notes []string
	for _, f := range out.Findings {
		if objectFaults[f.Kind] != "" {
			notes = append(notes, f.Note)
		}
	}
	if len(notes) != 1 {
		e.t.Fatalf("doctor --json has the notes %q, want one:\n%s", notes, text)
	}
	if !strings.Contains(text, "   i "+notes[0]+"\n") {
		e.t.Fatalf("doctor prints\n%s\nwithout the note of --json, %q", text, notes[0])
	}
	return notes[0]
}

func TestGlobalDoctor_TheHintForALinkedSkillWithDamagedContentWorks(t *testing.T) {
	damages := map[string]func(t *testing.T, object string){
		"modified":   func(t *testing.T, object string) { writeTestFile(t, filepath.Join(object, "SKILL.md"), "mine\n") },
		"unreadable": func(t *testing.T, object string) { holdUnreadable(t, filepath.Join(object, "SKILL.md")) },
	}
	cases := map[string]struct {
		skill   string
		prepare func(e *groupEnv)
		between func(e *groupEnv)
		want    string
		on      []projector.TargetKey
	}{
		"both targets": {skill: "demo", want: "apm-go global enable demo --target claude,codex", on: []projector.TargetKey{tcClaude, tcCodex}},
		"one target": {
			skill:   "demo",
			between: func(e *groupEnv) { e.mustRun("global", "enable", "demo", "--target", "codex") },
			want:    "apm-go global enable demo --target claude",
			on:      []projector.TargetKey{tcClaude, tcCodex},
		},
		"an unfinished move": {
			skill: "demo",
			prepare: func(e *groupEnv) {
				e.editTarget(tcClaude, func(c *globalskill.TargetConfig) { c.OverrideSkillsDir = filepath.Join(e.home, "moved") })
				e.stuck = true
				e.runCode(1, "global", "enable", "demo", "--target", "claude")
				e.stuck = false
				if rec, _ := e.record(tcClaude, "demo"); rec.Pending == nil {
					e.t.Fatal("the move left no pending entry")
				}
			},
			want: "apm-go global enable demo --target claude,codex",
			on:   []projector.TargetKey{tcCodex},
		},
		"a name with a dash":           {skill: "-demo", want: "apm-go global enable --target claude,codex -- -demo", on: []projector.TargetKey{tcClaude, tcCodex}},
		"a name with a dash and a dot": {skill: "-x.y", want: "apm-go global enable --target claude,codex -- '-x.y'", on: []projector.TargetKey{tcClaude, tcCodex}},
	}
	for damage, breakObject := range damages {
		for name, tc := range cases {
			t.Run(damage+", "+name, func(t *testing.T) {
				e := newGroupEnv(t, symlinksWork(t))
				e.mustRun("global", "install", e.source(tc.skill), "--target", "claude,codex")
				if tc.prepare != nil {
					tc.prepare(e)
				}
				object := e.paths().ObjectDir(globalskill.SkillID(tc.skill), e.state().Skills[globalskill.SkillID(tc.skill)].ActiveRev)
				breakObject(t, object)
				e.followItsDirectory(tc.skill)
				if tc.between != nil {
					tc.between(e)
				}
				note := e.objectNote()
				if !strings.Contains(note, "'"+tc.want+"'") || strings.Contains(note, "global upgrade") {
					t.Fatalf("the note is %q, want it to name '%s' and not upgrade", note, tc.want)
				}
				if warns := strings.Contains(note, "without the changes made inside that copy"); warns != (damage == "modified") {
					t.Errorf("the note of %s content is %q", damage, note)
				}
				e.mustRun(shellWords(t, strings.TrimPrefix(tc.want, "apm-go "))...)
				e.mustRun("global", "doctor")
				for _, target := range tc.on {
					e.assertSkill(target, tc.skill, skillDoc(tc.skill, tc.skill+" one"))
				}
				for _, target := range []projector.TargetKey{tcClaude, tcCodex} {
					if rec, _ := e.record(target, tc.skill); rec.Status != globalskill.ProjectionOK || rec.Pending != nil || rec.SourcePath != filepath.Join(e.src, tc.skill) {
						t.Errorf("the record of %s is %s", target, recordText(t, rec))
					}
				}
			})
		}
	}
}

func TestGlobalDoctor_TheHintForALinkedSkillDoesNotEnableItAgain(t *testing.T) {
	e := newGroupEnv(t, symlinksWork(t))
	e.mustRun("global", "install", e.source("demo"), "--target", "claude,codex")
	writeTestFile(t, filepath.Join(e.paths().ObjectDir("demo", e.state().Skills["demo"].ActiveRev), "SKILL.md"), "mine\n")
	e.followItsDirectory("demo")
	e.editTarget(tcClaude, func(c *globalskill.TargetConfig) { c.Skills = nil })
	note := e.objectNote()
	for _, want := range []string{"'apm-go global enable demo --target codex'", "'apm-go global doctor --fix' to remove it from claude"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note %q does not hold %q", note, want)
		}
	}
	e.mustRun("global", "enable", "demo", "--target", "codex")
	if note := e.objectNote(); strings.Contains(note, "global enable") {
		t.Fatalf("the note %q enables a skill the config does not want there", note)
	}
	e.runCode(1, "global", "doctor", "--fix")
	e.mustRun("global", "doctor")
	e.assertNoSkill(tcClaude, "demo")
}

func TestGlobalDoctor_TheHintForACopiedSkillStaysUpgrade(t *testing.T) {
	e := newGroupEnv(t, symlinksWork(t))
	e.mustRun("global", "install", e.source("demo"), "--target", "claude")
	writeTestFile(t, filepath.Join(e.paths().ObjectDir("demo", e.state().Skills["demo"].ActiveRev), "SKILL.md"), "mine\n")
	want := "run 'apm-go global upgrade demo', or install the skill again, to store its source's content; that deletes every change made inside the stored copy"
	if note := e.objectNote(); note != want {
		t.Errorf("the note is %q, want %q", note, want)
	}
}

func TestGlobalCommands_ALinkedSkillNeverChecksItsStoredContent(t *testing.T) {
	e := newGroupEnv(t, symlinksWork(t))
	e.mustRun("global", "install", e.source("demo"), "--target", "claude,codex")
	writeTestFile(t, filepath.Join(e.paths().ObjectDir("demo", e.state().Skills["demo"].ActiveRev), "SKILL.md"), "mine\n")
	e.followItsDirectory("demo")
	stdout, stderr, code := e.run("global", "rollback", "demo")
	if out := stdout + stderr; code != 1 || !strings.Contains(out, "is a local-link skill and has no revisions") || strings.Contains(out, "global upgrade") {
		t.Errorf("rollback exits %d and prints\n%s", code, out)
	}
	for _, args := range [][]string{{"upgrade", "demo"}, {"install", filepath.Join(e.src, "demo"), "--link", "--target", "claude"}, {"enable", "demo", "--target", "claude,codex"}} {
		if out := e.mustRun(append([]string{"global"}, args...)...); strings.Contains(out, "stored copy") {
			t.Errorf("%s prints a hint about the stored content:\n%s", args[0], out)
		}
	}
	e.mustRun("global", "doctor")
}
