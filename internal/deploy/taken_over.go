package deploy

import (
	"errors"

	"github.com/apm-go/apm/internal/archive"
)

func TakenOver(deployRoot, rel string) bool {
	if !archive.ContainedKey(deployRoot, rel) {
		return false
	}
	var outside *DeployPathError
	if errors.As(CheckDeployPath(deployRoot, rel), &outside) {
		return true
	}
	return skillSymlink(deployRoot, rel) != ""
}
