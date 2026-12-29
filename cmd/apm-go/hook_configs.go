package main

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/localbundle"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
)

func reconcileHooks(m *manifest.Manifest, existingLock, newLock *lockfile.Lockfile, deployed *deploy.DeployResult, targets []string, only map[string]bool, root string) *deploy.HookOutcome {
	declared := map[string]bool{}
	if len(m.Target) > 0 {
		names, _ := deploy.ResolveTargets("", m.Target, "")
		declared = stringSet(names)
	}
	keep := func(target, source string) bool {
		key := source
		if source == deployed.HookSource {
			key = ""
		}
		switch {
		case strings.HasPrefix(source, deploy.BundleHookSource):
			return true
		case only != nil && key != "" && !only[key], deployed.FailedBuckets[key]:
			return true
		case slices.Contains(targets, target), key != "" && newLock.FindByKey(key) == nil:
			return false
		}
		return len(declared) == 0 || declared[target]
	}
	out := deploy.ReconcileHooks(root, deploy.HookRequest{
		LinkRoot: ".",
		Entries:  deployed.Hooks, Keep: keep, Recorded: hookRecords(existingLock), Whole: writtenHookFiles(existingLock, deployed.HookSource),
	})
	newLock.HookConfigs, deployed.BlockedHooks = out.Recorded, out.Blocked
	deployed.Diags = append(deployed.Diags, out.Diags...)
	return out
}

func hookRecords(lock *lockfile.Lockfile) map[string]map[string]string {
	if lock == nil {
		return nil
	}
	return lock.HookConfigs
}

func sharedHookConfigs(lock *lockfile.Lockfile) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(lock.HookConfigs)), func(config string) bool {
		_, shared := deploy.HookConfigTarget(config)
		return !shared
	})
}

func oldSharedHookConflictNote() string {
	return "; " + lockfile.EndWithInstallNote(
		"this is an old lock format with conflicting hashes for a shared hook config; run 'apm-go install' once to repair it",
		"apm-go install",
	)
}

func oldSharedHookLockHint(lock *lockfile.Lockfile, relPath string) string {
	key := normalizeDeployPath(relPath)
	if _, shared := deploy.HookConfigTarget(key); !shared {
		return ""
	}
	if !lockfile.ConflictingDeployedHashes(lock)[key] {
		return ""
	}
	return oldSharedHookConflictNote()
}

func writtenHookFiles(lock *lockfile.Lockfile, projectSource string) map[string][]deploy.WrittenHookFile {
	if lock == nil {
		return nil
	}
	out := map[string][]deploy.WrittenHookFile{}
	note := func(source string, hashes map[string]string, files []string) {
		for _, f := range files {
			if _, ok := deploy.HookConfigTarget(normalizeDeployPath(f)); ok && hashes[f] != "" {
				out[normalizeDeployPath(f)] = append(out[normalizeDeployPath(f)], deploy.WrittenHookFile{Source: source, Hash: hashes[f]})
			}
		}
	}
	for _, dep := range lock.Dependencies {
		note(dep.UniqueKey(), dep.DeployedHashes, dep.DeployedFiles)
	}
	note(projectSource, lock.LocalDeployedHashes, lock.OwnDeployedFiles())
	note(deploy.BundleHookSource, lock.LocalDeployedHashes, slices.Sorted(maps.Keys(lock.LocalBundleFiles)))
	return out
}

func withoutHookFiles(lock *lockfile.Lockfile, blocked map[string]string) *lockfile.Lockfile {
	if lock == nil {
		return nil
	}
	drop := func(f string) bool {
		_, isHooks := deploy.HookConfigTarget(normalizeDeployPath(f))
		return isHooks && blocked[normalizeDeployPath(f)] == ""
	}
	out := *lock
	out.Dependencies = slices.Clone(lock.Dependencies)
	for i := range out.Dependencies {
		dep := &out.Dependencies[i]
		dep.DeployedFiles, dep.DeployedHashes = slices.DeleteFunc(slices.Clone(dep.DeployedFiles), drop), maps.Clone(dep.DeployedHashes)
		maps.DeleteFunc(dep.DeployedHashes, func(f, _ string) bool { return drop(f) })
	}
	out.LocalDeployedFiles = slices.DeleteFunc(slices.Clone(lock.LocalDeployedFiles), drop)
	out.LocalDeployedHashes = maps.Clone(lock.LocalDeployedHashes)
	maps.DeleteFunc(out.LocalDeployedHashes, func(f, _ string) bool { return drop(f) })
	out.LocalBundleFiles = maps.Clone(lock.LocalBundleFiles)
	maps.DeleteFunc(out.LocalBundleFiles, func(f string, _ bool) bool { return drop(f) })
	out.Reindex()
	return &out
}

func hookSourceLabel(source, projectSource string) string {
	if source == projectSource {
		return "the project"
	}
	return strings.TrimPrefix(source, deploy.BundleHookSource)
}

type hookAction struct {
	event, file string
	command     deploy.HookCommand
}

func (a hookAction) String() string {
	does := "runs"
	switch a.command.Kind {
	case "":
	case deploy.HookArguments:
		does = "runs, without a shell"
	default:
		does = "uses " + a.command.Kind
	}
	event, text, file := shownName(a.event), a.command.Text, shownName(a.file)
	switch {
	case text == "":
		return fmt.Sprintf("%s: a hook without a command (%s)", event, file)
	case !isPrintable(text):
		text = ", escaped: " + strconv.Quote(text)
	case a.command.Kind == deploy.HookArguments:
		text = ": " + text
	default:
		text = " " + text
	}
	return event + ": " + does + text + " (" + file + ")"
}

func isPrintable(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) })
}

func shownName(name string) string {
	if !isPrintable(name) || strings.ContainsAny(name, `:()"`) {
		return strconv.Quote(name)
	}
	return name
}

func hookActions(entries []deploy.HookEntry) []string {
	var actions []hookAction
	for _, h := range entries {
		commands := h.Commands()
		if len(commands) == 0 {
			commands = []deploy.HookCommand{{}}
		}
		for _, command := range commands {
			if a := (hookAction{h.Event, h.File, command}); !slices.Contains(actions, a) {
				actions = append(actions, a)
			}
		}
	}
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.String()
	}
	return out
}

func changedHooks(deployed *deploy.DeployResult, out *deploy.HookOutcome) map[string][]deploy.HookEntry {
	changed := map[string][]deploy.HookEntry{}
	for _, h := range slices.Concat(deployed.ChangedHooks, out.Added) {
		changed[h.DepKey] = append(changed[h.DepKey], h)
	}
	return changed
}

func printChangedHooks(label string, entries []deploy.HookEntry) {
	var configs []string
	for _, h := range entries {
		if !slices.Contains(configs, h.Config) {
			configs = append(configs, h.Config)
		}
	}
	for _, config := range configs {
		ux.Info(os.Stdout, "Hooks of %s written to %s:", label, config)
		var items []ux.Item
		for _, action := range hookActions(slices.DeleteFunc(slices.Clone(entries), func(h deploy.HookEntry) bool { return h.Config != config })) {
			items = append(items, ux.Item{Text: action})
		}
		ux.List(os.Stdout, items)
	}
}

func printRemovedHooks(out *deploy.HookOutcome, projectSource string) {
	for _, config := range slices.Sorted(maps.Keys(out.Removed)) {
		for _, source := range out.Removed[config] {
			ux.Info(os.Stdout, "Removed the hooks of %s from %s", hookSourceLabel(source, projectSource), config)
		}
	}
}

func hooksChanged(old, now *lockfile.Lockfile, source string) bool {
	return slices.ContainsFunc(deploy.HookFilePaths(), func(config string) bool {
		return old.HookConfigs[config][source] != now.HookConfigs[config][source]
	})
}

func frozenHookError(v deploy.HookViolation) error {
	if strings.HasPrefix(v.Source, deploy.BundleHookSource) && v.Missing {
		return fmt.Errorf("frozen install: %s: %s. A frozen install cannot restore the hooks of a local bundle: run 'apm-go install <bundle>' with that bundle, or commit %s with its %s", v.Config, v.Reason, v.Config, "apm-hooks.json")
	}
	return fmt.Errorf("frozen install: %s: %s; %s", v.Config, v.Reason, v.Repair)
}

func mergedHooks(entries []deploy.HookEntry, lock *lockfile.Lockfile) []deploy.HookEntry {
	whole := writtenHookFiles(lock, "")
	return slices.DeleteFunc(slices.Clone(entries), func(h deploy.HookEntry) bool { return len(whole[h.Config]) > 0 })
}

func (p *frozenDeployPlan) planHooks(entries []deploy.HookEntry, lock *lockfile.Lockfile) ([]deploy.HookEntry, error) {
	entries = mergedHooks(entries, lock)
	planned := deploy.HookHashes(entries)
	for _, config := range slices.Sorted(maps.Keys(planned)) {
		for _, source := range slices.Sorted(maps.Keys(planned[config])) {
			if hash := planned[config][source]; hash != lock.HookConfigs[config][source] {
				return nil, fmt.Errorf("frozen install: %s: the hooks of %s are not those apm.lock.yaml records (expected %s, observed %s); %s",
					config, source, cmp.Or(lock.HookConfigs[config][source], notInLockfile), hash,
					lockfile.EndWithInstallNote("an ordinary 'apm-go install' writes them and the lock again", "apm-go install"))
			}
		}
	}
	for _, v := range p.missingHooks {
		if planned[v.Config][v.Source] == "" {
			return nil, frozenHookError(v)
		}
	}
	return entries, nil
}

type wholeHookFiles struct {
	files map[string][]deploy.WrittenHookFile
	lock  *lockfile.Lockfile
}

func takeWholeHookFiles(lock *lockfile.Lockfile, removed, refreshed map[string]bool) wholeHookFiles {
	if lock == nil {
		return wholeHookFiles{}
	}
	before := *lock
	whole := wholeHookFiles{lock: &before, files: writtenHookFiles(lock, deploy.ProjectHookSource(".", func(key string) bool { return lock.FindByKey(key) != nil }))}
	others := map[string]string{}
	for config, files := range whole.files {
		if !slices.ContainsFunc(files, func(f deploy.WrittenHookFile) bool { return removed[f.Source] || refreshed[f.Source] }) {
			delete(whole.files, config)
			others[config] = "no package of this uninstall"
		}
	}
	*lock = *withoutHookFiles(lock, others)
	return whole
}

func (w wholeHookFiles) configs() []string {
	return slices.Sorted(maps.Keys(w.files))
}

func (w wholeHookFiles) putBack(lock *lockfile.Lockfile, blocked map[string]string) {
	restore := func(files, oldFiles []string, hashes, oldHashes map[string]string) ([]string, map[string]string) {
		for _, f := range oldFiles {
			config := normalizeDeployPath(f)
			if len(w.files[config]) == 0 || blocked[config] == "" {
				continue
			}
			files = mergedPaths(files, []string{f})
			if hash := oldHashes[f]; hash != "" {
				if hashes == nil {
					hashes = map[string]string{}
				}
				hashes[f] = hash
			}
		}
		return files, hashes
	}
	for i := range lock.Dependencies {
		dep := &lock.Dependencies[i]
		if old := w.lock.FindByKey(dep.UniqueKey()); old != nil {
			dep.DeployedFiles, dep.DeployedHashes = restore(dep.DeployedFiles, old.DeployedFiles, dep.DeployedHashes, old.DeployedHashes)
		}
	}
	lock.LocalDeployedFiles, lock.LocalDeployedHashes = restore(lock.LocalDeployedFiles, w.lock.LocalDeployedFiles, lock.LocalDeployedHashes, w.lock.LocalDeployedHashes)
	for f := range w.lock.LocalBundleFiles {
		if config := normalizeDeployPath(f); len(w.files[config]) > 0 && blocked[config] != "" {
			lock.LocalBundleFiles[f] = true
		}
	}
}

func removeUninstallHooks(lock *lockfile.Lockfile, removed, refreshed map[string]bool, whole wholeHookFiles, trial *uninstallHandover) (*deploy.HookOutcome, error) {
	if lock == nil {
		return &deploy.HookOutcome{}, nil
	}
	var entries []deploy.HookEntry
	if trial != nil {
		for _, h := range trial.hooks {
			if refreshed[h.DepKey] || len(whole.files[h.Config]) > 0 {
				entries = append(entries, h)
			}
		}
	}
	out := deploy.ReconcileHooks(".", deploy.HookRequest{
		Entries:  entries,
		Keep:     func(_, source string) bool { return !removed[source] && !refreshed[source] },
		Recorded: lock.HookConfigs,
		Whole:    whole.files,
	})
	lock.HookConfigs = out.Recorded
	whole.putBack(lock, out.Blocked)
	if err := gitops.Stopped(); err != nil {
		return out, err
	}
	for _, d := range out.Diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	return out, out.Err
}

func printUninstallDryRunHooks(lock *lockfile.Lockfile, key string) {
	if lock == nil {
		return
	}
	for _, config := range slices.Sorted(maps.Keys(lock.HookConfigs)) {
		if lock.HookConfigs[config][key] != "" {
			ux.Info(os.Stdout, "  - the hooks of %s from %s", key, config)
		}
	}
}

func installBundleHooks(lock *lockfile.Lockfile, result *localbundle.IntegrateResult, targets []string) (*lockfile.Lockfile, *deploy.HookOutcome) {
	marker := deploy.BundleHookSource + result.Slug
	project := deploy.ProjectHookSource(".", func(key string) bool { return lock.FindByKey(key) != nil })
	whole := writtenHookFiles(lock, project)
	other := map[string]string{}
	for config := range whole {
		if target, _ := deploy.HookConfigTarget(config); !slices.Contains(targets, target) {
			delete(whole, config)
			other[config] = "no target of this install"
		}
	}
	for config, files := range whole {
		for i, f := range files {
			if f.Source == project && result.Raw[f.Hash] {
				whole[config][i].Source = deploy.BundleHookSource
			}
		}
	}
	out := deploy.ReconcileHooks(".", deploy.HookRequest{
		Entries: result.Hooks,
		Keep: func(target, source string) bool {
			return source != marker && source != deploy.BundleHookSource || !slices.Contains(targets, target)
		},
		Recorded: lock.HookConfigs,
		Whole:    whole,
	})
	maps.Copy(other, out.Blocked)
	next := withoutHookFiles(lock, other)
	next.HookConfigs = out.Recorded
	if gitops.Stopped() != nil {
		return next, out
	}
	for _, d := range out.Diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	return next, out
}
