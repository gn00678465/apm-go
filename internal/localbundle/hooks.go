package localbundle

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/rootfs"
)

func isBundleHookPart(rel string) bool {
	return deploy.IsBundleHookFile(rel) || strings.HasPrefix(strings.ToLower(rel), "hooks/")
}

func readBundleHook(bundleDir, slug, target, rel string) (*deploy.BundleHook, error) {
	src := filepath.Join(bundleDir, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if !deploy.IsBundleHookFile(rel) || !safeBundleRelPath(rel) || err != nil || !info.Mode().IsRegular() || hasReparsePointAncestor(bundleDir, rel) {
		return nil, nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, fmt.Errorf("read bundle file %s: %w", rel, err)
	}
	return deploy.ReadBundleHook(bundleDir, slug, target, rel, data), nil
}

func integrateBundleHook(bundleDir, slug, target, rel, projectDir string, projectRW *rootfs.RootWriter, opts Options, result *IntegrateResult) error {
	hook, err := readBundleHook(bundleDir, slug, target, rel)
	if err != nil || hook == nil {
		return err
	}
	for _, d := range hook.Diags {
		result.diag(d)
	}
	result.Raw[lockfile.HashBytes(lockfile.CanonicalDeployedBytes(hook.Source))] = true
	for i, f := range hook.Files {
		root, below, _ := strings.Cut(f.Rel, "/")
		if err := writeBundleFile(rel, bundleDest{root: root, rel: below}, f.Data, f.Mode, target, projectDir, projectRW, opts, result); err != nil {
			return err
		}
		if slices.Contains(result.Kept, f.Rel) {
			if i == len(hook.Files)-1 && target == "copilot" {
				return nil
			}
			result.diag(fmt.Sprintf("the bundle's hooks of %s are not installed for %s, because %s is not the bundle's file", rel, target, f.Rel))
			return nil
		}
	}
	result.Hooks = append(result.Hooks, hook.Entries...)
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
