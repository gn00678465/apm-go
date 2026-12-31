package main

import (
	"os"
	"path/filepath"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

func warnUntrackedDeployment(ref manifest.DependencyReference, targets []string, shared bool) error {
	normalizeLocalDep(&ref)
	key := ref.IdentityKey()
	var files []string
	if !shared {
		files = untrackedDeployment(ref, targets)
	}
	if err := gitops.Stopped(); err != nil {
		return err
	}
	if len(files) == 0 {
		ux.Warn(os.Stderr, "Missing apm.lock.yaml. Cannot determine which deployed files belong to %s. Check for leftover files and remove them manually.", manifest.SafeSource(key))
		return nil
	}
	ux.Warn(os.Stderr, "Missing apm.lock.yaml. Deployed files are left in place. Review these paths for %s and manually remove only files or entries you no longer need:", manifest.SafeSource(key))
	for _, file := range files {
		ux.Warn(os.Stderr, "  %s", file)
	}
	return nil
}

func untrackedDeployment(ref manifest.DependencyReference, targets []string) []string {
	if ref.Source == "marketplace" || deploy.CheckModuleDir(".", ref.ModuleDir()) != nil {
		return nil
	}
	temp, err := os.MkdirTemp("", "apm-go-uninstall-*")
	if err != nil {
		return nil
	}
	defer gitops.RemoveTemp(temp)
	choice := resolveInstallTargets("", targets)
	if len(choice.targets) == 0 {
		choice.targets = choice.ambiguous
	}
	dep := resolver.ResolvedDep{Key: ref.IdentityKey(), RepoURL: ref.RepoURL, Host: ref.Host, VirtualPath: ref.VirtualPath, Alias: ref.Alias, TargetSubset: ref.TargetSubset}
	if ref.Source == "registry" {
		dep.Kind = resolver.KindRegistry
	}
	result := &resolver.ResolutionResult{Deps: []resolver.ResolvedDep{dep}}
	var filter *deploy.SkillFilter
	if len(ref.SkillSubset) > 0 {
		filter = &deploy.SkillFilter{Subsets: map[string][]string{dep.Identity(): ref.SkillSubset}}
	}
	trial, err := deploy.Run(choice.targets, temp, &manifest.Manifest{}, result, filter, temp, nil, deploy.WithModulesDir("apm_modules"), deploy.WithStop(gitops.Interrupted))
	if err != nil || trial.Unfinished != nil {
		return nil
	}
	paths := map[string]bool{}
	add := func(p string) {
		if deploy.CheckDeployPath(".", p) == nil {
			if info, err := os.Lstat(filepath.FromSlash(p)); err == nil && info.Mode().IsRegular() {
				paths[p] = true
			}
		}
	}
	if dr := trial.PerDep[dep.Key]; dr != nil {
		for _, file := range dr.Files {
			add(file)
		}
	}
	for _, hook := range trial.Hooks {
		if hook.DepKey == dep.Key {
			for _, path := range deploy.HookFilePaths() {
				if filepath.Dir(path) == filepath.Dir(hook.Config) {
					add(path)
				}
			}
		}
	}
	return sortedStringSet(paths)
}
