package lockfile

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Violation is a content-integrity failure: a deployed file whose on-disk bytes
// no longer hash to the value recorded in the lockfile (req-sc-001 / req-lk-017).
type Violation struct {
	Path     string
	Expected string
	Observed string
}

// VerifyDeployedState re-hashes every deployed file recorded in the lockfile
// (each entry's deployed_file_hashes plus the self-entry local_deployed_file_hashes)
// against disk under root and returns ALL content-integrity violations
// (req-sc-001). Unlike VerifyDeployedHashes (which fails closed on the first
// mismatch for frozen install), this collects the full set for `apm audit`.
// A missing or unreadable file is reported as a violation with an empty observed.
// Violations come in lock.Dependencies order, then the self-entry, each by
// ascending path: frozen install reports the first one.
func VerifyDeployedState(lock *Lockfile, root string) []Violation {
	var viol []Violation
	check := func(hashes map[string]string) {
		for _, path := range slices.Sorted(maps.Keys(hashes)) {
			expected := hashes[path]
			if strings.HasSuffix(path, "/") {
				continue
			}
			full := filepath.Join(root, filepath.FromSlash(path))
			actual, err := HashDeployedFile(full)
			if err != nil {
				viol = append(viol, Violation{Path: path, Expected: expected, Observed: ""})
				continue
			}
			expAlgo, expHex, perr := ParseHashEnvelope(expected)
			_, actHex, _ := ParseHashEnvelope(actual)
			// Deployed-file hashes are computed as SHA-256; a non-sha256 expected
			// envelope cannot be validated and MUST fail closed (matches the strict
			// check in VerifyDeployedHashes), not fall through to a hex-only compare.
			if perr != nil || expAlgo != "sha256" || expHex != actHex {
				viol = append(viol, Violation{Path: path, Expected: expected, Observed: actual})
			}
		}
	}
	for i := range lock.Dependencies {
		check(lock.Dependencies[i].DeployedHashes)
	}
	check(lock.LocalDeployedHashes)
	return viol
}

func ConflictingDeployedHashes(lock *Lockfile) map[string]bool {
	if lock == nil {
		return nil
	}
	seen := map[string]string{}
	conflicts := map[string]bool{}
	record := func(hashes map[string]string) {
		for p, raw := range hashes {
			if strings.HasSuffix(p, "/") {
				continue
			}
			key := path.Clean(strings.ReplaceAll(p, "\\", "/"))
			digest := raw
			if algo, hexStr, err := ParseHashEnvelope(raw); err == nil {
				digest = algo + ":" + hexStr
			}
			if prev, ok := seen[key]; ok {
				if prev != digest {
					conflicts[key] = true
				}
			} else {
				seen[key] = digest
			}
		}
	}
	for i := range lock.Dependencies {
		record(lock.Dependencies[i].DeployedHashes)
	}
	record(lock.LocalDeployedHashes)
	return conflicts
}
