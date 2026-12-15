package globalskill

import (
	"os"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
)

func TestMain(m *testing.M) {
	gitops.SetConfigProbeForTest(gitops.EmptyGitConfigProbe)
	os.Exit(m.Run())
}
