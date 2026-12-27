package deploy

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const stagedHooksDir = ".apm/hooks"

func stagePluginHooks(t sourceTree, m *pluginManifest) ([]Primitive, error) {
	staged := map[string]Primitive{}
	put := func(name, src, dir string, inline []byte) {
		if n := extractHookName(name); n != "" {
			staged[name] = Primitive{Name: n, Type: TypeHooks, Source: t.source(), DepKey: t.depKey, SrcPath: src, HookDir: dir, Inline: inline, Origin: t.logical(stagedHooksDir + "/" + name)}
		}
	}
	if err := eachFlatFile(t, stagedHooksDir, extractHookName, func(name, src string) { put(name, src, stagedHooksDir, nil) }); err != nil {
		return nil, err
	}
	declared := bytes.TrimSpace(m.Hooks)
	var file string
	switch {
	case len(declared) > 0 && declared[0] == '{':
		put("hooks.json", "", stagedHooksDir, declared)
	case json.Unmarshal(declared, &file) == nil && file != "" && isPluginFile(t.dir, file):
		abs, _ := resolvePluginPath(t.dir, file)
		put("hooks.json", abs, stagedHooksDir, nil)
	default:
		for _, rel := range componentPaths(m.Hooks, "hooks") {
			files, isDir := pluginSourceFiles(t.dir, rel)
			for _, f := range files {
				if isDir {
					put(filepath.Base(f), f, filepath.ToSlash(filepath.Clean(rel)), nil)
				}
			}
		}
	}
	var out []Primitive
	for _, name := range slices.Sorted(maps.Keys(staged)) {
		out = append(out, staged[name])
	}
	return out, nil
}

func isPluginFile(dir, rel string) bool {
	abs, ok := resolvePluginPath(dir, rel)
	if !ok {
		return false
	}
	info, err := os.Stat(abs)
	return err == nil && info.Mode().IsRegular()
}

func stagedHooksFirst(prims, plugin []Primitive) []Primitive {
	stems := map[string]bool{}
	for _, p := range plugin {
		if p.Type == TypeHooks {
			stems[strings.ToLower(p.Name)] = true
		}
	}
	return slices.DeleteFunc(prims, func(p Primitive) bool { return p.Type == TypeHooks && stems[strings.ToLower(p.Name)] })
}
