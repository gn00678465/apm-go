package compile

import (
	"bytes"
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

type PrivateFile struct {
	Name string
	Mode os.FileMode
	Err  error
}

var (
	atomicWrite   = defaultAtomicWrite
	chmod         = (*os.File).Chmod
	beforeReplace = func(path string) {}
)

func defaultAtomicWrite(path, content string, judged []byte, begin func() error) (*PrivateFile, error) {
	old, err := os.Lstat(path)
	replacing := err == nil && old.Mode().IsRegular()
	mode := os.FileMode(rootFileMode)
	if replacing {
		mode = oldFileMode
	}
	tmp, err := createRootFileTemp(filepath.Dir(path), mode)
	if err != nil {
		return nil, err
	}
	var private *PrivateFile
	_, err = tmp.WriteString(content)
	if err == nil && replacing {
		keepOwner(tmp, old)
		private = setFinalMode(tmp, path, old)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = begin()
	}
	if err == nil {
		err = replaceJudged(tmp.Name(), path, judged)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return nil, err
	}
	return private, nil
}

func replaceJudged(tmp, path string, judged []byte) error {
	beforeReplace(path)
	now, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		if err = os.Link(tmp, path); err == nil {
			return os.Remove(tmp)
		}
		if !os.IsExist(err) {
			return os.Rename(tmp, path)
		}
	case err != nil:
		return err
	case judged != nil && bytes.Equal(now, judged):
		return os.Rename(tmp, path)
	}
	return fmt.Errorf("%s changed while compile was running, so it is kept; run 'apm-go compile' again", filepath.Base(path))
}

func setFinalMode(f *os.File, path string, old os.FileInfo) *PrivateFile {
	mode := old.Mode().Perm()
	var err error
	if mode == oldFileMode {
		mode, err = newFileMode(filepath.Dir(path))
	}
	if err == nil && mode != oldFileMode {
		err = chmod(f, mode)
	}
	if err != nil {
		return &PrivateFile{filepath.Base(path), mode, err}
	}
	return nil
}

func newFileMode(dir string) (os.FileMode, error) {
	probe, err := createRootFileTemp(dir, rootFileMode)
	if err != nil {
		return rootFileMode, err
	}
	defer os.Remove(probe.Name())
	defer probe.Close()
	info, err := probe.Stat()
	if err != nil {
		return rootFileMode, err
	}
	return info.Mode().Perm(), nil
}

func createRootFileTemp(dir string, mode os.FileMode) (*os.File, error) {
	for range 1000 {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".agents-md-"+hex.EncodeToString(random[:])+".tmp")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
		if !os.IsExist(err) {
			return f, err
		}
	}
	return nil, fmt.Errorf("could not find an unused temp name in %s", dir)
}

func openToOthers(path string, begin func() error) (*PrivateFile, error) {
	old, err := os.Lstat(path)
	if err != nil || !old.Mode().IsRegular() || old.Mode().Perm() != oldFileMode {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return &PrivateFile{filepath.Base(path), rootFileMode, err}, nil
	}
	defer f.Close()
	if err := begin(); err != nil {
		return nil, err
	}
	return setFinalMode(f, path, old), nil
}

func WriteAGENTSMD(projectDir, content string, begin func() error) (wrote bool, kept *KeptFile, private *PrivateFile, err error) {
	path := filepath.Join(projectDir, agentsMDName)
	existing, exists, kept := readRootFile(projectDir, agentsMDName)
	if kept != nil {
		return false, kept, nil, nil
	}
	if exists {
		if string(existing) == content {
			private, err = openToOthers(path, begin)
			return false, nil, private, err
		}
		if !hasGeneratedMarker(existing) {
			return false, &KeptFile{Name: agentsMDName, Reason: KeptNoMarker}, nil, nil
		}
	}
	private, err = atomicWrite(path, content, existing, begin)
	return err == nil, nil, private, err
}
