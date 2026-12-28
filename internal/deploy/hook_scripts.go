package deploy

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/lockfile"
)

type HookFile struct {
	Rel  string
	Data []byte
	Mode os.FileMode
}

type hookScript struct {
	ref, dest string
}

type hookRewriter struct {
	target  string
	pkg     string
	base    string
	root    string
	runsIn  string
	dirs    []string
	whole   bool
	apart   bool
	clash   string
	scripts []hookScript
	notes   []string
}

func newHookRewriter(target string, p Primitive) *hookRewriter {
	r := &hookRewriter{target: target, pkg: hookPackageOf(p), root: p.PackageDir, whole: p.DepKey != "" && !isBundleHook(p)}
	if p.DepKey == "" {
		r.root = activeDeployMode.projectDir
	}
	switch {
	case target == "copilot":
		r.base = ".github/hooks/scripts/" + r.pkg
	case target == "antigravity" && p.DepKey != "" && !isBundleHook(p):
		r.runsIn = antigravityBundleDir(p.DepKey) + "/"
		r.base = r.runsIn + "hooks"
	case target == "antigravity":
		r.runsIn = ".agents/"
		r.base = ".agents/hooks/" + r.pkg
	default:
		r.base = "." + target + "/hooks/" + r.pkg
	}
	dir := p.HookDir
	if dir == "" {
		if rel, err := filepath.Rel(r.root, filepath.Dir(p.origin())); err == nil {
			dir = filepath.ToSlash(rel)
		}
	}
	r.dirs = []string{dir, "."}
	if isBundleHook(p) {
		r.dirs = append(r.dirs, "hooks")
	}
	return r
}

func hookPackageOf(p Primitive) string {
	switch {
	case isBundleHook(p):
		return cmp.Or(strings.TrimPrefix(p.DepKey, BundleHookSource), "local-bundle")
	case p.DepKey != "":
		return filepath.Base(p.PackageDir)
	}
	return cmp.Or(activeDeployMode.hookPackage, localHookPackage)
}

func isBundleHook(p Primitive) bool { return strings.HasPrefix(p.DepKey, BundleHookSource) }

func (r *hookRewriter) note(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(r.notes, text) {
		r.notes = append(r.notes, text)
	}
}

func (r *hookRewriter) entry(raw *orderedObject) *orderedObject {
	if r == nil {
		return raw
	}
	out := r.commands(raw)
	if nested, ok := raw.vals["hooks"].([]any); ok {
		handlers := make([]any, len(nested))
		for i, item := range nested {
			handlers[i] = item
			if handler, ok := item.(*orderedObject); ok {
				handlers[i] = r.commands(handler)
			}
		}
		out.set("hooks", handlers)
	}
	return out
}

func (r *hookRewriter) document(doc *orderedObject) {
	events := doc.vals["hooks"].(*orderedObject)
	for _, name := range events.keys {
		entries, _ := events.vals[name].([]any)
		for i, item := range entries {
			if raw, ok := item.(*orderedObject); ok {
				entries[i] = r.entry(raw)
			}
		}
	}
}

func (r *hookRewriter) commands(raw *orderedObject) *orderedObject {
	out := newOrderedObject()
	shell, _ := raw.vals["shell"].(string)
	args, direct := stringsOf(raw.vals["args"])
	for _, key := range raw.keys {
		value := raw.vals[key]
		command, ok := value.(string)
		switch {
		case key == "args" && direct:
			value = args
		case !ok || !slices.Contains(hookCommandKeys, key):
		case direct && key == "command":
			words := r.arguments(append([]string{command}, args...))
			value, args = words[0], words[1:]
		case key == "powershell" || shell == "powershell" && (key == "command" || slices.Contains(windowsCommandKeys, key)):
			value = r.rewrite(command, powershell)
		case slices.Contains(windowsCommandKeys, key):
			value = r.rewrite(command, cmdShell)
		default:
			value = r.rewrite(command, posixShell)
		}
		out.set(key, value)
	}
	if direct {
		list := make([]any, len(args))
		for i, arg := range args {
			list[i] = arg
		}
		out.set("args", list)
	}
	return out
}

func stringsOf(value any) ([]string, bool) {
	list, ok := value.([]any)
	out := make([]string, len(list))
	for i, item := range list {
		text, isText := item.(string)
		out[i], ok = text, ok && isText
	}
	return out, ok
}

func (r *hookRewriter) lookup(rel string, dirs []string) (script hookScript, missing string, ok bool) {
	rel = strings.TrimLeft(strings.ReplaceAll(rel, `\`, "/"), "/")
	for _, dir := range dirs {
		inPackage := path.Join(dir, rel)
		if inPackage == ".." || strings.HasPrefix(inPackage, "../") || filepath.VolumeName(filepath.FromSlash(rel)) != "" {
			continue
		}
		found, err := r.find(inPackage)
		var link *archive.SymlinkError
		if errors.As(err, &link) && link.Target == "" {
			missing = cmp.Or(missing, inPackage)
		}
		if err != nil {
			continue
		}
		info, err := os.Stat(found)
		if err != nil || !info.Mode().IsRegular() {
			missing = cmp.Or(missing, inPackage)
			continue
		}
		below := path.Clean(rel)
		if r.apart || strings.HasPrefix(below, "../") {
			below = inPackage
		}
		return hookScript{ref: inPackage, dest: r.base + "/" + below}, "", true
	}
	return hookScript{}, missing, false
}

func (r *hookRewriter) find(rel string) (string, error) {
	found, err := archive.ResolveIn(r.root, rel)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.root, filepath.FromSlash(found)), nil
}

func (r *hookRewriter) files() ([]HookFile, error) {
	var out []HookFile
	seen := map[string]HookFile{}
	put := func(f HookFile) {
		if before, ok := seen[hookPlace(f.Rel)]; !ok {
			seen[hookPlace(f.Rel)] = f
			out = append(out, f)
		} else if before.Rel != f.Rel || !bytes.Equal(before.Data, f.Data) {
			r.clash = f.Rel
		}
	}
	add := func(rel, dest string) error {
		abs, err := r.find(rel)
		if err != nil {
			return err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return err
		}
		put(HookFile{Rel: dest, Data: data, Mode: info.Mode().Perm() | 0o600})
		return nil
	}
	for _, s := range r.scripts {
		if r.target == "copilot" && strings.EqualFold(path.Ext(s.ref), ".json") {
			r.note("%s is not copied for copilot, which reads every .json file below .github/hooks as a hook", s.ref)
			continue
		}
		if err := add(s.ref, s.dest); err != nil {
			return nil, err
		}
	}
	type pair struct{ from, to string }
	var roots []pair
	for _, s := range r.scripts {
		from := r.sourceRoot(s.ref)
		below := strings.TrimPrefix(s.ref, from+"/")
		if from == "." {
			below = s.ref
		}
		if to, ok := strings.CutSuffix(s.dest, "/"+below); ok && !slices.Contains(roots, pair{from, to}) && (from != "." || r.whole) {
			roots = append(roots, pair{from, to})
		}
	}
	for _, root := range roots {
		node := false
		for _, s := range r.scripts {
			node = node || strings.HasPrefix(s.dest, root.to+"/") && isNodeScript(s.dest)
		}
		companions, err := r.companions(root.from)
		if err != nil {
			return nil, err
		}
		for _, rel := range companions {
			node = node || isNodeScript(rel)
			if err := add(rel, path.Join(root.to, strings.TrimPrefix(rel, root.from+"/"))); err != nil {
				return nil, err
			}
		}
		if dest := root.to + "/package.json"; node && r.target != "copilot" && !r.names(dest) {
			put(HookFile{Rel: dest, Data: []byte("{\n  \"type\": \"" + r.moduleType(root.from) + "\"\n}\n"), Mode: 0o644})
		}
	}
	return out, nil
}

func hookPlace(rel string) string { return strings.ToLower(rel) }

func (r *hookRewriter) names(dest string) bool {
	return slices.ContainsFunc(r.scripts, func(s hookScript) bool { return s.dest == dest })
}

func (r *hookRewriter) sourceRoot(ref string) string {
	for _, dir := range []string{r.dirs[0], "hooks", ".apm/hooks"} {
		if dir != "." && strings.HasPrefix(ref, dir+"/") {
			return dir
		}
	}
	return path.Dir(ref)
}

func (r *hookRewriter) companions(from string) ([]string, error) {
	start, err := r.find(from)
	if err != nil {
		return nil, err
	}
	var out []string
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		below, err := filepath.Rel(start, p)
		if err != nil {
			return err
		}
		rel := path.Join(from, filepath.ToSlash(below))
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || from == "." && name == "apm_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && name != "package.json" && name != ".apm-pin" && name != ".git" && !isHookDescriptor(from, rel) &&
			(r.target != "copilot" || !strings.EqualFold(path.Ext(name), ".json")) {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

func isHookDescriptor(root, rel string) bool {
	dir, name := path.Dir(rel), strings.ToLower(path.Base(rel))
	stem, isJSON := strings.CutSuffix(name, ".json")
	if !isJSON {
		return false
	}
	return dir == "hooks" || dir == ".apm/hooks" ||
		dir == root && (stem == "hooks" || strings.HasPrefix(stem, "hooks-") || strings.HasSuffix(stem, "-hooks"))
}

func isNodeScript(name string) bool {
	return slices.Contains([]string{".js", ".mjs", ".cjs", ".ts"}, strings.ToLower(path.Ext(name)))
}

func (r *hookRewriter) moduleType(dir string) string {
	for ; ; dir = path.Dir(dir) {
		abs, err := r.find(path.Join(dir, "package.json"))
		if err != nil {
			return "commonjs"
		}
		data, err := os.ReadFile(abs)
		if err == nil {
			var doc struct{ Type any }
			if json.Unmarshal(data, &doc) == nil && doc.Type == "module" {
				return "module"
			}
			return "commonjs"
		}
		if dir == "." || dir == "/" {
			return "commonjs"
		}
	}
}

type rewrittenHook struct {
	scripts *hookRewriter
	files   []HookFile
	skipped error
	err     error
}

func rewriteHook(target string, p Primitive, placed map[string]hookFileOwner, rewrite func(scripts *hookRewriter) error) rewrittenHook {
	var out rewrittenHook
	for _, apart := range []bool{false, true} {
		r := newHookRewriter(target, p)
		r.apart = apart
		out = rewrittenHook{scripts: r}
		if out.skipped = rewrite(r); out.skipped != nil {
			return out
		}
		if out.files, out.err = r.files(); out.err != nil {
			return out
		}
		for _, f := range out.files {
			if owner, ok := placed[hookPlace(f.Rel)]; ok && owner.depKey == p.DepKey && (owner.rel != f.Rel || !bytes.Equal(owner.data, f.Data)) {
				r.clash = f.Rel
			}
		}
		if r.clash == "" {
			return out
		}
		out.skipped = fmt.Errorf("two of its files would go to %s", r.clash)
	}
	return out
}

type hookFileOwner struct {
	depKey, rel string
	data        []byte
}

func placeHookFiles(p Primitive, files []HookFile, deployDir string) (written []string, taken string, err error) {
	placed := make([]placement, len(files))
	for i, f := range files {
		if err := CheckDeployWrite(deployDir, f.Rel); err != nil {
			return nil, "", err
		}
		if owner, ok := activeDeployMode.hookFiles[hookPlace(f.Rel)]; ok && owner.depKey != p.DepKey {
			if owner.rel != f.Rel || !bytes.Equal(owner.data, f.Data) {
				return nil, fmt.Sprintf("%s holds a script of %s, whose directory has the same name; give one of the packages an alias in apm.yml.", f.Rel, cmp.Or(owner.depKey, "the project")), nil
			}
			placed[i] = placeSkip
			continue
		}
		if placed[i] = activeDeployMode.unmanaged.file(p.DepKey, f.Rel, f.Data); placed[i] == placeSkip {
			return nil, fmt.Sprintf("%s is a file of yours with other content; run 'apm-go install --force' to overwrite it.%s", f.Rel, lockfile.InstallInCINote("apm-go install --force")), nil
		}
	}
	for i, f := range files {
		if placed[i] == placeSkip {
			continue
		}
		if placed[i] != placeAdopt {
			if err := writeHookFile(deployDir, f); err != nil {
				return nil, "", err
			}
		}
		if _, ok := activeDeployMode.hookFiles[hookPlace(f.Rel)]; ok {
			continue
		}
		if activeDeployMode.hookFiles != nil {
			activeDeployMode.hookFiles[hookPlace(f.Rel)] = hookFileOwner{p.DepKey, f.Rel, f.Data}
		}
		written = append(written, f.Rel)
	}
	return written, "", nil
}

func writeHookFile(root string, f HookFile) error {
	if err := writeDeployed(root, f.Rel, f.Data, f.Mode); err != nil {
		return err
	}
	abs := filepath.Join(root, filepath.FromSlash(f.Rel))
	if err := os.Chmod(abs, f.Mode); err != nil {
		if info, statErr := os.Stat(abs); statErr != nil || info.Mode().Perm() != f.Mode.Perm() {
			return &WriteError{f.Rel, err}
		}
	}
	return nil
}

func (p Primitive) hookSource() ([]byte, error) {
	if p.Inline != nil {
		return p.Inline, nil
	}
	return os.ReadFile(p.SrcPath)
}
