package localbundle

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/pack/bundle"
)

func primitiveDest(target, root, slug, rel string) (dest bundleDest, refusal string, ok bool) {
	p, ok := deploy.BundlePrimitiveOf(target, rel)
	if !ok {
		return dest, "", false
	}
	if p.Rel == "" {
		kind, _, _ := strings.Cut(rel, "/")
		return dest, fmt.Sprintf("target %q takes no %s; skipped bundle file %s", target, kind, rel), true
	}
	return bundleDest{root: root, rel: strings.TrimPrefix(p.Rel, root+"/"), primitive: &p, pkg: slug}, "", true
}

func (d *bundleDest) renderPrimitive(data []byte) ([]byte, error) {
	rendered, notes, err := d.primitive.Render(data, d.pkg)
	d.notes = notes
	return rendered, err
}

type EarlierFile struct {
	Path, Hash, Place string
	target, rel       string
}

func EarlierFiles(bundleDir string, meta *bundle.PackMetadata, targets []string) []EarlierFile {
	var files []EarlierFile
	for _, rel := range bundleDeployFileRels(bundleDir, meta) {
		for _, target := range targets {
			root := targetRoutingTable[target].RootDir
			dest, _, ok := primitiveDest(target, root, "", rel)
			if !ok || !safeBundleRelPath(rel) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(bundleDir, filepath.FromSlash(rel)))
			if err != nil {
				continue
			}
			f := EarlierFile{Path: path.Join(root, rel), Hash: lockfile.HashBytes(lockfile.CanonicalDeployedBytes(data)), target: target, rel: rel}
			if dest.rel != "" {
				f.Place = path.Join(dest.root, dest.rel)
			}
			files = append(files, f)
		}
	}
	return files
}

func (r *IntegrateResult) RetiredPrimitiveFiles(earlier []EarlierFile, recorded []string) []string {
	var files []string
	for _, f := range recorded {
		if _, now := r.Hashes[f]; now {
			continue
		}
		moved := false
		for _, e := range earlier {
			if e.Path != f {
				continue
			}
			if e.Place != "" && !r.hasInstalledSource(e.target, e.rel) {
				moved = false
				break
			}
			moved = true
		}
		if moved {
			files = append(files, f)
		}
	}
	return files
}
