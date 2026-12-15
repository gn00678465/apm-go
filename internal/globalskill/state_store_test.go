package globalskill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStateStore_MissingFileIsEmptyState(t *testing.T) {
	st, err := NewStateStore(testPaths(t)).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st, NewState()) {
		t.Errorf("Load() = %+v, want an empty state", st)
	}
}

func TestStateStore_SpecExampleRoundTripsByteForByte(t *testing.T) {
	p := testPaths(t)
	example, err := os.ReadFile(filepath.Join("testdata", "state_example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.StateFile(), example, 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewStateStore(p)
	st, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	proj := st.Projections[ProjectionKey{Target: TargetClaude, Skill: "anti-slop"}]
	if proj.Mode != ModeSymlink || proj.LastError != nil || len(st.Skills["anti-slop"].Revisions) != 2 {
		t.Fatalf("Load() did not read the example: %+v", st)
	}
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != strings.ReplaceAll(string(example), "\r\n", "\n") {
		t.Errorf("Save(Load(example)) =\n%s\nwant\n%s", got, example)
	}
}

func fullState() State {
	msg := "permission denied"
	imported := SkillID("anti-slop")
	rev := Digest("sha256-" + strings.Repeat("1", 64))
	at := time.Date(2026, 12, 15, 8, 30, 0, 0, time.UTC)
	return State{
		Skills: map[SkillID]SkillState{
			"anti-slop": {
				Description:       "Removes AI writing patterns",
				SourceRefResolved: "https://github.com/org/repo.git",
				SourceRevision:    "abc",
				RemoteRevision:    "def",
				ActiveRev:         rev,
				ContentHash:       rev,
				Status:            SkillOK,
				UpdateStatus:      UpdateAvailable,
				LastCheckedAt:     at,
				LastCheckError:    &msg,
				Revisions:         []SkillRevision{{Rev: rev, ResolvedRef: "main", Commit: "abc", ObjectPath: ObjectPath("anti-slop", rev), InstalledAt: at}},
			},
			"linked": {Status: SkillMissing, UpdateStatus: UpdateUnknown, Revisions: []SkillRevision{}},
		},
		Projections: map[ProjectionKey]SkillProjection{
			{Target: TargetAntigravity, Skill: "anti-slop"}: {
				SkillID: "anti-slop", Target: TargetAntigravity, TargetPath: "/h/.gemini/config/skills/anti-slop",
				SourcePath: "/h/.apm/global/objects/anti-slop/" + string(rev), Mode: ModeCopy, Status: ProjectionConflict,
				SourceHash: rev, SyncedAt: at, LastError: &msg,
			},
		},
		Discovered: []DiscoveredSkill{{ID: "d1", Target: TargetCodex, FoundPath: "/h/.codex/skills/x", NameGuess: "x", Fingerprint: string(rev), ImportedSkillID: &imported}},
	}
}

func TestStateStore_RoundTrip(t *testing.T) {
	s := NewStateStore(testPaths(t))
	want := fullState()
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load(Save(s)) =\n%+v\nwant\n%+v", got, want)
	}
}

func TestStateStore_SaveDoesNotChangeCallerState(t *testing.T) {
	st := NewState()
	st.Skills["x"] = SkillState{Status: SkillOK, UpdateStatus: UpdateUnknown}
	if err := NewStateStore(testPaths(t)).Save(st); err != nil {
		t.Fatal(err)
	}
	if st.Skills["x"].Revisions != nil {
		t.Error("Save changed the caller's map")
	}
}

func TestStateStore_RejectsBadFiles(t *testing.T) {
	good, err := os.ReadFile(filepath.Join("testdata", "state_example.json"))
	if err != nil {
		t.Fatal(err)
	}
	example := string(good)
	for _, tt := range []struct {
		name    string
		data    string
		corrupt bool
	}{
		{"truncated", example[:len(example)/2], true},
		{"empty", "", true},
		{"not an object", "[]", true},
		{"trailing data", example + "{}", true},
		{"unknown field", strings.Replace(example, `"discovered": []`, `"discovered": [], "extra": 1`, 1), true},
		{"bad digest", strings.Replace(example, `"active_rev": "sha256-e5f6`, `"active_rev": "md5-e5f6`, 1), true},
		{"bad mode", strings.Replace(example, `"mode": "symlink"`, `"mode": "hardlink"`, 1), true},
		{"key does not match entry", strings.Replace(example, `"claude:anti-slop"`, `"codex:anti-slop"`, 1), true},
		{"bad key", strings.Replace(example, `"claude:anti-slop"`, `"claude-anti-slop"`, 1), true},
		{"missing status", strings.Replace(example, `"status": "ok",
      "update_status"`, `"update_status"`, 1), true},
		{"repeated revision", strings.Replace(example, `"rev": "sha256-a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4"`, `"rev": "sha256-e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8"`, 1), true},
		{"future schema", strings.Replace(example, `"schema_version": 1`, `"schema_version": 2`, 1), false},
		{"no schema", strings.Replace(example, `"schema_version": 1,`, ``, 1), false},
		{"string schema", strings.Replace(example, `"schema_version": 1`, `"schema_version": "1"`, 1), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.data == example {
				t.Fatal("the case did not change the example")
			}
			p := testPaths(t)
			if err := os.MkdirAll(p.Root(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.StateFile(), []byte(tt.data), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := NewStateStore(p).Load()
			var corrupt *CorruptStateError
			var version *SchemaVersionError
			switch {
			case tt.corrupt && !errors.As(err, &corrupt):
				t.Errorf("Load() = %v, want a *CorruptStateError", err)
			case !tt.corrupt && !errors.As(err, &version):
				t.Errorf("Load() = %v, want a *SchemaVersionError", err)
			case err != nil && !strings.Contains(err.Error(), p.StateFile()):
				t.Errorf("error %q does not name %s", err, p.StateFile())
			}
		})
	}
}

func TestStateStore_SaveRefusesInvalidState(t *testing.T) {
	p := testPaths(t)
	st := NewState()
	st.Projections[ProjectionKey{Target: TargetClaude, Skill: "a"}] = SkillProjection{SkillID: "b", Target: TargetClaude, Mode: ModeSymlink, Status: ProjectionOK}
	if err := NewStateStore(p).Save(st); err == nil {
		t.Fatal("Save accepted a projection whose key does not match it")
	}
	if _, err := os.Stat(p.StateFile()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Save wrote %s for an invalid state: %v", p.StateFile(), err)
	}
}

func TestStateStore_FailedSaveKeepsOldFileAndLeavesNoTemp(t *testing.T) {
	p := testPaths(t)
	s := NewStateStore(p)
	if err := os.MkdirAll(filepath.Join(p.StateFile(), "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(fullState()); err == nil {
		t.Fatal("Save over a non-empty directory succeeded")
	}
	if info, err := os.Stat(filepath.Join(p.StateFile(), "keep")); err != nil || !info.IsDir() {
		t.Errorf("the failed Save changed %s: %v", p.StateFile(), err)
	}
	if left := staleTempFiles(t, p.Root()); len(left) != 0 {
		t.Errorf("the failed Save left %v", left)
	}
}

func TestStateStore_ReadersNeverSeeAPartialFile(t *testing.T) {
	p := testPaths(t)
	s := NewStateStore(p)
	if err := s.Save(NewState()); err != nil {
		t.Fatal(err)
	}
	big := NewState()
	for i := range 400 {
		id := SkillID(fmt.Sprintf("skill-%03d", i))
		big.Skills[id] = SkillState{Description: strings.Repeat("d", 200), Status: SkillOK, UpdateStatus: UpdateUnknown, Revisions: []SkillRevision{}}
	}
	var stop atomic.Bool
	var saved atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			st := NewState()
			if i%2 == 0 {
				st = big
			}
			if err := s.Save(st); err == nil {
				saved.Add(1)
			} else if runtime.GOOS != "windows" {
				t.Errorf("Save: %v", err)
			}
		}
		stop.Store(true)
	}()
	reads := 0
	for !stop.Load() {
		st, err := s.Load()
		var corrupt *CorruptStateError
		if errors.As(err, &corrupt) {
			t.Fatalf("a reader saw a partial file: %v", err)
		}
		if err == nil {
			reads++
			if n := len(st.Skills); n != 0 && n != len(big.Skills) {
				t.Fatalf("a reader saw %d skills, want 0 or %d", n, len(big.Skills))
			}
		}
	}
	wg.Wait()
	if saved.Load() == 0 || reads == 0 {
		t.Fatalf("no overlap: %d saves, %d reads", saved.Load(), reads)
	}
}
