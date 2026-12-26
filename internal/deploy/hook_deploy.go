package deploy

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
)

func ProjectHookSource(projectDir string, isDependency func(key string) bool) string {
	name := projectHookPackage(projectDir)
	if own := localHookSource + "/" + name; name != "" && name != localHookPackage && !isDependency(own) {
		return own
	}
	return localHookSource
}

const localHookSource = "_local"

const BundleHookSource = "local-bundle::"

func usesHookConfig(target string, p Primitive) bool {
	_, ok := hookConfigOf(target)
	return ok && p.Type == TypeHooks
}

type hookNote func(p Primitive, text string)

func planHooks(target string, winners []Primitive, projectSource, deployDir string, note hookNote, failed func(p Primitive, err error), record func(depKey string, files []string)) []HookEntry {
	c, ok := hookConfigOf(target)
	if !ok {
		return nil
	}
	hooks := slices.DeleteFunc(slices.Clone(winners), func(p Primitive) bool { return p.Type != TypeHooks })
	slices.SortStableFunc(hooks, func(a, b Primitive) int {
		return boolOrder(a.DepKey == "", b.DepKey == "")
	})
	var out []HookEntry
	for _, p := range hooks {
		data, err := p.hookSource()
		if err != nil {
			failed(p, err)
			continue
		}
		var entries []HookEntry
		var warnings []string
		hook := rewriteHook(target, p, activeDeployMode.hookFiles, func(scripts *hookRewriter) (err error) {
			entries, warnings, err = c.entriesOf(p, cmp.Or(p.DepKey, projectSource), data, scripts)
			return err
		})
		if hook.skipped != nil {
			note(p, fmt.Sprintf("Skipped %s hook %s: %v.", target, hookFileName(p), hook.skipped))
			continue
		}
		for _, w := range slices.Concat(warnings, hook.scripts.notes) {
			note(p, w)
		}
		if hook.err != nil {
			failed(p, hook.err)
			continue
		}
		written, taken, err := placeHookFiles(p, hook.files, deployDir)
		record(p.DepKey, written)
		if err != nil {
			failed(p, err)
			continue
		}
		if taken != "" {
			note(p, fmt.Sprintf("Skipped %s hook %s: %s.", target, hookFileName(p), taken))
			continue
		}
		out = append(out, entries...)
	}
	return uniqueHookEntries(out)
}

func (r *DeployResult) HasHooks(depKey string) bool {
	return slices.ContainsFunc(r.Hooks, func(h HookEntry) bool { return h.DepKey == depKey })
}

func boolOrder(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func deployBundleHooks(result *DeployResult, deployDir string, record func(depKey string, files []string)) {
	var keys []string
	byDep := map[string][]int{}
	for i, h := range result.Hooks {
		if h.Target != "antigravity" || h.DepKey == "" {
			continue
		}
		if byDep[h.DepKey] == nil {
			keys = append(keys, h.DepKey)
		}
		byDep[h.DepKey] = append(byDep[h.DepKey], i)
	}
	for _, key := range keys {
		rel := path.Join(antigravityBundleDir(key), "hooks.json")
		events := newOrderedObject()
		for _, i := range byDep[key] {
			h := &result.Hooks[i]
			h.Config = rel
			list, _ := events.vals[h.Event].([]any)
			events.set(h.Event, append(list, h.entry))
		}
		written, changed, err := writeBundleHooks(key, rel, events, deployDir)
		if err != nil {
			result.Diags = append(result.Diags, fmt.Sprintf("deploy hooks to antigravity failed: %v", err))
			result.failed(key)
			continue
		}
		if written {
			record(key, []string{rel})
		}
		if changed {
			for _, i := range byDep[key] {
				result.ChangedHooks = append(result.ChangedHooks, result.Hooks[i])
			}
		}
	}
}

func writeBundleHooks(depKey, rel string, events *orderedObject, deployDir string) (written, changed bool, err error) {
	doc := newOrderedObject()
	doc.set("apm", events)
	data, err := encodeHookFile(doc)
	if err != nil {
		return false, false, err
	}
	if err := checkFileDest(rel, deployDir); err != nil {
		return false, false, err
	}
	switch activeDeployMode.unmanaged.file(depKey, rel, data) {
	case placeSkip:
		return false, false, nil
	case placeAdopt:
		return true, false, nil
	}
	abs := filepath.Join(deployDir, filepath.FromSlash(rel))
	old, readErr := os.ReadFile(abs)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return false, false, err
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return false, false, err
	}
	return true, readErr != nil || string(old) != string(data), nil
}
