package projector

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type TargetState int

const (
	Absent TargetState = iota
	LinkToSource
	ForeignLink
	RealDir
	RealFile
)

func (s TargetState) String() string {
	switch s {
	case Absent:
		return "absent"
	case LinkToSource:
		return "a link to the skill's source"
	case ForeignLink:
		return "a link to somewhere else"
	case RealDir:
		return "a real directory"
	case RealFile:
		return "a real file"
	}
	return fmt.Sprintf("TargetState(%d)", int(s))
}

type ReplacePolicy interface {
	replacePolicy()
	String() string
}

type NoClobber struct{}

type Recorded struct {
	Mode       Mode
	SourceHash Digest
	SourcePath string
}

type UserConfirmed struct{}

func (NoClobber) replacePolicy()     {}
func (Recorded) replacePolicy()      {}
func (UserConfirmed) replacePolicy() {}

func (NoClobber) String() string     { return "no-clobber" }
func (r Recorded) String() string    { return "recorded " + string(r.Mode) + " projection" }
func (UserConfirmed) String() string { return "user-confirmed replace" }

type Observation struct {
	Path       string
	State      TargetState
	LinkTarget string
}

func Inspect(dst, source string) (Observation, error) {
	o := Observation{Path: dst}
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		o.State = Absent
		return o, nil
	case err != nil:
		return o, fmt.Errorf("inspect %s: %w", dst, err)
	case info.Mode()&fs.ModeSymlink != 0:
		o.LinkTarget = linkTarget(dst)
		o.State = ForeignLink
		if o.LinkTarget != "" && samePath(o.LinkTarget, source) {
			if _, err := os.Stat(o.LinkTarget); err == nil {
				o.State = LinkToSource
			}
		}
	case info.IsDir():
		o.State = RealDir
	default:
		o.State = RealFile
	}
	return o, nil
}

func LinkMode(path string) (Mode, error) { return linkMode(path) }

func linkTarget(link string) string {
	t, err := os.Readlink(link)
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	return filepath.Clean(t)
}

type ConflictError struct {
	Observation
	Policy ReplacePolicy
	Reason string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s is %s; %s refuses to replace it: %s", e.Path, e.State, e.Policy, e.Reason)
}

type UnreadableError struct {
	Observation
	Policy ReplacePolicy
	Err    error
}

func (e *UnreadableError) Error() string {
	return fmt.Sprintf("%s is %s; %s cannot check its content against the ledger: %v", e.Path, e.State, e.Policy, e.Err)
}

func (e *UnreadableError) Unwrap() error { return e.Err }

type OverlapError struct {
	Source string
	Target string
}

func (e *OverlapError) Error() string {
	return fmt.Sprintf("skill source %s and target path %s overlap; neither may contain the other", e.Source, e.Target)
}

type clearance struct {
	Observation
	diskHash Digest
}

func Authorize(dst, source string, policy ReplacePolicy) (Observation, error) {
	c, err := authorize(dst, source, policy, Fence{})
	return c.Observation, err
}

func authorize(dst, source string, policy ReplacePolicy, f Fence) (clearance, error) {
	if policy == nil {
		return clearance{}, fmt.Errorf("no replace policy given for %s", dst)
	}
	if err := f.Check(dst); err != nil {
		return clearance{}, err
	}
	if err := checkOverlap(source, dst); err != nil {
		return clearance{}, err
	}
	o, err := Inspect(dst, source)
	if err != nil {
		return clearance{}, err
	}
	c := clearance{Observation: o}
	refuse := func(reason string) (clearance, error) {
		return c, &ConflictError{Observation: o, Policy: policy, Reason: reason}
	}
	if o.State == Absent || o.State == LinkToSource {
		return c, nil
	}
	switch p := policy.(type) {
	case UserConfirmed:
		return c, nil
	case NoClobber:
		return refuse("it was not made by apm-go")
	case Recorded:
		switch o.State {
		case ForeignLink:
			if !p.Mode.isLink() {
				return refuse("the ledger records a copy here, not a link")
			}
			if o.LinkTarget == "" || !samePath(o.LinkTarget, p.SourcePath) {
				return refuse("the link does not point at the recorded source " + p.SourcePath)
			}
			return c, nil
		case RealDir:
			if p.Mode != ModeCopy {
				return refuse("the ledger records a " + string(p.Mode) + " here, so the directory is the user's")
			}
			h, err := HashTree(dst)
			if err != nil {
				return c, &UnreadableError{Observation: o, Policy: policy, Err: err}
			}
			if h != p.SourceHash {
				return refuse("its content changed since apm-go copied it")
			}
			c.diskHash = h
			return c, nil
		default:
			return refuse("a skill is a directory, so a file there is the user's")
		}
	}
	return refuse(fmt.Sprintf("unknown replace policy %T", policy))
}

func checkOverlap(source, dst string) error {
	t, err := Locate(dst)
	if err != nil {
		return err
	}
	srcReal, err := Resolve(source)
	if err != nil {
		return err
	}
	pairs := [][2]string{
		{filepath.Clean(source), filepath.Clean(dst)},
		{srcReal, t.At()},
	}
	c := places{}
	for _, p := range pairs {
		if c.within(p[0], p[1]) || c.within(p[1], p[0]) {
			return &OverlapError{Source: source, Target: dst}
		}
	}
	return nil
}
