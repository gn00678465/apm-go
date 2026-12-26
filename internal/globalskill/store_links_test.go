package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func storeWithObject(t *testing.T) (Paths, ObjectStore, string, map[string]string) {
	t.Helper()
	p := testPaths(t)
	s := NewObjectStore(p)
	rev, _, err := s.Ingest("first", skillSource(t, map[string]string{"SKILL.md": "v1"}))
	if err != nil {
		t.Fatal(err)
	}
	dir := p.ObjectDir("first", rev)
	return p, s, dir, readTree(t, dir)
}

func assertUnchanged(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	if got := readTree(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("the existing object %s changed:\n got %v\nwant %v", dir, got, want)
	}
}

func wantStoreDirError(t *testing.T, err error, path string) {
	t.Helper()
	var de *StoreDirError
	if !errors.As(err, &de) {
		t.Errorf("error = %v, want a *StoreDirError", err)
		return
	}
	if de.Path != path {
		t.Errorf("StoreDirError.Path = %s, want %s", de.Path, path)
	}
}

func TestObjectStore_SkillObjectsDirLinkedToAnExistingRevIsRefused(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			p, s, existing, before := storeWithObject(t)
			link(t, existing, p.SkillObjectsDir("second"))
			_, _, err := s.Ingest("second", skillSource(t, map[string]string{"SKILL.md": "v2"}))
			wantStoreDirError(t, err, p.SkillObjectsDir("second"))
			assertUnchanged(t, existing, before)
			if ok, err := s.Has("second", "sha256-0000000000000000000000000000000000000000000000000000000000000000"); ok || err == nil {
				t.Errorf("Has through a linked objects/second = %v, %v; want an error", ok, err)
			}
		})
	}
}

func TestObjectStore_StagingLinkedToAnExistingRevIsRefused(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			p, s, existing, before := storeWithObject(t)
			if err := os.Remove(p.StagingDir()); err != nil {
				t.Fatal(err)
			}
			link(t, existing, p.StagingDir())
			if dir, err := s.CreateStaging(); err == nil {
				t.Errorf("CreateStaging through a linked staging/ = %s", dir)
			} else {
				wantStoreDirError(t, err, p.StagingDir())
			}
			_, _, err := s.Ingest("other", skillSource(t, map[string]string{"SKILL.md": "v2"}))
			wantStoreDirError(t, err, p.StagingDir())
			assertUnchanged(t, existing, before)
		})
	}
}

func TestObjectStore_ObjectsDirLinkedToAnotherStoreIsRefused(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			other, _, existing, before := storeWithObject(t)
			p := testPaths(t)
			if err := os.MkdirAll(p.Root(), 0o755); err != nil {
				t.Fatal(err)
			}
			link(t, other.ObjectsDir(), p.ObjectsDir())
			_, _, err := NewObjectStore(p).Ingest("first", skillSource(t, map[string]string{"SKILL.md": "v2"}))
			wantStoreDirError(t, err, p.ObjectsDir())
			assertUnchanged(t, existing, before)
			if entries, _ := os.ReadDir(other.SkillObjectsDir("first")); len(entries) != 1 {
				t.Errorf("objects/first of the other store holds %d entries, want 1", len(entries))
			}
		})
	}
}

func TestObjectStore_IngestReportsAStagingDirectoryItCannotRemove(t *testing.T) {
	p := testPaths(t)
	s := NewObjectStore(p)
	s.removeAll = func(string) error { return errors.New("injected removal failure") }
	rev, _, err := s.Ingest("demo", skillSource(t, map[string]string{"SKILL.md": "x"}))
	var ce *StagingCleanupError
	if !errors.As(err, &ce) {
		t.Fatalf("Ingest with a failing cleanup = %v, want a *StagingCleanupError", err)
	}
	if filepath.Dir(ce.Dir) != p.StagingDir() {
		t.Errorf("StagingCleanupError.Dir = %s, want a directory of %s", ce.Dir, p.StagingDir())
	}
	if _, statErr := os.Stat(ce.Dir); statErr != nil {
		t.Errorf("the reported staging directory %s: %v", ce.Dir, statErr)
	}
	if ok, hasErr := s.Has("demo", rev); !ok || hasErr != nil {
		t.Errorf("Has(demo, %q) = %v, %v; the object was stored before the cleanup failed", rev, ok, hasErr)
	}
}

func TestObjectStore_IngestJoinsACleanupFailureToTheMainError(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			p, s, existing, _ := storeWithObject(t)
			link(t, existing, p.SkillObjectsDir("second"))
			s.removeAll = func(string) error { return errors.New("injected removal failure") }
			_, _, err := s.Ingest("second", skillSource(t, map[string]string{"SKILL.md": "v2"}))
			wantStoreDirError(t, err, p.SkillObjectsDir("second"))
			var ce *StagingCleanupError
			if !errors.As(err, &ce) {
				t.Errorf("Ingest = %v, want the *StagingCleanupError joined to it", err)
			}
		})
	}
}

func TestAcquireLock_RefusesALinkAtTheLockPath(t *testing.T) {
	p, _, existing, before := storeWithObject(t)
	symlink(t, filepath.Join(existing, "planted"), p.LockFile())
	if l, err := AcquireLock(p.LockFile(), time.Second); err == nil {
		l.Release()
		t.Fatal("AcquireLock through a symlink into an object succeeded")
	}
	assertUnchanged(t, existing, before)
	if err := os.Remove(p.LockFile()); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(existing, "SKILL.md"), p.LockFile())
	if l, err := AcquireLock(p.LockFile(), time.Second); err == nil {
		l.Release()
		t.Fatal("AcquireLock through a symlink to a file of an object succeeded")
	}
	assertUnchanged(t, existing, before)
}
