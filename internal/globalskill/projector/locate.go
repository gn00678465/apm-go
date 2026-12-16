package projector

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/apm-go/apm/internal/archive"
)

const maxLinks = 40

type Trail struct {
	Path  string
	Steps []string
}

func (t Trail) At() string { return t.Steps[len(t.Steps)-1] }

type walker struct {
	links int
}

func Locate(p string) (Trail, error) {
	w := walker{}
	steps, _, err := w.walk(p, false)
	if err != nil {
		return Trail{Path: p}, err
	}
	return Trail{Path: p, Steps: steps}, nil
}

func Resolve(p string) (string, error) {
	w := walker{}
	_, real, err := w.walk(p, true)
	return real, err
}

func SameLocation(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	ta, err := Locate(a)
	if err != nil {
		return false
	}
	tb, err := Locate(b)
	if err != nil {
		return false
	}
	return places{}.same(ta.At(), tb.At())
}

func (w *walker) walk(p string, followLast bool) ([]string, string, error) {
	p, err := plainVolume(filepath.Clean(p))
	if err != nil {
		return nil, "", err
	}
	if !filepath.IsAbs(p) {
		return nil, "", fmt.Errorf("path %q is not absolute", p)
	}
	p = filepath.Clean(p)
	vol := filepath.VolumeName(p)
	rest := strings.TrimPrefix(p[len(vol):], string(filepath.Separator))
	cur := vol + string(filepath.Separator)
	if r, err := canonical(cur); err == nil {
		cur = r
	}
	var segs []string
	if rest != "" {
		segs = strings.Split(rest, string(filepath.Separator))
	}
	var steps []string
	missing := false
	for i, seg := range segs {
		last := i == len(segs)-1
		if seg == ".." {
			cur = filepath.Dir(cur)
			steps = append(steps, cur)
			continue
		}
		next := filepath.Join(cur, seg)
		if missing {
			cur = next
			steps = append(steps, cur)
			continue
		}
		info, err := os.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			missing = true
			cur = next
			steps = append(steps, cur)
			continue
		case err != nil:
			return nil, "", fmt.Errorf("resolve %s: %w", p, err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if info.IsDir() {
				if r, err := canonical(next); err == nil {
					next = r
				}
			}
			cur = next
			steps = append(steps, cur)
			continue
		}
		steps = append(steps, next)
		if last && !followLast {
			cur = next
			continue
		}
		w.links++
		if w.links > maxLinks {
			return nil, "", fmt.Errorf("resolve %s: too many links on the way to %s", p, next)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return nil, "", fmt.Errorf("resolve %s: read the link %s: %w", p, next, err)
		}
		if target, err = plainVolume(target); err != nil {
			return nil, "", fmt.Errorf("resolve %s: the link %s: %w", p, next, err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cur, target)
		}
		sub, real, err := w.walk(target, true)
		if err != nil {
			return nil, "", err
		}
		steps = append(steps, sub...)
		cur = real
		if _, err := os.Lstat(cur); errors.Is(err, fs.ErrNotExist) {
			missing = true
		}
	}
	if len(steps) == 0 {
		steps = append(steps, cur)
	}
	if !missing {
		if r, err := archive.RealPath(cur); err == nil && !samePath(r, cur) && followLast {
			steps = append(steps, r)
			cur = r
		}
	}
	return steps, cur, nil
}

func canonical(dir string) (string, error) {
	return filepath.EvalSymlinks(dir)
}

type Fence struct {
	Store   string
	Entries []string
	Own     []string
	Sources []string
}

func (f Fence) empty() bool {
	return f.Store == "" && len(f.Entries) == 0 && len(f.Own) == 0 && len(f.Sources) == 0
}

type ReservedError struct {
	Target   string
	Through  string
	Reserved string
	Reason   string
}

func (e *ReservedError) Error() string {
	if e.Through != "" && !samePath(e.Through, e.Target) {
		return fmt.Sprintf("target path %s reaches %s, which %s %s; apm-go writes nothing there", e.Target, e.Through, e.Reason, e.Reserved)
	}
	return fmt.Sprintf("target path %s %s %s; apm-go writes nothing there", e.Target, e.Reason, e.Reserved)
}

type zone struct {
	at     []string
	name   string
	reason string
	store  bool
	own    bool
}

func (f Fence) zones() ([]zone, error) {
	var out []zone
	if f.Store != "" {
		real, err := Resolve(f.Store)
		if err != nil {
			return nil, fmt.Errorf("the skill store %s: %w", f.Store, err)
		}
		out = append(out, zone{at: []string{filepath.Clean(f.Store), real}, name: f.Store, reason: "the skill store", store: true})
	}
	for _, s := range f.Sources {
		at := []string{filepath.Clean(s)}
		if real, err := Resolve(s); err == nil {
			at = append(at, real)
		}
		out = append(out, zone{at: at, name: s, reason: "the local-link source"})
	}
	entry := func(e string, own bool) {
		at := []string{filepath.Clean(e)}
		if t, err := Locate(e); err == nil {
			at = append(at, t.At())
		}
		out = append(out, zone{at: at, name: e, reason: "the apm-go entry", own: own})
	}
	for _, e := range f.Own {
		entry(e, true)
	}
	for _, e := range f.Entries {
		entry(e, false)
	}
	return out, nil
}

func (f Fence) Check(dst string) error {
	if f.empty() {
		return nil
	}
	t, err := Locate(dst)
	if err != nil {
		return err
	}
	zones, err := f.zones()
	if err != nil {
		return err
	}
	raw := filepath.Clean(dst)
	finals := []string{raw, t.At()}
	steps := append([]string{raw}, t.Steps...)
	isFinal := func(s string) bool { return samePath(s, raw) || samePath(s, t.At()) }
	c := places{}
	for _, z := range zones {
		for _, at := range z.at {
			for _, s := range finals {
				if c.within(s, at) && !c.same(s, at) {
					return &ReservedError{Target: dst, Through: s, Reserved: z.name, Reason: "holds " + z.reason}
				}
			}
			for _, s := range steps {
				if !c.within(at, s) {
					continue
				}
				if z.own && isFinal(s) && c.same(s, at) {
					continue
				}
				if c.same(s, at) && !z.store {
					return &ReservedError{Target: dst, Through: s, Reserved: z.name, Reason: "is " + z.reason}
				}
				return &ReservedError{Target: dst, Through: s, Reserved: z.name, Reason: "lies in " + z.reason}
			}
		}
	}
	return nil
}
