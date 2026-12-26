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

type BundleHook struct {
	Source  []byte
	Entries []HookEntry
	Files   []HookFile
	Diags   []string
}

func ReadBundleHook(bundleDir, slug, target, rel string, data []byte) *BundleHook {
	p := Primitive{Type: TypeHooks, Name: strings.TrimSuffix(path.Base(rel), path.Ext(rel)), DepKey: BundleHookSource + slug,
		Origin: filepath.Join(bundleDir, filepath.FromSlash(rel)), PackageDir: bundleDir}
	out := &BundleHook{Source: data}
	c, shared := hookConfigOf(target)
	if !shared && target != "copilot" {
		out.Diags = []string{fmt.Sprintf("the bundle's hooks are not installed for %s, which reads no hook file", target)}
		return out
	}
	if len(routeHooks(target, []Primitive{p}, func(Primitive, string) {})) == 0 {
		return out
	}
	scripts := newHookRewriter(target, p)
	var native []byte
	var err error
	if shared {
		out.Entries, out.Diags, err = c.entriesOf(p, p.DepKey, data, scripts)
	} else {
		native, err = copilotHookBytes(data, scripts)
	}
	if err == nil {
		err = scripts.err
	}
	if err == nil {
		out.Files, err = scripts.files()
	}
	out.Diags = append(out.Diags, scripts.notes...)
	if err != nil {
		out.Entries, out.Files = nil, nil
		out.Diags = append(out.Diags, fmt.Sprintf("Skipped %s hook %s: %v.", target, rel, err))
		return out
	}
	if !shared {
		out.Files = append(out.Files, HookFile{Rel: ".github/hooks/" + scripts.pkg + "-" + path.Base(rel), Data: native, Mode: 0o644})
	}
	return out
}
