package globalskill

import (
	"fmt"
	"path/filepath"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type Paths struct {
	root string
}

func DefaultRoot(home string) string {
	return filepath.Join(home, ".apm", "global")
}

func NewPaths(root string) (Paths, error) {
	if !filepath.IsAbs(root) {
		return Paths{}, fmt.Errorf("global skill root %q is not an absolute path", root)
	}
	return Paths{root: filepath.Clean(root)}, nil
}

func (p Paths) Root() string { return p.root }

func (p Paths) ConfigFile() string { return filepath.Join(p.root, configFileName) }

func (p Paths) StateFile() string { return filepath.Join(p.root, stateFileName) }

func (p Paths) LockFile() string { return filepath.Join(p.root, "state.lock") }

func (p Paths) StagingDir() string { return filepath.Join(p.root, "staging") }

func (p Paths) ObjectsDir() string { return filepath.Join(p.root, "objects") }

func (p Paths) SkillObjectsDir(id SkillID) string {
	return filepath.Join(p.ObjectsDir(), string(id))
}

func (p Paths) ObjectDir(id SkillID, rev projector.Digest) string {
	return filepath.Join(p.SkillObjectsDir(id), string(rev))
}

func ObjectPath(id SkillID, rev projector.Digest) string {
	return "objects/" + string(id) + "/" + string(rev)
}

const (
	configFileName = "config.yaml"
	stateFileName  = "state.json"
)
