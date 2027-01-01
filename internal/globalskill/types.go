package globalskill

import (
	"fmt"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/globalskill/projector"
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

type GroupID string

func ParseGroupID(s string) (GroupID, error) {
	if err := checkDirName(s); err != nil {
		return "", fmt.Errorf("invalid group name %q: %w", s, err)
	}
	return GroupID(s), nil
}

func (g *GroupID) UnmarshalText(b []byte) error {
	v, err := ParseGroupID(string(b))
	if err != nil {
		return err
	}
	*g = v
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
	Version string
}

func (s Source) origin() Source {
	s.Version = ""
	return s
}

type SkillConfig struct {
	Kind    Kind
	Name    string
	Enabled bool
	Tags    []string
	Source  Source
}

type GroupConfig struct {
	Skills []SkillID
}

type TargetConfig struct {
	Enabled           bool
	Groups            []GroupID
	Skills            []SkillID
	Exclude           []SkillID
	OverrideSkillsDir string
}

type Config struct {
	Skills  map[SkillID]SkillConfig
	Groups  map[GroupID]GroupConfig
	Targets map[projector.TargetKey]TargetConfig
}

type SkillRevision struct {
	Rev         projector.Digest `json:"rev"`
	ResolvedRef string           `json:"resolved_ref"`
	Commit      string           `json:"commit,omitempty"`
	ObjectPath  string           `json:"object_path,omitempty"`
	InstalledAt time.Time        `json:"installed_at"`
}

type SkillState struct {
	Description       string           `json:"description,omitempty"`
	SourceType        SourceType       `json:"source_type,omitempty"`
	SourceRef         string           `json:"source_ref,omitempty"`
	SourceSubpath     string           `json:"source_subpath,omitempty"`
	SourceBranch      string           `json:"source_branch,omitempty"`
	SourceRefResolved string           `json:"source_ref_resolved"`
	SourceRevision    string           `json:"source_revision"`
	RemoteRevision    string           `json:"remote_revision"`
	ActiveRev         projector.Digest `json:"active_rev,omitempty"`
	ContentHash       projector.Digest `json:"content_hash,omitempty"`
	RollbackFrom      projector.Digest `json:"rollback_from,omitempty"`
	Status            SkillStatus      `json:"status"`
	UpdateStatus      UpdateStatus     `json:"update_status"`
	LastCheckedAt     time.Time        `json:"last_checked_at,omitzero"`
	LastCheckError    *string          `json:"last_check_error"`
	Revisions         []SkillRevision  `json:"revisions"`
}

type SkillProjection struct {
	SkillID    SkillID             `json:"skill_id"`
	Target     projector.TargetKey `json:"target"`
	TargetPath string              `json:"target_path"`
	SourcePath string              `json:"source_path"`
	Mode       projector.Mode      `json:"mode"`
	Status     ProjectionStatus    `json:"status"`
	SourceHash projector.Digest    `json:"source_hash,omitempty"`
	SyncedAt   time.Time           `json:"synced_at,omitzero"`
	LastError  *string             `json:"last_error"`
	Pending    *PendingProjection  `json:"pending,omitempty"`
}

type PendingProjection struct {
	TargetPath string           `json:"target_path"`
	SourcePath string           `json:"source_path"`
	Mode       projector.Mode   `json:"mode"`
	SourceHash projector.Digest `json:"source_hash,omitempty"`
}

func (p SkillProjection) Key() ProjectionKey {
	return ProjectionKey{Target: p.Target, Skill: p.SkillID}
}

type ProjectionKey struct {
	Target projector.TargetKey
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
	ID              string              `json:"id"`
	Target          projector.TargetKey `json:"target"`
	FoundPath       string              `json:"found_path"`
	NameGuess       string              `json:"name_guess"`
	Fingerprint     string              `json:"fingerprint"`
	ImportedSkillID *SkillID            `json:"imported_skill_id,omitempty"`
}

type State struct {
	Skills      map[SkillID]SkillState
	Projections map[ProjectionKey]SkillProjection
	Discovered  []DiscoveredSkill
	unproven    map[ProjectionKey]SkillProjection
}

type Skill struct {
	ID      SkillID
	Desired SkillConfig
	Actual  *SkillState
}
