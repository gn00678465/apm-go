package marketplace

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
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
		dir := LocalFilesystemPath(src.URL)
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		return "local:" + dir + ":" + src.Path
	case KindURL:
		file, query, _ := strings.Cut(originKey(src.URL), "?")
		if query != "" {
			file += fmt.Sprintf("?sha256:%x", sha256.Sum256([]byte(query)))
		}
		return "url:" + file
	}
	return originKey(src.URL) + ":" + src.Path
}

func (p *RefPin) changeWarning(plugin, mktName string) string {
	pins, _ := loadRefPins()
	previous, recorded := pins[p.key]
	if !recorded || previous == p.Ref {
		return ""
	}
	return fmt.Sprintf("Plugin %s@%s ref changed: was %q, now %q. This may indicate a ref swap attack.", plugin, mktName, previous, p.Ref)
}

func RecordRefPins(installed []*RefPin) {
	pins, err := loadRefPins()
	if err != nil {
		return
	}
	before := maps.Clone(pins)
	for _, p := range installed {
		pins[p.key] = p.Ref
	}
	if !maps.Equal(pins, before) {
		saveRefPins(pins)
	}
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
