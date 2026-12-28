package marketplace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// localManifestProbeOrder is mkt-003's fallback path order: tried in
// sequence relative to the source's local directory, and the first
// candidate that exists on disk is the one used.
var localManifestProbeOrder = []string{
	"marketplace.json",
	".github/plugin/marketplace.json",
	".claude-plugin/marketplace.json",
}

var errNoLocalManifest = errors.New("no marketplace manifest found")

var errNoLocalPath = fmt.Errorf("%w", errNoLocalManifest)

type readLocalFrom struct{}

func ReadLocalFrom(ctx context.Context, from func(path string) string) context.Context {
	return context.WithValue(ctx, readLocalFrom{}, from)
}

func localReadPath(ctx context.Context, path string) string {
	if from, ok := ctx.Value(readLocalFrom{}).(func(string) string); ok {
		return from(path)
	}
	return path
}

// mkt B5: when the resolved path itself names a file rather than a
// directory (e.g. a SOURCE that pointed straight at a marketplace.json),
// that file is read directly with no mkt-003 candidate probing underneath
// it -- mirroring the Python original's _fetch_local, which branches on
// repo_path.is_file() before ever consulting the probe order.
func fetchLocal(ctx context.Context, s *MarketplaceSource) (*MarketplaceManifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	root := LocalFilesystemPath(s.URL)
	info, statErr := os.Stat(localReadPath(ctx, root))
	if statErr == nil && !info.IsDir() {
		s.Path = ""
		return readLocalManifestFile(ctx, root)
	}

	candidates := localManifestCandidates(s.Path)
	for _, rel := range candidates {
		p := filepath.Join(root, filepath.FromSlash(rel))
		manifest, err := readLocalManifestFile(ctx, p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return manifest, err
	}
	missing := errNoLocalManifest
	if os.IsNotExist(statErr) {
		missing = errNoLocalPath
	}
	return nil, fmt.Errorf("%w under %q (tried %s)", missing, root, strings.Join(candidates, ", "))
}

// readLocalManifestFile reads and parses a single manifest file named
// directly by path (mkt B5's direct-file fetch mode).
func readLocalManifestFile(ctx context.Context, path string) (*MarketplaceManifest, error) {
	data, err := os.ReadFile(localReadPath(ctx, path))
	if err != nil {
		var at *os.PathError
		if errors.As(err, &at) {
			at.Path = path
		}
		return nil, fmt.Errorf("read local marketplace manifest %q: %w", path, err)
	}
	var manifest MarketplaceManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse local marketplace manifest %q: %w", path, err)
	}
	return &manifest, nil
}

// localManifestCandidates returns the manifest path(s) fetchLocal probes:
// mkt-003's fallback order when path is unset or still the parser's
// default (defaultManifestPath), otherwise just path itself -- an explicit,
// non-default path is used as-is, with no fallback probing.
func localManifestCandidates(path string) []string {
	if path != "" && path != defaultManifestPath {
		return []string{path}
	}
	return localManifestProbeOrder
}
