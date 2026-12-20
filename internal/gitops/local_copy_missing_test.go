package gitops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMaterializeLocalCopy_MissingSourceIsTheOracleReason(t *testing.T) {
	root := localCopyRoot(t)

	r := &RealPackageLoader{ModulesDir: "apm_modules"}
	_, err := r.LoadPackage(localRef("./gone", filepath.Join(root, "proj", "gone")), "")
	if err == nil || err.Error() != "Local package path does not exist: ./gone" {
		t.Fatalf("error %v, want %q", err, "Local package path does not exist: ./gone")
	}
	if _, statErr := os.Lstat(filepath.Join(root, "proj", "apm_modules")); !os.IsNotExist(statErr) {
		t.Errorf("apm_modules after a missing source: %v, want none", statErr)
	}
}

func TestMaterializeLocalCopy_StatErrorThatIsNotMissingKeepsItsText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a path through a regular file as not found")
	}
	root := localCopyRoot(t)
	if err := os.WriteFile(filepath.Join(root, "proj", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(root, "proj", "file", "pkg")
	r := &RealPackageLoader{ModulesDir: "apm_modules"}
	_, err := r.LoadPackage(localRef("./file/pkg", src), "")
	if err == nil || !strings.HasPrefix(err.Error(), "local dependency source "+src+": ") || strings.Contains(err.Error(), "does not exist") {
		t.Errorf("error %v, want the stat error of %s", err, src)
	}
}
