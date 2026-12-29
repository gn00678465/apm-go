// Package localbundle implements `apm-go install <local-bundle-path>`'s
// imperative, resolver-free deploy path for a bundle directory/.zip/.tar.gz
// produced by `apm-go pack` (research/pack-parity-findings.md §6; design.md
// "install <bundle-path> 消費回路"), mirroring Python's
// bundle/local_bundle.py + install/local_bundle_handler.py +
// install/services.py::integrate_local_bundle.
package localbundle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

type LockfileError struct {
	Op  string
	Err error
}

func (e *LockfileError) Error() string {
	return fmt.Sprintf("%s bundle apm.lock.yaml: %v", e.Op, e.Err)
}

func (e *LockfileError) Unwrap() error {
	return e.Err
}

// BundleInfo describes a detected local bundle, mirroring Python's
// bundle/local_bundle.py::LocalBundleInfo -- narrowed to the fields this
// package's consumers (verify.go/integrate.go, cmd/apm-go/install.go) actually
// use (design.md's "plugin_json"/"package_id" fields are Python-side
// logging/aliasing details this task does not port -- no --as ALIAS support
// exists in apm-go's install command).
type BundleInfo struct {
	// SourceDir is the bundle's root directory on disk -- for an archive,
	// this points inside the TempDir extraction directory.
	SourceDir string
	// HasLockfile reports whether the bundle carries an apm.lock.yaml that
	// parsed as a YAML mapping document at all (bundles produced by an
	// older APM version, or hand-assembled ones, may have none) --
	// mirrors Python's `bundle_info.lockfile is None` check.
	HasLockfile bool
	// HasPackMeta reports whether that apm.lock.yaml has a "pack:"
	// top-level section (see bundle.ParsePackMetadata). Always true for a
	// bundle produced by `apm-go pack`/`apm pack` whenever HasLockfile is
	// true.
	HasPackMeta bool
	PackMeta    bundle.PackMetadata
	// PackTargets is PackMeta.Target split on commas and trimmed, mirroring
	// _extract_pack_targets (bundle/local_bundle.py:113-125). Empty when
	// HasPackMeta is false or Target is empty.
	PackTargets []string
	// TempDir is the archive-extraction temp directory the caller must
	// remove once done (via Cleanup) -- empty for a directory bundle
	// (nothing to clean up).
	TempDir string
}

// Cleanup removes the archive-extraction temp directory, if any. Safe to
// call on a directory bundle (no-op) or more than once.
func (b *BundleInfo) Cleanup() {
	if b.TempDir != "" {
		os.RemoveAll(b.TempDir)
	}
}

func DetectLocalBundle(path string) (*BundleInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil
	}

	if fi.IsDir() {
		if !isRegularFile(filepath.Join(path, "plugin.json")) {
			return nil, nil
		}
		return buildBundleInfo(path, "")
	}

	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return detectArchiveBundle(path, extractZipArchive)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return detectArchiveBundle(path, extractTarGzArchive)
	default:
		return nil, nil
	}
}

func detectArchiveBundle(archivePath string, extract func(archivePath, dest string) error) (*BundleInfo, error) {
	tempDir, err := os.MkdirTemp("", "apm-go-local-bundle-*")
	if err != nil {
		return nil, fmt.Errorf("create bundle extraction temp dir: %w", err)
	}
	if err := extract(archivePath, tempDir); err != nil {
		os.RemoveAll(tempDir)
		return nil, fmt.Errorf("extract bundle archive %s: %w", archivePath, err)
	}

	root := findExtractedRoot(tempDir)
	if root == "" {
		os.RemoveAll(tempDir)
		return nil, nil
	}

	info, err := buildBundleInfo(root, tempDir)
	if err != nil {
		os.RemoveAll(tempDir)
		return nil, err
	}
	return info, nil
}

func extractZipArchive(archivePath, dest string) error {
	_, err := archive.SafeExtractZip(archivePath, dest, archive.Limits{KeepModes: true})
	return err
}

func extractTarGzArchive(archivePath, dest string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = archive.SafeExtract(f, dest, archive.Limits{KeepModes: true})
	return err
}

// findExtractedRoot locates the bundle root inside an extraction directory,
// mirroring _find_extracted_root (bundle/local_bundle.py:173-188): `apm
// pack`'s archive layout nests contents under a single top-level
// "<name>-<version>/" directory, so this checks extractDir itself first,
// then a single directory child, then (defensively) any child at all.
// Returns "" when no plugin.json is found anywhere shallow enough to
// qualify.
func findExtractedRoot(extractDir string) string {
	if isRegularFile(filepath.Join(extractDir, "plugin.json")) {
		return extractDir
	}
	entries, err := os.ReadDir(extractDir)
	if err != nil {
		return ""
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) == 1 && isRegularFile(filepath.Join(extractDir, dirs[0], "plugin.json")) {
		return filepath.Join(extractDir, dirs[0])
	}
	for _, d := range dirs {
		if isRegularFile(filepath.Join(extractDir, d, "plugin.json")) {
			return filepath.Join(extractDir, d)
		}
	}
	return ""
}

func buildBundleInfo(bundleDir, tempDir string) (*BundleInfo, error) {
	info := &BundleInfo{SourceDir: bundleDir, TempDir: tempDir}
	lockPath := filepath.Join(bundleDir, "apm.lock.yaml")

	fi, err := os.Lstat(lockPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return info, nil
		}
		return nil, &LockfileError{Op: "read", Err: err}
	}
	if isSymlinkOrReparsePoint(fi) {
		return nil, &LockfileError{Op: "read", Err: errors.New("symlink or reparse point rejected")}
	}
	if !fi.Mode().IsRegular() {
		return nil, &LockfileError{Op: "read", Err: errors.New("not a regular file")}
	}

	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, &LockfileError{Op: "read", Err: err}
	}
	doc, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, &LockfileError{Op: "parse", Err: err}
	}
	if len(doc.Content) == 0 {
		return nil, &LockfileError{Op: "parse", Err: errors.New("empty document")}
	}
	root := doc.Content[0]
	if root.Kind != yamllib.MappingNode {
		return nil, &LockfileError{Op: "parse", Err: errors.New("expected a YAML mapping")}
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "pack" && root.Content[i+1].Kind != yamllib.MappingNode {
			return nil, &LockfileError{Op: "parse", Err: errors.New("pack section must be a YAML mapping")}
		}
	}
	info.HasLockfile = true

	meta, ok := bundle.ParsePackMetadata(root)
	if !ok {
		return info, nil
	}
	info.HasPackMeta = true
	info.PackMeta = meta
	info.PackTargets = splitCommaTrim(meta.Target)
	return info, nil
}

func splitCommaTrim(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
