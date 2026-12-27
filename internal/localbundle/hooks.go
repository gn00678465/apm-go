package localbundle

import (
	"fmt"
	"os"
	"path"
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

func readBundleHooks(bundleDir, slug, target string, rels []string) (map[string]*deploy.BundleHook, error) {
	var hooks []*deploy.BundleHook
	byRel := map[string]*deploy.BundleHook{}
	for _, rel := range rels {
		src := filepath.Join(bundleDir, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if !deploy.IsBundleHookFile(rel) || !safeBundleRelPath(rel) || err != nil || !info.Mode().IsRegular() || hasReparsePointAncestor(bundleDir, rel) {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("read bundle file %s: %w", rel, err)
		}
		byRel[rel] = &deploy.BundleHook{Rel: rel, Source: data}
		hooks = append(hooks, byRel[rel])
	}
	deploy.ReadBundleHooks(bundleDir, slug, target, hooks)
	return byRel, nil
}

func integrateBundleHook(hook *deploy.BundleHook, target, projectDir string, projectRW *rootfs.RootWriter, opts Options, result *IntegrateResult) error {
	if hook == nil {
		return nil
	}
	rel := hook.Rel
	for _, d := range hook.Diags {
		result.diag(d)
	}
	result.Raw[lockfile.HashBytes(lockfile.CanonicalDeployedBytes(hook.Source))] = true
	if target == "copilot" && len(hook.Files) > 0 && !opts.Force {
		record := hook.Files[len(hook.Files)-1].Rel
		owner, owned := hashOf(projectDir, record, opts.HookOwners)
		if _, err := os.Lstat(inProject(projectDir, record)); err == nil && owned && owner != deploy.BundleHookSource+result.Slug {
			result.keep(record, fmt.Sprintf("keeping %q: apm.lock.yaml records it as a hook file of %s, so the bundle's hooks of %s are not installed for copilot; give one of them another name, or run again with --force to overwrite the file",
				record, strings.TrimPrefix(owner, deploy.BundleHookSource), rel))
			return nil
		}
	}
	for i, f := range hook.Files {
		native := i == len(hook.Files)-1 && target == "copilot"
		var old []byte
		if native {
			old, _ = projectRW.ReadFile(f.Rel)
		}
		root, below, _ := strings.Cut(f.Rel, "/")
		if err := writeBundleFile(rel, bundleDest{root: root, rel: below}, f.Data, f.Mode, target, projectDir, projectRW, opts, result); err != nil {
			return err
		}
		if slices.Contains(result.Kept, f.Rel) {
			if native {
				return nil
			}
			result.diag(fmt.Sprintf("the bundle's hooks of %s are not installed for %s, because %s is not the bundle's file", rel, target, f.Rel))
			return nil
		}
		if native {
			result.CopilotHooks = append(result.CopilotHooks, f.Rel)
			result.ChangedHooks = append(result.ChangedHooks, deploy.ChangedCopilotHooks(deploy.HookEntry{Config: f.Rel, File: path.Base(rel)}, f.Data, old)...)
		}
	}
	result.Hooks = append(result.Hooks, hook.Entries...)
	return nil
}

func (r *IntegrateResult) RetiredHookFiles(targets []string, lock *lockfile.Lockfile) (files, unknown []string) {
	for _, target := range targets {
		root := targetRoutingTable[target].RootDir
		if root == "" {
			continue
		}
		for _, f := range lock.LocalDeployedFiles {
			rel, below := strings.CutPrefix(f, root+"/")
			_, installed := r.Hashes[f]
			if _, shared := deploy.HookConfigTarget(f); !below || installed || slices.Contains(files, f) || slices.Contains(r.Kept, f) || shared && deploy.HasHookConfig(target) || !deploy.IsBundleHookFile(rel) {
				continue
			}
			hash, owners := lock.LocalDeployedHashes[f], lock.HookConfigs[f]
			source, named := r.hookFiles[rel]
			same := named && lockfile.DeployedBytesMatch(source, hash)
			bundled := target != "copilot" || rel == "hooks.json" || lock.LocalBundleFiles[f]
			switch {
			case len(owners) > 0:
				if owners[deploy.BundleHookSource+r.Slug] == hash {
					files = append(files, f)
				}
			case bundled && same:
				files = append(files, f)
			case bundled || same:
				unknown = append(unknown, f)
			}
		}
	}
	slices.Sort(unknown)
	return files, slices.Compact(unknown)
}
