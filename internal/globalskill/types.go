package globalskill

import (
	"fmt"
	"strings"
	"time"
)

type SkillID string

func ParseSkillID(s string) (SkillID, error) {
	if err := checkDirName(s); err != nil {
		return "", fmt.Errorf("invalid skill id %q: %w", s, err)
	}
	return SkillID(s), nil
}

func (id *SkillID) UnmarshalText(b []byte) error {
	v, err := ParseSkillID(string(b))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

func checkDirName(s string) error {
	if s == "" {
		return fmt.Errorf("empty")
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok {
			return fmt.Errorf("only letters, digits, '.', '_' and '-' are allowed")
		}
	}
	if strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return fmt.Errorf("must not start or end with '.'")
	}
	stem, _, _ := strings.Cut(strings.ToUpper(s), ".")
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return fmt.Errorf("%s is a reserved device name on Windows", stem)
	}
	return nil
}

type Digest string

const digestPrefix = "sha256-"

func ParseDigest(s string) (Digest, error) {
	hexPart, ok := strings.CutPrefix(s, digestPrefix)
	if !ok || len(hexPart) != 64 {
		return "", fmt.Errorf("invalid digest %q: want %s followed by 64 lowercase hex digits", s, digestPrefix)
	}
	for _, r := range hexPart {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", fmt.Errorf("invalid digest %q: want %s followed by 64 lowercase hex digits", s, digestPrefix)
		}
	}
	return Digest(s), nil
}

func (d *Digest) UnmarshalText(b []byte) error {
	v, err := ParseDigest(string(b))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

type Kind string

const KindSkill Kind = "skill"

func (k *Kind) UnmarshalText(b []byte) error {
	if Kind(b) != KindSkill {
		return fmt.Errorf("unknown kind %q: only %q is supported", b, KindSkill)
	}
	*k = KindSkill
	return nil
}

type SourceType string

const (
	SourceGit       SourceType = "git"
	SourceRegistry  SourceType = "registry"
	SourceLocalCopy SourceType = "local-copy"
	SourceLocalLink SourceType = "local-link"
)

func (t *SourceType) UnmarshalText(b []byte) error {
	return parseEnum(t, string(b), "source type", SourceGit, SourceRegistry, SourceLocalCopy, SourceLocalLink)
}

type TargetKey string

const (
	TargetClaude      TargetKey = "claude"
	TargetCodex       TargetKey = "codex"
	TargetAntigravity TargetKey = "antigravity"
)

func TargetKeys() []TargetKey {
	return []TargetKey{TargetClaude, TargetCodex, TargetAntigravity}
}

func (t *TargetKey) UnmarshalText(b []byte) error {
	return parseEnum(t, string(b), "target", TargetKeys()...)
}

type Mode string

const (
	ModeSymlink  Mode = "symlink"
	ModeJunction Mode = "junction"
	ModeCopy     Mode = "copy"
)

func (m *Mode) UnmarshalText(b []byte) error {
	return parseEnum(m, string(b), "projection mode", ModeSymlink, ModeJunction, ModeCopy)
}

type SkillStatus string

const (
	SkillOK      SkillStatus = "ok"
	SkillMissing SkillStatus = "missing"
	SkillError   SkillStatus = "error"
)

func (s *SkillStatus) UnmarshalText(b []byte) error {
	return parseEnum(s, string(b), "skill status", SkillOK, SkillMissing, SkillError)
}

type UpdateStatus string

const (
	UpdateUnknown   UpdateStatus = "unknown"
	UpdateUpToDate  UpdateStatus = "up_to_date"
	UpdateAvailable UpdateStatus = "update_available"
	UpdateError     UpdateStatus = "error"
)

func (s *UpdateStatus) UnmarshalText(b []byte) error {
	return parseEnum(s, string(b), "update status", UpdateUnknown, UpdateUpToDate, UpdateAvailable, UpdateError)
}

type ProjectionStatus string

const (
	ProjectionOK       ProjectionStatus = "ok"
	ProjectionDrifted  ProjectionStatus = "drifted"
	ProjectionConflict ProjectionStatus = "conflict"
	ProjectionError    ProjectionStatus = "error"
)

func (s *ProjectionStatus) UnmarshalText(b []byte) error {
	return parseEnum(s, string(b), "projection status", ProjectionOK, ProjectionDrifted, ProjectionConflict, ProjectionError)
}

func parseEnum[T ~string](dst *T, s, what string, allowed ...T) error {
	for _, a := range allowed {
		if T(s) == a {
			*dst = a
			return nil
		}
	}
	names := make([]string, len(allowed))
	for i, a := range allowed {
		names[i] = string(a)
	}
	return fmt.Errorf("unknown %s %q: want one of %s", what, s, strings.Join(names, ", "))
}

type Source struct {
	Type    SourceType
	Ref     string
	Subpath string
	Branch  string
}

type SkillConfig struct {
	Kind    Kind
	Name    string
	Enabled bool
	Tags    []string
	Source  Source
}

type TargetConfig struct {
	Enabled           bool
	Skills            []SkillID
	OverrideSkillsDir string
}

type Config struct {
	Skills  map[SkillID]SkillConfig
	Targets map[TargetKey]TargetConfig
}

type SkillRevision struct {
	Rev         Digest    `json:"rev"`
	ResolvedRef string    `json:"resolved_ref"`
	Commit      string    `json:"commit,omitempty"`
	ObjectPath  string    `json:"object_path,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
}

type SkillState struct {
	Description       string          `json:"description,omitempty"`
	SourceRefResolved string          `json:"source_ref_resolved"`
	SourceRevision    string          `json:"source_revision"`
	RemoteRevision    string          `json:"remote_revision"`
	ActiveRev         Digest          `json:"active_rev,omitempty"`
	ContentHash       Digest          `json:"content_hash,omitempty"`
	Status            SkillStatus     `json:"status"`
	UpdateStatus      UpdateStatus    `json:"update_status"`
	LastCheckedAt     time.Time       `json:"last_checked_at,omitzero"`
	LastCheckError    *string         `json:"last_check_error"`
	Revisions         []SkillRevision `json:"revisions"`
}

type SkillProjection struct {
	SkillID    SkillID          `json:"skill_id"`
	Target     TargetKey        `json:"target"`
	TargetPath string           `json:"target_path"`
	SourcePath string           `json:"source_path"`
	Mode       Mode             `json:"mode"`
	Status     ProjectionStatus `json:"status"`
	SourceHash Digest           `json:"source_hash,omitempty"`
	SyncedAt   time.Time        `json:"synced_at,omitzero"`
	LastError  *string          `json:"last_error"`
}

func (p SkillProjection) Key() ProjectionKey {
	return ProjectionKey{Target: p.Target, Skill: p.SkillID}
}

type ProjectionKey struct {
	Target TargetKey
	Skill  SkillID
}

func (k ProjectionKey) MarshalText() ([]byte, error) {
	return []byte(string(k.Target) + ":" + string(k.Skill)), nil
}

func (k *ProjectionKey) UnmarshalText(b []byte) error {
	target, skill, ok := strings.Cut(string(b), ":")
	if !ok {
		return fmt.Errorf("invalid projection key %q: want <target>:<skill>", b)
	}
	var out ProjectionKey
	if err := out.Target.UnmarshalText([]byte(target)); err != nil {
		return fmt.Errorf("invalid projection key %q: %w", b, err)
	}
	if err := out.Skill.UnmarshalText([]byte(skill)); err != nil {
		return fmt.Errorf("invalid projection key %q: %w", b, err)
	}
	*k = out
	return nil
}

type DiscoveredSkill struct {
	ID              string    `json:"id"`
	Target          TargetKey `json:"target"`
	FoundPath       string    `json:"found_path"`
	NameGuess       string    `json:"name_guess"`
	Fingerprint     string    `json:"fingerprint"`
	ImportedSkillID *SkillID  `json:"imported_skill_id,omitempty"`
}

type State struct {
	Skills      map[SkillID]SkillState
	Projections map[ProjectionKey]SkillProjection
	Discovered  []DiscoveredSkill
}

type Skill struct {
	ID      SkillID
	Desired SkillConfig
	Actual  *SkillState
}

type TargetProfile struct {
	Key                TargetKey
	DisplayName        string
	SkillsDir          string
	DetectDirs         []string
	AdditionalScanDirs []string
	AllowedModes       []Mode
	OverrideSkillsDir  string
}
