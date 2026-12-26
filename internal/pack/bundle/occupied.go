package bundle

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/rootfs"
	"github.com/apm-go/apm/internal/yamlcore"
)

const lockName = "apm.lock.yaml"

const (
	ReasonAppeared = "it was not there when pack looked, and appeared while pack was running"
	ReasonChanged  = "it changed while pack was running"
)

type Occupied struct {
	Path    string
	Reason  string
	Entries []string
}

type OccupiedError struct {
	Places []Occupied
	DryRun bool
}

func (e *OccupiedError) Error() string {
	text := "pack wrote nothing, because it would replace content it did not write:"
	if e.DryRun {
		text = "a pack that writes would stop here and write nothing, because it would replace content it did not write:"
	}
	for _, o := range e.Places {
		text += fmt.Sprintf("\n  %s: %s", o.Path, o.Reason)
		for _, entry := range o.Entries {
			text += "\n    - " + entry
		}
	}
	return text + "\nMove that content elsewhere, or add --force to replace it."
}

type judge func(rw *rootfs.RootWriter, rel string, info os.FileInfo) (reason string, entries []string, err error)

func (b *Bundle) Occupied() ([]Occupied, error) {
	rw, err := rootfs.OpenRootWriter(b.opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	defer rw.Close()
	outRel, err := rw.Rel(b.opts.OutputDir)
	if err != nil {
		return nil, err
	}
	outRel = filepath.ToSlash(outRel)

	var occupied []Occupied
	b.absent = map[string]bool{}
	check := func(rel string, judge judge) error {
		full := path.Join(outRel, rel)
		info, err := rw.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			b.absent[rel] = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", rw.Path(full), err)
		}
		reason, entries, err := judge(rw, full, info)
		if err != nil {
			return err
		}
		if reason != "" {
			sort.Strings(entries)
			occupied = append(occupied, Occupied{Path: filepath.FromSlash(full), Reason: reason, Entries: entries})
		}
		return nil
	}
	if err := check(b.rel, b.judgeDirectory); err != nil {
		return nil, err
	}
	if b.opts.Archive {
		if err := check(b.archiveRel(), b.judgeArchive); err != nil {
			return nil, err
		}
	}
	return occupied, nil
}

type content struct {
	files   map[string][]string
	foreign []string
	lock    []byte
	hasLock bool
}

func (c *content) add(name string, data []byte) {
	if name == lockName {
		c.lock, c.hasLock = data, true
		return
	}
	c.files[name] = contentHashes(data)
}

func contentHashes(data []byte) []string {
	var hashes []string
	for _, b := range [][]byte{data, lockfile.CanonicalDeployedBytes(data)} {
		sum := sha256.Sum256(b)
		hashes = append(hashes, hex.EncodeToString(sum[:]))
	}
	return hashes
}

func (c *content) recorded() (map[string]string, bool) {
	doc, err := yamlcore.SafeLoad(c.lock)
	if err != nil || len(doc.Content) == 0 {
		return nil, false
	}
	meta, _ := ParsePackMetadata(doc.Content[0])
	present := false
	for name, hash := range meta.BundleFiles {
		if !validOutputRel(name) || !sha256Hex.MatchString(hash) {
			return nil, false
		}
		if _, ok := c.files[name]; ok {
			present = true
		}
	}
	return meta.BundleFiles, present
}

var sha256Hex = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func (c *content) notIn(want map[string]string) []string {
	entries := append([]string{}, c.foreign...)
	for name, hashes := range c.files {
		hash, known := want[name]
		switch {
		case !known:
			entries = append(entries, name)
		case hash != hashes[0] && hash != hashes[1]:
			entries = append(entries, name+" (changed)")
		}
	}
	return entries
}

func isDesktopFile(name string) bool {
	return name == ".DS_Store" || strings.EqualFold(name, "Thumbs.db") || strings.EqualFold(name, "desktop.ini")
}

func (b *Bundle) judgeDirectory(rw *rootfs.RootWriter, dir string, info os.FileInfo) (string, []string, error) {
	if !info.IsDir() {
		return "it is not a directory pack wrote", nil, nil
	}
	found := content{files: map[string][]string{}}
	err := fs.WalkDir(rw.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		name := strings.TrimPrefix(p, dir+"/")
		switch {
		case err != nil:
			found.foreign = append(found.foreign, name+" (cannot be read)")
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
		case d.IsDir():
		case !d.Type().IsRegular():
			found.foreign = append(found.foreign, name+" (not a regular file)")
		case isDesktopFile(d.Name()):
		default:
			data, err := rw.ReadFile(p)
			if err != nil {
				found.foreign = append(found.foreign, name+" (cannot be read)")
				return nil
			}
			found.add(name, data)
		}
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("read %s: %w", rw.Path(dir), err)
	}

	if recorded, ok := found.recorded(); ok {
		if entries := found.notIn(recorded); len(entries) > 0 {
			return "it has files that pack did not write or that were changed since", entries, nil
		}
		return "", nil, nil
	}
	if len(found.files) == 0 && len(found.foreign) == 0 && !found.hasLock {
		return "", nil, nil
	}
	planned, err := b.planned()
	if err != nil {
		return "", nil, err
	}
	entries := found.notIn(planned)
	if found.hasLock {
		entries = append(entries, lockName)
	}
	if len(entries) == 0 && len(found.files) == len(planned) {
		return "", nil, nil
	}
	if len(entries) == 0 {
		for name := range found.files {
			entries = append(entries, name)
		}
	}
	return "it has no apm.lock.yaml that says pack wrote it, and it is not what this run writes", entries, nil
}

func (b *Bundle) planned() (map[string]string, error) {
	planned := map[string]string{}
	for name, src := range bundleSources(b.fileMap) {
		data, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", src, err)
		}
		planned[name] = contentHashes(data)[0]
	}
	generated, err := b.generated(io.Discard)
	if err != nil {
		return nil, err
	}
	for _, f := range generated {
		planned[f.rel] = contentHashes(f.data)[0]
	}
	return planned, nil
}

func (b *Bundle) judgeArchive(rw *rootfs.RootWriter, rel string, info os.FileInfo) (string, []string, error) {
	if !info.Mode().IsRegular() {
		return "it is not a file pack wrote", nil, nil
	}
	f, err := rw.FS().Open(rel)
	if err != nil {
		return "it cannot be read: " + err.Error(), nil, nil
	}
	defer f.Close()

	found := content{files: map[string][]string{}}
	read := readZipEntries
	if effectiveArchiveFormat(b.opts.ArchiveFormat) == "tar.gz" {
		read = readTarGzEntries
	}
	err = read(f, info.Size(), func(name string, r io.Reader) error {
		inner, inRoot := strings.CutPrefix(name, b.rel+"/")
		if !inRoot {
			found.foreign = append(found.foreign, name)
			return nil
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if _, twice := found.files[inner]; twice || inner == lockName && found.hasLock {
			found.foreign = append(found.foreign, inner)
		}
		found.add(inner, data)
		return nil
	})
	if err != nil {
		return "it is not an archive pack wrote: " + err.Error(), nil, nil
	}
	recorded, ok := found.recorded()
	if !ok {
		return "it has no " + b.rel + "/apm.lock.yaml that says pack wrote it", found.foreign, nil
	}
	if entries := found.notIn(recorded); len(entries) > 0 {
		return "it has files that pack did not write or that were changed since", entries, nil
	}
	return "", nil, nil
}

func readZipEntries(f fs.File, size int64, each func(name string, r io.Reader) error) error {
	at, ok := f.(io.ReaderAt)
	if !ok {
		return errors.ErrUnsupported
	}
	zr, err := zip.NewReader(at, size)
	if err != nil {
		return err
	}
	for _, e := range zr.File {
		if e.FileInfo().IsDir() {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		err = each(e.Name, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func readTarGzEntries(f fs.File, _ int64, each func(name string, r io.Reader) error) error {
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			_, err := io.Copy(io.Discard, gz)
			return err
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if err := each(hdr.Name, tr); err != nil {
			return err
		}
	}
}
