package projector

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
)

type TargetProfile struct {
	Key                TargetKey
	DisplayName        string
	SkillsDir          string
	DetectDirs         []string
	AdditionalScanDirs []string
	AllowedModes       []Mode
	OverrideSkillsDir  string
}

const sharedSkillsDir = ".agents/skills"

func builtinProfiles() []TargetProfile {
	return []TargetProfile{
		{
			Key:          TargetClaude,
			DisplayName:  "Claude Code",
			SkillsDir:    ".claude/skills",
			DetectDirs:   []string{".claude"},
			AllowedModes: []Mode{ModeSymlink, ModeJunction, ModeCopy},
		},
		{
			Key:                TargetCodex,
			DisplayName:        "Codex CLI",
			SkillsDir:          ".codex/skills",
			DetectDirs:         []string{".codex"},
			AdditionalScanDirs: []string{sharedSkillsDir},
			AllowedModes:       []Mode{ModeSymlink, ModeJunction, ModeCopy},
		},
		{
			Key:                TargetAntigravity,
			DisplayName:        "Antigravity CLI",
			SkillsDir:          ".gemini/config/skills",
			DetectDirs:         []string{".gemini/antigravity", ".gemini/antigravity-cli"},
			AdditionalScanDirs: []string{sharedSkillsDir},
			AllowedModes:       []Mode{ModeSymlink, ModeCopy},
		},
	}
}

type TargetRegistry struct {
	home     string
	profiles []TargetProfile
}

type SkillsDirError struct {
	Target TargetKey
	Dir    string
	Reason string
}

func (e *SkillsDirError) Error() string {
	return fmt.Sprintf("skills directory %s of target %s %s", e.Dir, e.Target, e.Reason)
}

func NewTargetRegistry(home string, overrides map[TargetKey]string) (TargetRegistry, error) {
	if !filepath.IsAbs(home) {
		return TargetRegistry{}, fmt.Errorf("home directory %q is not an absolute path", home)
	}
	r := TargetRegistry{home: filepath.Clean(home), profiles: builtinProfiles()}
	for key, dir := range overrides {
		i := slices.IndexFunc(r.profiles, func(p TargetProfile) bool { return p.Key == key })
		if i < 0 {
			return TargetRegistry{}, fmt.Errorf("override_skills_dir for unknown target %q", key)
		}
		r.profiles[i].OverrideSkillsDir = dir
	}
	if err := r.checkSkillsDirs(); err != nil {
		return TargetRegistry{}, err
	}
	return r, nil
}

func (r TargetRegistry) Profiles() []TargetProfile {
	out := make([]TargetProfile, len(r.profiles))
	for i, p := range r.profiles {
		out[i] = p.clone()
	}
	return out
}

func (r TargetRegistry) Profile(key TargetKey) (TargetProfile, error) {
	for _, p := range r.profiles {
		if p.Key == key {
			return p.clone(), nil
		}
	}
	return TargetProfile{}, fmt.Errorf("unknown target %q", key)
}

func (p TargetProfile) clone() TargetProfile {
	p.DetectDirs = slices.Clone(p.DetectDirs)
	p.AdditionalScanDirs = slices.Clone(p.AdditionalScanDirs)
	p.AllowedModes = slices.Clone(p.AllowedModes)
	return p
}

func (r TargetRegistry) SkillsDir(key TargetKey) (string, error) {
	p, err := r.Profile(key)
	if err != nil {
		return "", err
	}
	return r.skillsDir(p)
}

func (r TargetRegistry) DetectDirs(key TargetKey) ([]string, error) {
	p, err := r.Profile(key)
	if err != nil {
		return nil, err
	}
	return r.underHome(p.DetectDirs), nil
}

func (r TargetRegistry) ScanDirs(key TargetKey) ([]string, error) {
	p, err := r.Profile(key)
	if err != nil {
		return nil, err
	}
	return r.underHome(p.AdditionalScanDirs), nil
}

func (r TargetRegistry) underHome(rels []string) []string {
	out := make([]string, len(rels))
	for i, rel := range rels {
		out[i] = filepath.Join(r.home, filepath.FromSlash(rel))
	}
	return out
}

func (r TargetRegistry) skillsDir(p TargetProfile) (string, error) {
	dir := p.OverrideSkillsDir
	if dir == "" {
		return filepath.Join(r.home, filepath.FromSlash(p.SkillsDir)), nil
	}
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		dir = filepath.Join(r.home, rest)
	}
	if !filepath.IsAbs(dir) {
		return "", &SkillsDirError{Target: p.Key, Dir: p.OverrideSkillsDir, Reason: "is not an absolute path or a path below ~"}
	}
	return filepath.Clean(dir), nil
}

func (r TargetRegistry) checkSkillsDirs() error {
	shared := filepath.Join(r.home, filepath.FromSlash(sharedSkillsDir))
	sharedReal, err := resolveExisting(shared)
	if err != nil {
		return err
	}
	dirs := make([]string, len(r.profiles))
	reals := make([]string, len(r.profiles))
	for i, p := range r.profiles {
		dir, err := r.skillsDir(p)
		if err != nil {
			return err
		}
		dirs[i] = dir
		if reals[i], err = resolveExisting(dir); err != nil {
			return err
		}
		if overlap(dir, shared) || overlap(reals[i], sharedReal) {
			return &SkillsDirError{Target: p.Key, Dir: dir, Reason: "overlaps the shared " + shared + ", which apm-go only reads"}
		}
		for j := range i {
			if overlap(dir, dirs[j]) || overlap(reals[i], reals[j]) {
				return &SkillsDirError{Target: p.Key, Dir: dir, Reason: "overlaps " + dirs[j] + " of target " + string(r.profiles[j].Key)}
			}
		}
	}
	return nil
}

func overlap(a, b string) bool {
	return archive.Within(a, b) || archive.Within(b, a)
}

func resolveExisting(p string) (string, error) {
	rest := ""
	for cur := p; ; {
		real, err := archive.RealPath(cur)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve %s: %w", p, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
