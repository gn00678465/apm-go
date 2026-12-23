package compile

import (
	"errors"
	"os"
	"path/filepath"
)

// errSimulatedAtomicWriteFailure is returned by test doubles that swap
// atomicWrite to exercise WriteAGENTSMD's failure path (IO-03).
var errSimulatedAtomicWriteFailure = errors.New("compile: simulated atomic write failure")

// atomicWrite persists content to path via a temp-file-then-rename swap
// (design.md §6; oracle: compilation/output_writer.py). It is a package
// variable rather than a hardcoded call so tests can inject a failing stub
// to verify WriteAGENTSMD never corrupts a pre-existing AGENTS.md when the
// underlying write fails, without relying on OS-specific permission tricks.
var atomicWrite = defaultAtomicWrite

func defaultAtomicWrite(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agents-md-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()

	_, writeErr := tmp.WriteString(content)
	closeErr := tmp.Close()
	if writeErr != nil {
		os.Remove(tmpPath)
		return writeErr
	}
	if closeErr != nil {
		os.Remove(tmpPath)
		return closeErr
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

func WriteAGENTSMD(projectDir, content string) (wrote bool, kept *KeptFile, err error) {
	const name = "AGENTS.md"
	existing, exists, kept := readRootFile(projectDir, name)
	if kept != nil {
		return false, kept, nil
	}
	if exists {
		if string(existing) == content {
			return false, nil, nil
		}
		if !hasGeneratedMarker(existing) {
			return false, &KeptFile{Name: name, Reason: KeptNoMarker}, nil
		}
	}
	if err := atomicWrite(filepath.Join(projectDir, name), content); err != nil {
		return false, nil, err
	}
	return true, nil, nil
}
