package marketplace

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
)

// pinsFileName is the ref-pin cache's filename inside the apm cache
// directory (~/.apm/cache/marketplace/version-pins.json).
const pinsFileName = "version-pins.json"

// pinsPath returns the full path to the version-pins file, honoring
// $APM_CONFIG_DIR the same way registry.go's RegistryPath does, so tests can
// isolate the pin cache from a developer's real home directory.
func pinsPath() (string, error) {
	dir := os.Getenv("APM_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home dir: %w", err)
		}
		dir = filepath.Join(home, ".apm")
	}
	return filepath.Join(dir, "cache", "marketplace", pinsFileName), nil
}

type RefPin struct {
	key, Ref string
}

func newRefPin(src *MarketplaceSource, plugin, version, ref string) *RefPin {
	if version != "" {
		plugin += "/" + version
	}
	return &RefPin{catalogIdentity(src) + "#" + strings.ToLower(plugin), ref}
}

func catalogIdentity(src *MarketplaceSource) string {
	switch src.Kind() {
	case KindLocal:
		return "local:" + resolvedPath(LocalFilesystemPath(src.URL)) + ":" + src.Path
	case KindURL:
		return "url:" + originKey(src.URL)
	}
	return originKey(src.URL) + ":" + src.Path
}

func resolvedPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolvedPath(parent), filepath.Base(path))
}

func (p *RefPin) changeWarning(plugin, mktName string) string {
	pins, _ := loadRefPins()
	previous, recorded := pins[p.key]
	if !recorded || previous == p.Ref {
		return ""
	}
	return fmt.Sprintf("Plugin %s@%s ref changed: was %q, now %q. This may indicate a ref swap attack.", plugin, mktName, previous, p.Ref)
}

func RecordRefPins(installed []*RefPin) error {
	pins, err := loadRefPins()
	if err != nil {
		return nil
	}
	before := maps.Clone(pins)
	for _, p := range installed {
		pins[p.key] = p.Ref
	}
	if maps.Equal(pins, before) {
		return nil
	}
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	saveRefPins(pins)
	return nil
}

func loadRefPins() (map[string]string, error) {
	p, err := pinsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var pins map[string]string
	if err := json.Unmarshal(data, &pins); err != nil || pins == nil {
		return map[string]string{}, nil
	}
	return pins, nil
}

// saveRefPins atomically overwrites the pin file with pins: write a temp
// file in the same directory, then rename over the destination (mirrors
// registry.go's SaveRegistry). Fail-open (version_pins.py's save_ref_pins,
// :109-124): any error along the way is silently swallowed rather than
// propagated -- this is an advisory cache, not a source of truth.
func saveRefPins(pins map[string]string) {
	p, err := pinsPath()
	if err != nil {
		return
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(pins, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, pinsFileName+".*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return
	}
	if err := renameWithRetry(tmpPath, p); err != nil {
		os.Remove(tmpPath)
	}
}
