package compile

import (
	"errors"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

func collectStagedInstructions(projectDir string, lock *lockfile.Lockfile) (prims []deploy.Primitive, missing []SkippedInstruction, err error) {
	for _, staged := range lock.LocalStagedFiles {
		p, ok, err := deploy.StagedInstruction(projectDir, staged)
		switch {
		case errors.Is(err, deploy.ErrStagedMissing):
			missing = append(missing, SkippedInstruction{RelPath: staged, Err: err})
		case err != nil:
			return nil, nil, err
		case ok:
			prims = append(prims, p)
		}
	}
	return prims, missing, nil
}
