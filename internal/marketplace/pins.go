package marketplace

import (
	"encoding/json"
	"fmt"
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

// pinKey builds the flat-dict key for a (marketplace, plugin, version)
// triple, mirroring version_pins.py's _pin_key (:53-64): "<mkt>/<plugin>"
// lowercased, with "/<version>" appended (and the whole key re-lowercased)
// only when version is non-empty -- an empty version omits the third segment
// entirely rather than leaving a trailing "/".
func pinKey(mktName, pluginName, version string) string {
	key := mktName + "/" + pluginName
	if version != "" {
		key = key + "/" + version
	}
	return strings.ToLower(key)
}

// loadRefPins reads the flat pin dict from disk. Fail-open (version_pins.py's
// load_ref_pins, :72-106): a missing file, an unreadable file, JSON that
// doesn't parse, or JSON that parses to something other than a flat
// string-to-string object all degrade to an empty map, never an error.
func loadRefPins() map[string]string {
	p, err := pinsPath()
	if err != nil {
		return map[string]string{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return map[string]string{}
	}
	var pins map[string]string
	if err := json.Unmarshal(data, &pins); err != nil {
		return map[string]string{}
	}
	if pins == nil {
		return map[string]string{}
	}
	return pins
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

func checkAndRecordRefPin(pinnedAs, mktName, pluginName, version, ref string) string {
	pins := loadRefPins()
	key := pinKey(pinnedAs, pluginName, version)
	var warning string
	if previous, existed := pins[key]; existed && previous != ref {
		warning = fmt.Sprintf(
			"Plugin %s@%s ref changed: was %q, now %q. This may indicate a ref swap attack.",
			pluginName, mktName, previous, ref,
		)
	}
	pins[key] = ref
	saveRefPins(pins)
	return warning
}
