package gitops

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func oracleWalkDir(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return out
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			out[slash] = "DIR"
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		out[slash] = "FILE:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

func makeLocalDepTree(t *testing.T, root, name string, count int) string {
	t.Helper()
	dep := filepath.Join(root, name)
	dataDir := filepath.Join(dep, ".apm", "skills", "big", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dep, "apm.yml"), []byte("name: "+name+"\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dep, ".apm", "skills", "big", "SKILL.md"), []byte("---\nname: big\ndescription: d\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if err := os.WriteFile(filepath.Join(dataDir, fmt.Sprintf("%d.txt", i)), []byte(fmt.Sprintf("file %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dep
}

func TestMaterializeLocalCopy_Property_StaleStageCleanedAndMatchesOracle(t *testing.T) {
	srcRoot := t.TempDir()
	depSrc := makeLocalDepTree(t, srcRoot, "dep", 20)
	oracleTree := oracleWalkDir(t, depSrc)

	for _, staleCount := range []int{0, 1, 3} {
		proj := t.TempDir()
		origDir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(proj); err != nil {
			t.Fatal(err)
		}
		modulesDir := filepath.Join(proj, "apm_modules")
		localDir := filepath.Join(modulesDir, "_local")
		for i := 0; i < staleCount; i++ {
			stageRoot := filepath.Join(localDir, fmt.Sprintf(".apm-copy-%d.tmp", 1000+i))
			stage := filepath.Join(stageRoot, ".apm", "skills", "big")
			if err := os.MkdirAll(stage, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageRoot, localCopyStageOwnerFile), []byte(localCopyStageOwnerText), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stage, "partial.txt"), []byte("partial"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		loader := &RealPackageLoader{ModulesDir: modulesDir}
		ref := &manifest.DependencyReference{
			Source:            "local",
			RepoURL:           "_local/dep",
			IsLocal:           true,
			LocalSourcePath:   depSrc,
			LocalDeclaredPath: depSrc,
		}
		_, loadErr := loader.materializeLocalCopy(ref)
		_ = os.Chdir(origDir)
		if loadErr != nil {
			t.Fatalf("staleCount=%d materializeLocalCopy: %v", staleCount, loadErr)
		}

		gotDir := filepath.Join(localDir, "dep")
		gotTree := oracleWalkDir(t, gotDir)
		if !reflect.DeepEqual(gotTree, oracleTree) {
			t.Fatalf("staleCount=%d tree mismatch: got %d entries, want %d", staleCount, len(gotTree), len(oracleTree))
		}
		entries, err := os.ReadDir(localDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".apm-copy-") && strings.HasSuffix(e.Name(), ".tmp") {
				t.Fatalf("staleCount=%d left staging dir %s", staleCount, e.Name())
			}
		}
	}
}

func TestCleanStaleLocalCopyStages_PreservesUserEmptyDirsAndLookalikes(t *testing.T) {
	modulesDir := t.TempDir()
	localDir := filepath.Join(modulesDir, "_local")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CleanStaleLocalCopyStages(modulesDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localDir); err != nil {
		t.Fatalf("user empty _local must survive when no stage dir existed: %v", err)
	}

	lookalike := filepath.Join(localDir, ".apm-copy-custom.tmp")
	if err := os.MkdirAll(lookalike, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(localDir, ".apm-copy-424242.tmp")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	var linkLookalike string
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		linkLookalike = filepath.Join(localDir, ".apm-copy-999999.tmp")
		if err := os.Symlink(outside, linkLookalike); err != nil {
			t.Fatal(err)
		}
	}
	if err := CleanStaleLocalCopyStages(modulesDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale stage removed, stat err=%v", err)
	}
	if _, err := os.Stat(lookalike); err != nil {
		t.Fatalf("user lookalike dir must survive: %v", err)
	}
	if linkLookalike != "" {
		if _, err := os.Lstat(linkLookalike); err != nil {
			t.Fatalf("symlink lookalike must survive: %v", err)
		}
	}
}

func TestMaterializeLocalCopy_FailureLeavesNoPartialOrStage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on windows")
	}
	srcRoot := t.TempDir()
	depSrc := makeLocalDepTree(t, srcRoot, "dep", 2)
	if err := os.Symlink(filepath.Join(srcRoot, "does-not-exist"), filepath.Join(depSrc, "dangling")); err != nil {
		t.Fatal(err)
	}

	proj := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	modulesDir := filepath.Join(proj, "apm_modules")
	loader := &RealPackageLoader{ModulesDir: modulesDir}
	ref := &manifest.DependencyReference{
		Source:            "local",
		RepoURL:           "_local/dep",
		IsLocal:           true,
		LocalSourcePath:   depSrc,
		LocalDeclaredPath: depSrc,
	}
	if _, err := loader.materializeLocalCopy(ref); err == nil {
		t.Fatal("expected error for dangling symlink")
	}
	if _, err := os.Stat(modulesDir); !os.IsNotExist(err) {
		t.Fatalf("expected newly created apm_modules removed on failure, stat err=%v", err)
	}
}

func TestCleanStaleLocalCopyStages_PreservesUserNonEmptyLookalikesAndCleansOwned(t *testing.T) {
	modulesDir := t.TempDir()
	localDir := filepath.Join(modulesDir, "_local")

	userDir := filepath.Join(localDir, ".apm-copy-123.tmp")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "mine"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	wrongMarker := filepath.Join(localDir, ".apm-copy-124.tmp")
	if err := os.MkdirAll(wrongMarker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongMarker, localCopyStageOwnerFile), []byte("wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongMarker, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	var linkMarker string
	if runtime.GOOS != "windows" {
		outsideMarker := filepath.Join(t.TempDir(), localCopyStageOwnerFile)
		if err := os.WriteFile(outsideMarker, []byte(localCopyStageOwnerText), 0o600); err != nil {
			t.Fatal(err)
		}
		linkMarker = filepath.Join(localDir, ".apm-copy-125.tmp")
		if err := os.MkdirAll(linkMarker, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideMarker, filepath.Join(linkMarker, localCopyStageOwnerFile)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(linkMarker, "keep.txt"), []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ownedStage := filepath.Join(localDir, ".apm-copy-126.tmp")
	if err := os.MkdirAll(ownedStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedStage, localCopyStageOwnerFile), []byte(localCopyStageOwnerText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedStage, "partial.txt"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	emptyStage := filepath.Join(localDir, ".apm-copy-127.tmp")
	if err := os.MkdirAll(emptyStage, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := CleanStaleLocalCopyStages(modulesDir); err != nil {
		t.Fatal(err)
	}
	gotUser, err := os.ReadFile(filepath.Join(userDir, "mine"))
	if err != nil || string(gotUser) != "mine" {
		t.Fatalf("user .apm-copy-123.tmp/mine = %q err=%v, want mine", gotUser, err)
	}
	if _, err := os.Stat(filepath.Join(wrongMarker, "keep.txt")); err != nil {
		t.Fatalf("wrong-marker dir must survive: %v", err)
	}
	if linkMarker != "" {
		if _, err := os.Stat(filepath.Join(linkMarker, "keep.txt")); err != nil {
			t.Fatalf("symlink-marker dir must survive: %v", err)
		}
	}
	if _, err := os.Stat(ownedStage); !os.IsNotExist(err) {
		t.Fatalf("owned stale stage must be removed, err=%v", err)
	}
	if _, err := os.Stat(emptyStage); !os.IsNotExist(err) {
		t.Fatalf("empty stale stage must be removed, err=%v", err)
	}
}

func TestMaterializeLocalCopy_SourceContainingStageOwnerFileAndDir(t *testing.T) {
	run := func(t *testing.T, prepare func(depSrc string)) {
		t.Helper()
		srcRoot := t.TempDir()
		depSrc := makeLocalDepTree(t, srcRoot, "dep", 2)
		prepare(depSrc)
		oracleTree := oracleWalkDir(t, depSrc)

		proj := t.TempDir()
		origDir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(proj); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origDir) }()

		modulesDir := filepath.Join(proj, "apm_modules")
		loader := &RealPackageLoader{ModulesDir: modulesDir}
		ref := &manifest.DependencyReference{
			Source:            "local",
			RepoURL:           "_local/dep",
			IsLocal:           true,
			LocalSourcePath:   depSrc,
			LocalDeclaredPath: depSrc,
		}
		if _, err := loader.materializeLocalCopy(ref); err != nil {
			t.Fatalf("materializeLocalCopy: %v", err)
		}
		gotTree := oracleWalkDir(t, filepath.Join(modulesDir, "_local", "dep"))
		if !reflect.DeepEqual(gotTree, oracleTree) {
			t.Fatalf("copied tree mismatch: got %v, want %v", gotTree, oracleTree)
		}
	}

	t.Run("root file and nested file", func(t *testing.T) {
		run(t, func(depSrc string) {
			if err := os.WriteFile(filepath.Join(depSrc, localCopyStageOwnerFile), []byte("user-owner\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(depSrc, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(depSrc, "sub", localCopyStageOwnerFile), []byte("nested-owner\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("root directory", func(t *testing.T) {
		run(t, func(depSrc string) {
			ownerDir := filepath.Join(depSrc, localCopyStageOwnerFile)
			if err := os.MkdirAll(ownerDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ownerDir, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("normal source leaves no marker", func(t *testing.T) {
		run(t, func(string) {})
	})

	t.Run("uppercase root file preserves name and content", func(t *testing.T) {
		run(t, func(depSrc string) {
			if err := os.WriteFile(filepath.Join(depSrc, ".APM-STAGE-OWNER"), []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("uppercase root directory preserves name and content", func(t *testing.T) {
		run(t, func(depSrc string) {
			ownerDir := filepath.Join(depSrc, ".APM-STAGE-OWNER")
			if err := os.MkdirAll(ownerDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ownerDir, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("mixed case root files on case-sensitive fs", func(t *testing.T) {
		srcRoot := t.TempDir()
		depSrc := makeLocalDepTree(t, srcRoot, "dep", 1)
		if err := os.WriteFile(filepath.Join(depSrc, localCopyStageOwnerFile), []byte("lower\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(depSrc, ".APM-STAGE-OWNER"), []byte("upper\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		srcEntries, err := os.ReadDir(depSrc)
		if err != nil {
			t.Fatal(err)
		}
		caseMatches := 0
		for _, e := range srcEntries {
			if strings.EqualFold(e.Name(), localCopyStageOwnerFile) {
				caseMatches++
			}
		}
		if caseMatches < 2 {
			t.Skip("filesystem is case-insensitive")
		}
		oracleTree := oracleWalkDir(t, depSrc)
		proj := t.TempDir()
		origDir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(proj); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origDir) }()
		modulesDir := filepath.Join(proj, "apm_modules")
		loader := &RealPackageLoader{ModulesDir: modulesDir}
		ref := &manifest.DependencyReference{
			Source:            "local",
			RepoURL:           "_local/dep",
			IsLocal:           true,
			LocalSourcePath:   depSrc,
			LocalDeclaredPath: depSrc,
		}
		if _, err := loader.materializeLocalCopy(ref); err != nil {
			t.Fatalf("materializeLocalCopy: %v", err)
		}
		gotTree := oracleWalkDir(t, filepath.Join(modulesDir, "_local", "dep"))
		if !reflect.DeepEqual(gotTree, oracleTree) {
			t.Fatalf("copied tree mismatch: got %v, want %v", gotTree, oracleTree)
		}
	})
}
