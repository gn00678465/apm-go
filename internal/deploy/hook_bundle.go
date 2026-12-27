package deploy

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"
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
	Rel     string
	Source  []byte
	Entries []HookEntry
	Files   []HookFile
	Diags   []string
}

func ReadBundleHooks(bundleDir, slug, target string, hooks []*BundleHook) {
	c, shared := hookConfigOf(target)
	placed := map[string]hookFileOwner{}
	primitives := make([]Primitive, len(hooks))
	for i, h := range hooks {
		primitives[i] = Primitive{Type: TypeHooks, Name: strings.TrimSuffix(path.Base(h.Rel), path.Ext(h.Rel)), DepKey: BundleHookSource + slug,
			Origin: filepath.Join(bundleDir, filepath.FromSlash(h.Rel)), PackageDir: bundleDir}
	}
	at := func(p Primitive) *BundleHook {
		return hooks[slices.IndexFunc(primitives, func(q Primitive) bool { return q.Origin == p.Origin })]
	}
	if !shared && target != "copilot" {
		for _, h := range hooks {
			h.Diags = []string{fmt.Sprintf("the bundle's hooks are not installed for %s, which reads no hook file", target)}
		}
		return
	}
	for _, p := range routeHooks(target, primitives, func(p Primitive, text string) { at(p).Diags = append(at(p).Diags, text) }) {
		at(p).read(c, shared, p, target, placed)
	}
}

func (h *BundleHook) read(c hookConfig, shared bool, p Primitive, target string, placed map[string]hookFileOwner) {
	var entries []HookEntry
	var warnings []string
	var native []byte
	hook := rewriteHook(target, p, placed, func(scripts *hookRewriter) (err error) {
		if shared {
			entries, warnings, err = c.entriesOf(p, p.DepKey, h.Source, scripts)
		} else {
			native, err = copilotHookBytes(h.Source, scripts)
		}
		return err
	})
	h.Diags = slices.Concat(h.Diags, warnings, hook.scripts.notes)
	if err := cmp.Or(hook.skipped, hook.err); err != nil {
		h.Diags = append(h.Diags, fmt.Sprintf("Skipped %s hook %s: %v.", target, h.Rel, err))
		return
	}
	for _, f := range hook.files {
		placed[hookPlace(f.Rel)] = hookFileOwner{p.DepKey, f.Rel, f.Data}
	}
	h.Entries, h.Files = entries, hook.files
	if !shared {
		h.Files = append(h.Files, HookFile{Rel: ".github/hooks/" + hook.scripts.pkg + "-" + path.Base(h.Rel), Data: native, Mode: 0o644})
	}
}
