package pluginmanifest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/marketplace/build"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/rootfs"
	"github.com/apm-go/apm/internal/ux"
)

// PluginEcosystemPaths mirrors core/plugin_manifest.py's
// PLUGIN_ECOSYSTEM_PATHS: the output path (relative to the project root)
// for each supported ecosystem's plugin.json.
var PluginEcosystemPaths = map[string]string{
	"claude":  ".claude-plugin/plugin.json",
	"copilot": ".github/plugin/plugin.json",
}

// Outcome is the decision Write made for one ecosystem's plugin.json: the
// Oracle's PluginManifestWriteResult.action (core/plugin_manifest.py:401-483).
type Outcome int

const (
	Skipped Outcome = iota
	DryRun
	Written
)

func Blocked(batch *rootfs.Batch, targets []string) ([]string, error) {
	var blocked []string
	for _, ecosystem := range selected(targets) {
		relPath := PluginEcosystemPaths[ecosystem]
		if _, err := build.EnsureWithinRoot(batch.Root().Dir(), relPath); err != nil {
			return nil, err
		}
		if err := batch.Root().CheckWritable(relPath); err != nil {
			blocked = append(blocked, fmt.Sprintf("%s: %v", filepath.FromSlash(relPath), err))
		}
	}
	return blocked, nil
}

func write(w io.Writer, batch *rootfs.Batch, ecosystem string, m *bundle.PluginManifest, force, dryRun bool) (absPath string, outcome Outcome, say []func(), err error) {
	relPath, ok := PluginEcosystemPaths[ecosystem]
	if !ok {
		return "", Skipped, []func(){func() { ux.Warn(w, "unknown plugin ecosystem %q; skipping plugin.json generation.", ecosystem) }}, nil
	}
	rw := batch.Root()
	if _, err := build.EnsureWithinRoot(rw.Dir(), relPath); err != nil {
		return "", Skipped, nil, err
	}
	resolvedRoot, err := build.EnsureWithinRoot(rw.Dir(), ".")
	if err != nil {
		return "", Skipped, nil, err
	}
	absPath = filepath.Join(resolvedRoot, filepath.FromSlash(relPath))
	later := func(print func(io.Writer, string, ...any), format string) {
		say = append(say, func() { print(w, format, absPath) })
	}

	_, statErr := rw.Stat(relPath)
	exists := statErr == nil
	if exists && !force {
		later(ux.Warn, "%s already exists; skipping plugin.json generation. Re-run with --force to overwrite it.")
		return absPath, Skipped, say, nil
	}

	if dryRun {
		if exists {
			later(ux.Info, "Would overwrite plugin manifest at %s with generated manifest from apm.yml (--force).")
		} else {
			later(ux.Info, "Would write plugin manifest to %s")
		}
		return absPath, DryRun, say, nil
	}

	if exists {
		later(ux.Warn, "Overwriting %s with generated manifest from apm.yml (--force).")
	}
	if strings.HasPrefix(relPath, ".github/") {
		later(ux.Info, "Writing generated plugin manifest under .github/: %s")
	}

	var check func([]byte, bool) error
	appeared := &bundle.OccupiedError{Places: []bundle.Occupied{{Path: filepath.FromSlash(relPath), Reason: bundle.ReasonAppeared}}}
	if !force {
		check = func(_ []byte, exists bool) error {
			if exists {
				return appeared
			}
			return nil
		}
	}
	data := append(bundle.MarshalIndent(m.ToJSONValue()), '\n')
	if err := batch.ReplaceFile(relPath, data, check); errors.Is(err, fs.ErrExist) {
		return "", Skipped, nil, appeared
	} else if err != nil {
		return "", Skipped, nil, err
	}
	later(ux.Check, "Generated plugin manifest: %s")
	return absPath, Written, say, nil
}
