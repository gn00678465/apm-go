package deploy

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

func IsBundleHookFile(rel string) bool {
	lower := strings.ToLower(rel)
	return lower == "hooks.json" || strings.ToLower(path.Dir(rel)) == "hooks" && path.Ext(lower) == ".json"
}

func HasHookConfig(target string) bool {
	_, ok := hookConfigOf(target)
	return ok
}

func BundleHookEntries(bundleDir, slug, target, rel string, data []byte) (entries []HookEntry, diags []string) {
	c, _ := hookConfigOf(target)
	source := BundleHookSource + slug
	p := Primitive{Type: TypeHooks, Name: strings.TrimSuffix(path.Base(rel), path.Ext(rel)), DepKey: source,
		Origin: filepath.Join(bundleDir, filepath.FromSlash(rel)), PackageDir: bundleDir}
	entries, diags, err := c.entriesOf(p, source, data)
	if err != nil {
		return nil, []string{fmt.Sprintf("Skipped %s hook %s: %v.", target, rel, err)}
	}
	return entries, diags
}

func CopilotHook(src []byte) ([]byte, error) { return copilotHookBytes(src) }
