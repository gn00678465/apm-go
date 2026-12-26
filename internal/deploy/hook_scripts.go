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
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/apm-go/apm/internal/archive"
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
	scripts []hookScript
	notes   []string
	err     error
}

const pluginRootToken = `\$\{(?:CLAUDE_PLUGIN_ROOT|CURSOR_PLUGIN_ROOT|KIRO_PLUGIN_ROOT|PLUGIN_ROOT)\}`

const pluginRootPath = `[\\/](?:\\[ \t;&|<>()]|[^\s"';&|<>()])+`

var (
	splitQuoteRe     = regexp.MustCompile(`"(` + pluginRootToken + `)"(` + pluginRootPath + `)|'(` + pluginRootToken + `)'(` + pluginRootPath + `)`)
	pluginRootPathRe = regexp.MustCompile(pluginRootToken + `(` + pluginRootPath + `)`)
	pluginRootRefRe  = regexp.MustCompile(pluginRootToken + `[^\s"']*`)
	shellEscapeRe    = regexp.MustCompile(`\\([ \t;&|<>()])`)
	powershellRe     = regexp.MustCompile(`(?i)^\s*(?:powershell|pwsh)(?:\.exe)?(?:\s|$)`)
)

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
	out := r.commands(raw, "")
	if nested, ok := raw.vals["hooks"].([]any); ok {
		handlers := make([]any, len(nested))
		for i, item := range nested {
			handlers[i] = item
			if handler, ok := item.(*orderedObject); ok {
				shell, _ := handler.vals["shell"].(string)
				handlers[i] = r.commands(handler, cmp.Or(shell, "sh"))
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

func (r *hookRewriter) commands(raw *orderedObject, shell string) *orderedObject {
	out := newOrderedObject()
	for _, key := range raw.keys {
		value := raw.vals[key]
		if command, ok := value.(string); ok && slices.Contains(hookCommandKeys, key) {
			source := key
			if key == "command" {
				source = shell
			}
			value = r.command(command, source)
		}
		out.set(key, value)
	}
	return out
}

func (r *hookRewriter) command(command, shell string) string {
	command = splitQuoteRe.ReplaceAllStringFunc(command, func(m string) string {
		end := strings.IndexByte(m, '}') + 1
		return `"` + m[1:end] + m[end+1:] + `"`
	})
	powershell := shell == "powershell" || powershellRe.MatchString(command)

	handled := map[string]bool{}
	command = r.replace(command, pluginRootPathRe.FindAllStringSubmatchIndex(command, -1), powershell, func(m []int) (string, bool) {
		ref, rel := command[m[0]:m[1]], shellEscapeRe.ReplaceAllString(command[m[2]:m[3]], "$1")
		handled[ref] = true
		return r.resolve(ref, strings.TrimLeft(strings.ReplaceAll(rel, `\`, "/"), "/"), []string{"."})
	})
	for _, ref := range pluginRootRefRe.FindAllString(command, -1) {
		if handled[ref] {
			continue
		}
		if i := strings.Index(command, ref) + len(ref); i < len(command) && (command[i] == '"' || command[i] == '\'') && i+1 < len(command) && strings.ContainsRune(`\/`, rune(command[i+1])) || strings.ContainsAny(ref, `\/`) {
			r.note("Unresolved plugin-root reference in a hook: %s. Ensure the quote marks match and wrap the complete reference and path in balanced double quotes.", ref)
		} else {
			r.note("A plugin-root reference in a hook has no path: %s. Add a package-relative path after the token, or remove the token if no package file is needed.", ref)
		}
	}
	return r.replace(command, relativeRefs(command), powershell, func(m []int) (string, bool) {
		ref := command[m[0]:m[1]]
		return r.resolve(ref, strings.ReplaceAll(ref[2:], `\`, "/"), r.dirs)
	})
}

func relativeRefs(command string) [][]int {
	var out [][]int
	for i := 0; i+2 < len(command); i++ {
		if command[i] != '.' || command[i+1] != '/' && command[i+1] != '\\' || i > 0 && (command[i-1] == '.' || command[i-1] == '$') {
			continue
		}
		end := strings.IndexFunc(command[i+2:], func(c rune) bool { return unicode.IsSpace(c) || c == '"' || c == '\'' })
		if end < 0 {
			end = len(command) - i - 2
		}
		if end > 0 {
			out = append(out, []int{i, i + 2 + end})
			i += 1 + end
		}
	}
	return out
}

func (r *hookRewriter) replace(command string, matches [][]int, powershell bool, resolve func(m []int) (string, bool)) string {
	var out strings.Builder
	last := 0
	for _, m := range matches {
		dest, ok := resolve(m)
		if !ok {
			continue
		}
		quoted := m[0] > 0 && m[1] < len(command) && strings.IndexByte(`"'`, command[m[0]-1]) >= 0 && command[m[1]] == command[m[0]-1]
		out.WriteString(command[last:m[0]])
		out.WriteString(r.reference(dest, quoted, powershell))
		last = m[1]
	}
	out.WriteString(command[last:])
	return out.String()
}

func (r *hookRewriter) reference(dest string, quoted, powershell bool) string {
	switch {
	case r.target == "antigravity":
		return "./" + strings.TrimPrefix(dest, r.runsIn)
	case r.target != "claude":
		return dest
	case strings.ContainsAny(dest, "$`"):
		r.err = errors.New("the path of a script holds a shell expansion character")
		return dest
	case powershell:
		return "$env:CLAUDE_PROJECT_DIR/" + dest
	case quoted:
		return "${CLAUDE_PROJECT_DIR}/" + dest
	}
	return `"${CLAUDE_PROJECT_DIR}/` + dest + `"`
}

func (r *hookRewriter) resolve(ref, rel string, dirs []string) (dest string, ok bool) {
	missing, escapes := "", true
	for _, dir := range dirs {
		inPackage := path.Join(dir, rel)
		if inPackage == ".." || strings.HasPrefix(inPackage, "../") || filepath.IsAbs(filepath.FromSlash(rel)) || filepath.VolumeName(filepath.FromSlash(rel)) != "" {
			continue
		}
		found, err := r.find(inPackage)
		if err != nil {
			continue
		}
		escapes = false
		info, err := os.Stat(found)
		if err != nil || !info.Mode().IsRegular() {
			missing = cmp.Or(missing, inPackage)
			continue
		}
		below := path.Clean(rel)
		if strings.HasPrefix(below, "../") {
			below = inPackage
		}
		dest = r.base + "/" + below
		if !slices.ContainsFunc(r.scripts, func(s hookScript) bool { return s.dest == dest }) {
			r.scripts = append(r.scripts, hookScript{ref: inPackage, dest: dest})
		}
		return dest, true
	}
	if escapes {
		r.note("Hook path escapes the package: %s. Keep the path inside the package.", ref)
	} else {
		r.note("Hook script not found in the package: %s", missing)
	}
	return "", false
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
	seen := map[string]bool{}
	add := func(rel, dest string) error {
		if seen[dest] {
			return nil
		}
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
		seen[dest] = true
		out = append(out, HookFile{Rel: dest, Data: data, Mode: info.Mode().Perm() | 0o600})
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
		if dest := root.to + "/package.json"; node && r.target != "copilot" && !seen[dest] {
			seen[dest] = true
			out = append(out, HookFile{Rel: dest, Data: []byte("{\n  \"type\": \"" + r.moduleType(root.from) + "\"\n}\n"), Mode: 0o644})
		}
	}
	return out, nil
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

func (r *hookRewriter) deploy(p Primitive, deployDir string) (written []string, taken string, err error) {
	files, err := r.files()
	if err != nil {
		return nil, "", err
	}
	return placeHookFiles(p, files, deployDir)
}

type hookFileOwner struct {
	depKey string
	data   []byte
}

func placeHookFiles(p Primitive, files []HookFile, deployDir string) (written []string, taken string, err error) {
	placed := make([]placement, len(files))
	for i, f := range files {
		if err := CheckDeployWrite(deployDir, f.Rel); err != nil {
			return nil, "", err
		}
		if owner, ok := activeDeployMode.hookFiles[f.Rel]; ok && owner.depKey != p.DepKey {
			if !bytes.Equal(owner.data, f.Data) {
				return nil, fmt.Sprintf("%s holds a script of %s, whose directory has the same name; give one of the packages an alias in apm.yml", f.Rel, cmp.Or(owner.depKey, "the project")), nil
			}
			placed[i] = placeSkip
			continue
		}
		if placed[i] = activeDeployMode.unmanaged.file(p.DepKey, f.Rel, f.Data); placed[i] == placeSkip {
			return nil, fmt.Sprintf("%s is a file of yours with other content; run 'apm-go install --force' to overwrite it", f.Rel), nil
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
		if _, ok := activeDeployMode.hookFiles[f.Rel]; ok {
			continue
		}
		if activeDeployMode.hookFiles != nil {
			activeDeployMode.hookFiles[f.Rel] = hookFileOwner{p.DepKey, f.Data}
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
