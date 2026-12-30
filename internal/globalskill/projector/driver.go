package projector

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	StagePrefix   = ".apm-stage-"
	StageMarker   = ".apm-go-stage"
	StageContents = "apm-go projector staging directory\n"
)

type Driver struct {
	registry   TargetRegistry
	canSymlink bool
	symlink    func(target, link string) error
	junction   func(target, link string) error
	rename     func(from, to string) error
	remove     func(path string) error
	removeAll  func(path string) error
}

func NewDriver(r TargetRegistry, symlinkProbe func() bool) Driver {
	if symlinkProbe == nil {
		symlinkProbe = probeSymlink
	}
	return Driver{registry: r, canSymlink: symlinkProbe(), symlink: os.Symlink, junction: createJunction, rename: os.Rename, remove: os.Remove, removeAll: os.RemoveAll}
}

type Request struct {
	Target     TargetKey
	Name       string
	Source     string
	Policy     ReplacePolicy
	Fence      Fence
	BeforeSwap func(Result) error
}

type Result struct {
	Path       string
	Mode       Mode
	SourceHash Digest
	Changed    bool
	Fallback   error
	Leftover   string
}

func (d Driver) Project(req Request) (Result, error) {
	dst, profile, err := d.dest(req)
	if err != nil {
		return Result{}, err
	}
	res := Result{Path: dst}
	src, err := checkSource(req.Source)
	if err != nil {
		return res, err
	}
	c, err := authorize(dst, src, req.Policy, req.Fence)
	if err != nil {
		return res, err
	}
	if c.State == LinkToSource {
		if m, err := linkMode(dst); err == nil && slices.Contains(profile.AllowedModes, m) {
			res.Mode = m
			return res, nil
		}
	}
	if c.diskHash != "" && slices.Contains(profile.AllowedModes, ModeCopy) {
		h, err := HashTree(src)
		if err != nil {
			return res, fmt.Errorf("hash %s: %w", src, err)
		}
		if h == c.diskHash {
			res.Mode, res.SourceHash = ModeCopy, h
			return res, nil
		}
	}
	stage, made, err := d.stageDir(dst)
	if err != nil {
		return res, err
	}
	fresh := filepath.Join(stage, "new")
	b, err := d.build(profile.AllowedModes, src, fresh)
	if err != nil {
		return res, errors.Join(err, d.dropStage(stage))
	}
	res.Fallback = b.fallback
	if req.BeforeSwap != nil {
		if err := req.BeforeSwap(Result{Path: dst, Mode: b.mode, SourceHash: b.hash, Fallback: b.fallback}); err != nil {
			err = errors.Join(err, d.discard(fresh), d.dropStage(stage))
			for _, dir := range slices.Backward(made) {
				_ = os.Remove(dir)
			}
			return res, err
		}
	}
	old := filepath.Join(stage, "old")
	movedAside := c.State != Absent && !renameReplaces(c.State, b.mode)
	if movedAside {
		if err := d.rename(dst, old); err != nil {
			return res, errors.Join(fmt.Errorf("move %s aside: %w", dst, err), d.discard(fresh), d.dropStage(stage))
		}
	}
	if err := d.rename(fresh, dst); err != nil {
		err = fmt.Errorf("put the new %s in place at %s: %w", b.mode, dst, err)
		if movedAside {
			if rerr := d.rename(old, dst); rerr != nil {
				res.Leftover = stage
				return res, errors.Join(err, fmt.Errorf("restore %s from %s: %w", dst, old, rerr), d.discard(fresh))
			}
		}
		return res, errors.Join(err, d.discard(fresh), d.dropStage(stage))
	}
	res.Mode, res.SourceHash, res.Changed = b.mode, b.hash, true
	if d.discard(old) != nil || d.dropStage(stage) != nil {
		res.Leftover = stage
	}
	return res, nil
}

func (d Driver) Check(req Request) error {
	dst, _, err := d.dest(req)
	if err != nil {
		return err
	}
	src, err := checkSource(req.Source)
	if err != nil {
		return err
	}
	_, err = authorize(dst, src, req.Policy, req.Fence)
	return err
}

func (d Driver) Remove(req Request) (Result, error) {
	dst, _, err := d.dest(req)
	if err != nil {
		return Result{}, err
	}
	res := Result{Path: dst}
	if !filepath.IsAbs(req.Source) {
		return res, fmt.Errorf("skill source %q is not an absolute path", req.Source)
	}
	c, err := authorize(dst, filepath.Clean(req.Source), req.Policy, req.Fence)
	if err != nil {
		return res, err
	}
	if c.State == Absent {
		return res, nil
	}
	if req.BeforeSwap != nil {
		if err := req.BeforeSwap(res); err != nil {
			return res, err
		}
	}
	switch c.State {
	case LinkToSource, ForeignLink, RealFile:
		if err := d.remove(dst); err != nil {
			return res, err
		}
		res.Changed = true
		return res, nil
	}
	stage, _, err := d.stageDir(dst)
	if err != nil {
		return res, err
	}
	old := filepath.Join(stage, "old")
	if err := d.rename(dst, old); err != nil {
		return res, errors.Join(fmt.Errorf("move %s aside: %w", dst, err), d.dropStage(stage))
	}
	res.Changed = true
	if d.discard(old) != nil || d.dropStage(stage) != nil {
		res.Leftover = stage
	}
	return res, nil
}

type built struct {
	mode     Mode
	hash     Digest
	fallback error
}

func (d Driver) build(allowed []Mode, src, fresh string) (built, error) {
	var tried []error
	for _, m := range allowed {
		var err error
		var h Digest
		switch m {
		case ModeSymlink:
			if !d.canSymlink {
				tried = append(tried, fmt.Errorf("symlink: this account cannot make symbolic links"))
				continue
			}
			err = d.symlink(src, fresh)
		case ModeJunction:
			err = d.junction(src, fresh)
		case ModeCopy:
			h, err = stageCopy(src, fresh)
		default:
			err = fmt.Errorf("unknown mode")
		}
		if err == nil {
			return built{mode: m, hash: h, fallback: errors.Join(tried...)}, nil
		}
		tried = append(tried, fmt.Errorf("%s: %w", m, err))
		if derr := d.discard(fresh); derr != nil {
			return built{}, errors.Join(append(tried, derr)...)
		}
	}
	return built{}, fmt.Errorf("no allowed projection mode worked: %w", errors.Join(tried...))
}

func (d Driver) dest(req Request) (string, TargetProfile, error) {
	profile, err := d.registry.Profile(req.Target)
	if err != nil {
		return "", TargetProfile{}, err
	}
	if req.Name == "" || req.Name == "." || req.Name == ".." || strings.ContainsAny(req.Name, `/\:`) || filepath.Base(req.Name) != req.Name {
		return "", TargetProfile{}, fmt.Errorf("skill name %q is not a single directory name", req.Name)
	}
	dir, err := d.registry.skillsDir(profile)
	if err != nil {
		return "", TargetProfile{}, err
	}
	if _, err := Resolve(dir); err != nil {
		return "", TargetProfile{}, &SkillsDirError{Target: profile.Key, Dir: dir, Reason: "cannot be resolved: " + err.Error()}
	}
	return filepath.Join(dir, req.Name), profile, nil
}

func (d Driver) stageDir(dst string) (stage string, made []string, err error) {
	dir := filepath.Dir(dst)
	for p := dir; p != filepath.Dir(p); p = filepath.Dir(p) {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		made = append([]string{p}, made...)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", made, fmt.Errorf("create %s: %w", dir, err)
	}
	stage, err = os.MkdirTemp(dir, StagePrefix)
	if err != nil {
		return "", made, fmt.Errorf("create a staging directory in %s: %w", dir, err)
	}
	if err := writeStageMarker(stage); err != nil {
		return "", made, errors.Join(err, os.Remove(stage))
	}
	return stage, made, nil
}

func writeStageMarker(stage string) error {
	if err := os.WriteFile(filepath.Join(stage, StageMarker), []byte(StageContents), 0o644); err != nil {
		return fmt.Errorf("mark the staging directory %s: %w", stage, err)
	}
	return nil
}

func (d Driver) dropStage(stage string) error {
	if err := d.remove(filepath.Join(stage, StageMarker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := d.remove(stage); err != nil {
		return errors.Join(err, writeStageMarker(stage))
	}
	return nil
}

func checkSource(source string) (string, error) {
	if !filepath.IsAbs(source) {
		return "", fmt.Errorf("skill source %q is not an absolute path", source)
	}
	src := filepath.Clean(source)
	info, err := os.Stat(src)
	if err != nil {
		return "", fmt.Errorf("skill source %s: %w", source, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("skill source %s is not a directory", source)
	}
	return src, nil
}
