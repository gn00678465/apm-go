package localbundle

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/pack/bundle"
)

const (
	bundleInstructionsDir = "instructions/"
	instructionSuffix     = ".instructions.md"
	stagedInstructionsDir = ".apm/instructions"
	modulesDir            = "apm_modules"
)

type instructionRoute struct {
	dir     string
	suffix  string
	render  func([]byte) ([]byte, error)
	retired string
}

var instructionRoutes = map[string]instructionRoute{
	"claude":      {dir: "rules", suffix: ".md", render: deploy.ConvertClaudeRule, retired: ".claude/instructions"},
	"antigravity": {dir: "rules", suffix: ".md", render: deploy.ConvertAntigravityRule, retired: ".agents/instructions"},
	"copilot":     {dir: "instructions", suffix: instructionSuffix},
}

var stagingTargets = map[string]bool{"codex": true, "opencode": true}

func StagingTargets(targets []string) []string {
	var out []string
	for _, target := range targets {
		if stagingTargets[target] {
			out = append(out, target)
		}
	}
	return out
}

type bundleDest struct {
	root   string
	rel    string
	render func([]byte) ([]byte, error)
	staged bool
}

func instructionDest(target, root, slug, rel string) (dest bundleDest, refusal string) {
	tail := strings.TrimPrefix(rel, bundleInstructionsDir)
	if stagingTargets[target] {
		if slug == "" {
			return dest, fmt.Sprintf("the bundle's name is no directory name, so its instructions have no place below %s/ for target %q; skipped bundle file %s", modulesDir, target, rel)
		}
		return bundleDest{root: modulesDir, rel: path.Join(slug, stagedInstructionsDir, tail), staged: true}, ""
	}
	route, ok := instructionRoutes[target]
	if !ok {
		return dest, fmt.Sprintf("target %q takes no instructions; skipped bundle file %s", target, rel)
	}
	dest.root = root
	stem, instruction := strings.CutSuffix(tail, instructionSuffix)
	if instruction {
		dest.render = route.render
	} else {
		stem = strings.TrimSuffix(tail, ".md")
	}
	dest.rel = path.Join(route.dir, stem+route.suffix)
	return dest, ""
}

func RetiredInstructionFiles(targets, recorded []string) []string {
	var files []string
	for _, target := range targets {
		retired := instructionRoutes[target].retired
		if retired == "" {
			continue
		}
		for _, f := range recorded {
			if strings.HasPrefix(f, retired+"/") {
				files = append(files, f)
			}
		}
	}
	return files
}

func CompilableStaged(staged []string) int {
	n := 0
	for _, f := range staged {
		if strings.HasSuffix(f, instructionSuffix) {
			n++
		}
	}
	return n
}

var slugRe = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

func bundleSlug(bundleDir string) string {
	slug := filepath.Base(bundleDir)
	if data, err := os.ReadFile(filepath.Join(bundleDir, "plugin.json")); err == nil {
		if doc, derr := bundle.DecodeJSONValue(data); derr == nil && doc.Kind == bundle.KindObject {
			for _, key := range []string{"name", "id"} {
				if v, ok := doc.Get(key); ok && v.Kind == bundle.KindString && strings.TrimSpace(v.S) != "" {
					slug = strings.TrimSpace(v.S)
				}
			}
		}
	}
	if !slugRe.MatchString(slug) {
		return ""
	}
	return slug
}

func (d bundleDest) onDisk(projectDir string) string {
	dir, err := archive.ResolveIn(filepath.Join(projectDir, filepath.FromSlash(d.root)), path.Dir(d.rel))
	if err != nil {
		return d.rel
	}
	return path.Join(dir, path.Base(d.rel))
}

func (o Options) mayReplace(projectDir, record string, content []byte) bool {
	dest := filepath.Join(projectDir, filepath.FromSlash(record))
	info, err := os.Lstat(dest)
	if os.IsNotExist(err) || o.Force {
		return true
	}
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	current, err := os.ReadFile(dest)
	if err != nil {
		return false
	}
	if bytes.Equal(lockfile.CanonicalDeployedBytes(current), lockfile.CanonicalDeployedBytes(content)) {
		return true
	}
	recorded, ok := o.Recorded[record]
	if !ok {
		return false
	}
	same, err := lockfile.DeployedFileMatches(dest, recorded)
	return err == nil && same
}

func keptFileDiag(record string) string {
	return fmt.Sprintf("keeping %q: a file with other content is there; run again with --force to overwrite it", record)
}
