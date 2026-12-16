package projector

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/apm-go/apm/internal/archive"
)

type place struct {
	info fs.FileInfo
	rest string
}

type places map[string]place

func (c places) of(p string) (place, bool) {
	p = filepath.Clean(p)
	if pl, ok := c[p]; ok {
		return pl, pl.info != nil
	}
	var pl place
	if info, err := os.Lstat(p); err == nil {
		pl = place{info: info}
	} else if parent := filepath.Dir(p); parent != p {
		if up, ok := c.of(parent); ok {
			pl = place{info: up.info, rest: filepath.Join(up.rest, filepath.Base(p))}
		}
	}
	c[p] = pl
	return pl, pl.info != nil
}

func (c places) same(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	pa, ok := c.of(a)
	if !ok {
		return false
	}
	pb, ok := c.of(b)
	return ok && samePath(pa.rest, pb.rest) && os.SameFile(pa.info, pb.info)
}

func (c places) within(dir, p string) bool {
	if archive.Within(dir, p) {
		return true
	}
	for x := filepath.Clean(p); ; x = filepath.Dir(x) {
		if c.same(x, dir) {
			return true
		}
		if filepath.Dir(x) == x {
			return false
		}
	}
}

func Inside(dir, p string) bool {
	return places{}.within(dir, p)
}
