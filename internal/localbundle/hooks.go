package localbundle

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

func copilotHookDest(root, slug, rel string) bundleDest {
	if slug == "" {
		slug = "local-bundle"
	}
	return bundleDest{root: root, rel: path.Join("hooks", slug+"-"+path.Base(rel)), render: deploy.CopilotHook}
}

func collectBundleHooks(bundleDir, slug, target, rel string, result *IntegrateResult) error {
	if !deploy.HasHookConfig(target) {
		result.diag(fmt.Sprintf("the bundle's hooks are not installed for %s, which reads no hook file", target))
		return nil
	}
	src := filepath.Join(bundleDir, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || hasReparsePointAncestor(bundleDir, rel) {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read bundle file %s: %w", rel, err)
	}
	result.Raw[lockfile.HashBytes(lockfile.CanonicalDeployedBytes(data))] = true
	entries, diags := deploy.BundleHookEntries(bundleDir, slug, target, rel, data)
	result.Hooks = append(result.Hooks, entries...)
	for _, d := range diags {
		result.diag(d)
	}
	return nil
}

func RetiredHookFiles(targets, recorded []string, fromBundle map[string]bool) []string {
	var files []string
	for _, target := range targets {
		root := targetRoutingTable[target].RootDir
		if root == "" {
			continue
		}
		for _, f := range recorded {
			rel, below := strings.CutPrefix(f, root+"/")
			if _, shared := deploy.HookConfigTarget(f); !below || shared && deploy.HasHookConfig(target) || !deploy.IsBundleHookFile(rel) {
				continue
			}
			if target != "copilot" || rel == "hooks.json" || fromBundle[f] {
				files = append(files, f)
			}
		}
	}
	return files
}
