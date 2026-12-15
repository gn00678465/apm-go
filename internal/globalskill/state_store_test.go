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

	"github.com/apm-go/apm/internal/globalskill/projector"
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
	proj := st.Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "anti-slop"}]
	if proj.Mode != projector.ModeSymlink || proj.LastError != nil || len(st.Skills["anti-slop"].Revisions) != 2 {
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
	rev := projector.Digest("sha256-" + strings.Repeat("1", 64))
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
			{Target: projector.TargetAntigravity, Skill: "anti-slop"}: {
				SkillID: "anti-slop", Target: projector.TargetAntigravity, TargetPath: "/h/.gemini/config/skills/anti-slop",
				SourcePath: "/h/.apm/global/objects/anti-slop/" + string(rev), Mode: projector.ModeCopy, Status: ProjectionConflict,
				SourceHash: rev, SyncedAt: at, LastError: &msg,
			},
		},
		Discovered: []DiscoveredSkill{{ID: "d1", Target: projector.TargetCodex, FoundPath: "/h/.codex/skills/x", NameGuess: "x", Fingerprint: string(rev), ImportedSkillID: &imported}},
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
		{"duplicate top-level key", strings.Replace(example, `"discovered": []`, `"discovered": [], "discovered": []`, 1), true},
		{"duplicate schema_version", strings.Replace(example, `"schema_version": 1`, `"schema_version": 2, "schema_version": 1`, 1), true},
		{"duplicate skill", strings.Replace(example, `"skills": {`, `"skills": {"anti-slop": {"source_ref_resolved": "", "source_revision": "", "remote_revision": "", "status": "missing", "update_status": "unknown", "last_check_error": null, "revisions": []},`, 1), true},
		{"duplicate projection", strings.Replace(example, `"projections": {`, `"projections": {"claude:anti-slop": {"skill_id": "anti-slop", "target": "claude", "target_path": "", "source_path": "", "mode": "copy", "status": "ok", "last_error": null},`, 1), true},
		{"duplicate field of a skill", strings.Replace(example, `"status": "ok",`, `"status": "ok", "status": "error",`, 1), true},
		{"duplicate field of a revision", strings.Replace(example, `"resolved_ref": "v1.1.0",`, `"resolved_ref": "v1.1.0", "resolved_ref": "v9",`, 1), true},
		{"duplicate field of a projection", strings.Replace(example, `"mode": "symlink",`, `"mode": "symlink", "mode": "copy",`, 1), true},
		{"duplicate field of a discovered skill", strings.Replace(example, `"discovered": []`, `"discovered": [{"id": "d", "id": "e", "target": "claude", "found_path": "", "name_guess": "", "fingerprint": ""}]`, 1), true},
		{"pending with a bad mode", strings.Replace(example, `"last_error": null
    }`, `"last_error": null, "pending": {"target_path": "/a", "source_path": "/b", "mode": "hardlink"}
    }`, 1), true},
		{"pending with no target_path", strings.Replace(example, `"last_error": null
    }`, `"last_error": null, "pending": {"target_path": "", "source_path": "/b", "mode": "copy"}
    }`, 1), true},
		{"pending with an unknown field", strings.Replace(example, `"last_error": null
    }`, `"last_error": null, "pending": {"target_path": "/a", "source_path": "/b", "mode": "copy", "status": "ok"}
    }`, 1), true},
		{"copy pending with no source_hash", strings.Replace(example, `"last_error": null
    }`, `"last_error": null, "pending": {"target_path": "/a", "source_path": "/b", "mode": "copy"}
    }`, 1), true},
		{"copy pending with an empty source_hash", strings.Replace(example, `"last_error": null
    }`, `"last_error": null, "pending": {"target_path": "/a", "source_path": "/b", "mode": "copy", "source_hash": ""}
    }`, 1), true},
		{"copy projection with no source_hash", strings.Replace(strings.Replace(example, `"mode": "symlink",`, `"mode": "copy",`, 1), `"source_hash": "sha256-e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8e5f6a7b8",
      "synced_at"`, `"synced_at"`, 1), true},
		{"bad source_type", strings.Replace(example, `"source_ref_resolved"`, `"source_type": "ftp", "source_ref_resolved"`, 1), true},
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
	st.Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "a"}] = SkillProjection{SkillID: "b", Target: projector.TargetClaude, Mode: projector.ModeSymlink, Status: ProjectionOK}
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

func TestStateStore_SaveRefusesWhatLoadRejects(t *testing.T) {
	p := testPaths(t)
	s := NewStateStore(p)
	if err := s.Save(fullState()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	bad := SkillID("bad id")
	st := fullState()
	st.Discovered = []DiscoveredSkill{{ID: "d", Target: projector.TargetClaude, FoundPath: t.TempDir(), ImportedSkillID: &bad}}
	if err := s.Save(st); err == nil {
		t.Fatal("Save accepted a discovered skill whose imported_skill_id Load rejects")
	}
	after, err := os.ReadFile(p.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("the refused Save changed %s", p.StateFile())
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load after the refused Save: %v", err)
	}
	if !reflect.DeepEqual(got, fullState()) {
		t.Errorf("Load after the refused Save = %+v", got)
	}
	if left := staleTempFiles(t, p.Root()); len(left) != 0 {
		t.Errorf("the refused Save left %v", left)
	}
}

func TestCheckDuplicateKeys_NamesTheObject(t *testing.T) {
	for _, tt := range []struct{ data, want string }{
		{`{"a": 1, "a": 2}`, `key "a" appears twice at the top level`},
		{`{"skills": {"x": {"status": "ok", "status": "error"}}}`, `key "status" appears twice in skills.x`},
		{`{"skills": {"x": {"revisions": [{"rev": "r"}, {"rev": "r", "rev": "s"}]}}}`, `key "rev" appears twice in skills.x.revisions[1]`},
		{`{"discovered": [[], {"id": "d", "id": "e"}]}`, `key "id" appears twice in discovered[1]`},
		{`{"a": {"k": 1}, "b": {"k": 1}, "c": [{"k": 1}, {"k": 2}]}`, ``},
	} {
		err := checkKeys([]byte(tt.data), nil)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("checkKeys(%s, nil) = %v, want nil", tt.data, err)
		case tt.want != "" && (err == nil || err.Error() != tt.want):
			t.Errorf("checkKeys(%s, nil) = %v, want %q", tt.data, err, tt.want)
		}
	}
}

func TestStateStore_RejectsFieldNamesInAnotherCase(t *testing.T) {
	good, err := os.ReadFile(filepath.Join("testdata", "state_example.json"))
	if err != nil {
		t.Fatal(err)
	}
	example := string(good)
	for _, tt := range []struct{ name, data, key string }{
		{"review: skills overwritten by SKILLS", `{"schema_version":1,"skills":{"a":{"status":"ok","update_status":"unknown","source_revision":"one"}},"SKILLS":null}`, "SKILLS"},
		{"review: schema_version overwritten by SCHEMA_VERSION", `{"schema_version":2,"SCHEMA_VERSION":1,"skills":{}}`, "SCHEMA_VERSION"},
		{"review: source_revision overwritten by SOURCE_REVISION", `{"schema_version":1,"skills":{"a":{"status":"ok","update_status":"unknown","source_revision":"one","SOURCE_REVISION":"two"}}}`, "SOURCE_REVISION"},
		{"schema_version only in another case", `{"SCHEMA_VERSION":1,"skills":{}}`, "SCHEMA_VERSION"},
		{"top level", strings.Replace(example, `"discovered": []`, `"Discovered": []`, 1), "Discovered"},
		{"top level projections", strings.Replace(example, `"projections": {`, `"Projections": {`, 1), "Projections"},
		{"skill", strings.Replace(example, `"source_revision": "9f8e7d6c",`, `"Source_Revision": "9f8e7d6c",`, 1), "Source_Revision"},
		{"skill revisions", strings.Replace(example, `"revisions": [`, `"REVISIONS": [`, 1), "REVISIONS"},
		{"revision", strings.Replace(example, `"resolved_ref": "v1.0.0",`, `"resolved_ref": "v1.0.0", "RESOLVED_REF": "v9",`, 1), "RESOLVED_REF"},
		{"projection", strings.Replace(example, `"mode": "symlink",`, `"mode": "symlink", "Mode": "copy",`, 1), "Mode"},
		{"discovered", strings.Replace(example, `"discovered": []`, `"discovered": [{"id": "d", "ID": "e", "target": "claude", "found_path": "", "name_guess": "", "fingerprint": ""}]`, 1), "ID"},
		{"discovered imported_skill_id", strings.Replace(example, `"discovered": []`, `"discovered": [{"id": "d", "target": "claude", "found_path": "", "name_guess": "", "fingerprint": "", "Imported_Skill_ID": "x"}]`, 1), "Imported_Skill_ID"},
		{"skill key with a long s", strings.Replace(example, `"source_revision": "9f8e7d6c",`, `"source_revision": "9f8e7d6c", "\u017fource_revision": "x",`, 1), "\u017fource_revision"},
		{"top-level key with the Kelvin sign", strings.Replace(example, `"discovered": []`, `"discovered": [], "s\u212aills": null`, 1), "s\u212aills"},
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
			if !errors.As(err, &corrupt) {
				t.Fatalf("Load() = %v, want a *CorruptStateError", err)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("%q", tt.key)) || !strings.Contains(err.Error(), p.StateFile()) {
				t.Errorf("Load() = %v, want an error naming %s and the key %q", err, p.StateFile(), tt.key)
			}
		})
	}
}

func TestCheckFieldNames_NamesTheObject(t *testing.T) {
	for _, tt := range []struct{ data, want string }{
		{`{"Skills": {}}`, `unknown field "Skills" at the top level; field names are case-sensitive, want "skills"`},
		{`{"skills": {"x": {"STATUS": "ok"}}}`, `unknown field "STATUS" in skills.x; field names are case-sensitive, want "status"`},
		{`{"skills": {"x": {"revisions": [{"rev": "r"}, {"Rev": "s"}]}}}`, `unknown field "Rev" in skills.x.revisions[1]; field names are case-sensitive, want "rev"`},
		{`{"projections": {"claude:x": {"modes": "copy"}}}`, `unknown field "modes" in projections.claude:x`},
		{`{"discovered": [{"id": "d", "Target": "claude"}]}`, `unknown field "Target" in discovered[0]; field names are case-sensitive, want "target"`},
		{`{"skills": {"X": {"status": "ok"}, "x": {"status": "ok"}}, "projections": {"claude:X": {}, "claude:x": {}}}`, ``},
		{`{"skills": {"x": {"last_checked_at": "2026-12-15T08:30:00Z", "last_check_error": null, "revisions": null}}}`, ``},
	} {
		err := checkKeys([]byte(tt.data), reflect.TypeFor[stateFile]())
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("checkKeys(%s) = %v, want nil", tt.data, err)
		case tt.want != "" && (err == nil || err.Error() != tt.want):
			t.Errorf("checkKeys(%s) = %v, want %q", tt.data, err, tt.want)
		}
	}
}

func TestCheckKeys_FollowsTheGoType(t *testing.T) {
	type nested struct {
		Ptr   *SkillRevision            `json:"ptr"`
		List  []*SkillRevision          `json:"list"`
		ByKey map[string]*SkillRevision `json:"by_key"`
		At    time.Time                 `json:"at"`
		Key   ProjectionKey             `json:"key"`
		Plain string
		Gone  string `json:"-"`
	}
	typ := reflect.TypeFor[nested]()
	for _, tt := range []struct{ data, want string }{
		{`{"ptr": {"Rev": "r"}}`, `unknown field "Rev" in ptr; field names are case-sensitive, want "rev"`},
		{`{"list": [null, {"REV": "r"}]}`, `unknown field "REV" in list[1]; field names are case-sensitive, want "rev"`},
		{`{"by_key": {"A": {"Commit": "c"}}}`, `unknown field "Commit" in by_key.A; field names are case-sensitive, want "commit"`},
		{`{"plain": "x"}`, `unknown field "plain" at the top level; field names are case-sensitive, want "Plain"`},
		{`{"Gone": "x"}`, `unknown field "Gone" at the top level`},
		{`{"ptr": {"rev": "r"}, "list": [{"commit": "c"}], "by_key": {"A": {"Commit2": 1}}}`, `unknown field "Commit2" in by_key.A`},
		{`{"ptr": null, "list": [], "by_key": {"A": {"rev": "r", "object_path": "o"}}, "at": {"X": 1}, "key": {"Y": 2}, "Plain": "x"}`, ``},
	} {
		err := checkKeys([]byte(tt.data), typ)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("checkKeys(%s) = %v, want nil", tt.data, err)
		case tt.want != "" && (err == nil || err.Error() != tt.want):
			t.Errorf("checkKeys(%s) = %v, want %q", tt.data, err, tt.want)
		}
	}
}

func TestStateStore_PendingAndLedgerSourceRoundTrip(t *testing.T) {
	p := testPaths(t)
	hash := projector.Digest("sha256-" + strings.Repeat("ab", 32))
	st := State{
		Skills: map[SkillID]SkillState{"demo": {SourceType: SourceGit, SourceRef: "https://example.com/r.git", SourceSubpath: "skills/demo", SourceBranch: "main", Status: SkillOK, UpdateStatus: UpdateUnknown, Revisions: []SkillRevision{}}},
		Projections: map[ProjectionKey]SkillProjection{{Target: projector.TargetCodex, Skill: "demo"}: {
			SkillID: "demo", Target: projector.TargetCodex, TargetPath: "/old/demo", SourcePath: "/objects/demo/a", Mode: projector.ModeSymlink, Status: ProjectionError, LastError: errText("locked"),
			Pending: &PendingProjection{TargetPath: "/new/demo", SourcePath: "/objects/demo/b", Mode: projector.ModeCopy, SourceHash: hash},
		}},
		Discovered: []DiscoveredSkill{},
	}
	if err := NewStateStore(p).Save(st); err != nil {
		t.Fatal(err)
	}
	got, err := NewStateStore(p).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, st) {
		t.Errorf("round trip:\ngot  %+v\nwant %+v", got, st)
	}
}

func TestStateStore_ACopyNeedsItsSourceHash(t *testing.T) {
	hash := projector.Digest("sha256-" + strings.Repeat("ab", 32))
	withPending := func(p PendingProjection) State {
		st := fullState()
		k := ProjectionKey{Target: projector.TargetAntigravity, Skill: "anti-slop"}
		rec := st.Projections[k]
		rec.Pending = &p
		st.Projections[k] = rec
		return st
	}
	noHash := fullState()
	k := ProjectionKey{Target: projector.TargetAntigravity, Skill: "anti-slop"}
	rec := noHash.Projections[k]
	rec.SourceHash = ""
	noHash.Projections[k] = rec
	for name, st := range map[string]State{
		"a copy pending":    withPending(PendingProjection{TargetPath: "/n/anti-slop", SourcePath: "/s", Mode: projector.ModeCopy}),
		"a copy projection": noHash,
	} {
		t.Run(name, func(t *testing.T) {
			p := testPaths(t)
			s := NewStateStore(p)
			if err := s.Save(fullState()); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(p.StateFile())
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Save(st); err == nil {
				t.Fatal("Save accepted a copy with no source_hash")
			}
			if after, err := os.ReadFile(p.StateFile()); err != nil || string(after) != string(before) {
				t.Errorf("the refused Save changed %s: %v", p.StateFile(), err)
			}
		})
	}
	t.Run("a link pending", func(t *testing.T) {
		p := testPaths(t)
		st := withPending(PendingProjection{TargetPath: "/n/anti-slop", SourcePath: "/s", Mode: projector.ModeSymlink})
		if err := NewStateStore(p).Save(st); err != nil {
			t.Fatalf("Save of a link pending with no source_hash: %v", err)
		}
		got, err := NewStateStore(p).Load()
		if err != nil || !reflect.DeepEqual(got, st) {
			t.Errorf("Load = %+v, %v", got, err)
		}
	})
	t.Run("a copy pending with its hash", func(t *testing.T) {
		p := testPaths(t)
		st := withPending(PendingProjection{TargetPath: "/n/anti-slop", SourcePath: "/s", Mode: projector.ModeCopy, SourceHash: hash})
		if err := NewStateStore(p).Save(st); err != nil {
			t.Fatal(err)
		}
		if _, err := NewStateStore(p).Load(); err != nil {
			t.Fatal(err)
		}
	})
}
