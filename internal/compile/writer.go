package compile

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

const (
	rootFileMode = 0o644
	oldFileMode  = 0o600
)

var atomicWrite = defaultAtomicWrite

func defaultAtomicWrite(path, content string) error {
	tmp, err := createRootFileTemp(filepath.Dir(path))
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(content)
	if old, statErr := os.Lstat(path); err == nil && statErr == nil && old.Mode().IsRegular() {
		keepOwner(tmp, old)
		if old.Mode().Perm() != oldFileMode {
			err = tmp.Chmod(old.Mode().Perm())
		}
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func createRootFileTemp(dir string) (*os.File, error) {
	for range 1000 {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".agents-md-"+hex.EncodeToString(random[:])+".tmp")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, rootFileMode)
		if !os.IsExist(err) {
			return f, err
		}
	}
	return nil, fmt.Errorf("could not find an unused temp name in %s", dir)
}

func openToOthers(path string) {
	old, err := os.Lstat(path)
	if err != nil || !old.Mode().IsRegular() || old.Mode().Perm() != oldFileMode {
		return
	}
	tmp, err := createRootFileTemp(filepath.Dir(path))
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	fresh, err := tmp.Stat()
	tmp.Close()
	if err == nil && fresh.Mode().Perm() != oldFileMode {
		_ = os.Chmod(path, fresh.Mode().Perm())
	}
}

func WriteAGENTSMD(projectDir, content string) (wrote bool, kept *KeptFile, err error) {
	existing, exists, kept := readRootFile(projectDir, agentsMDName)
	if kept != nil {
		return false, kept, nil
	}
	if exists {
		if string(existing) == content {
			openToOthers(filepath.Join(projectDir, agentsMDName))
			return false, nil, nil
		}
		if !hasGeneratedMarker(existing) {
			return false, &KeptFile{Name: agentsMDName, Reason: KeptNoMarker}, nil
		}
	}
	if err := atomicWrite(filepath.Join(projectDir, agentsMDName), content); err != nil {
		return false, nil, err
	}
	return true, nil, nil
}
