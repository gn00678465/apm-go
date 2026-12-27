package localbundle

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace/build"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/rootfs"
)

type IntegrateResult struct {
	Files        []string
	Hashes       map[string]string
	Staged       []string
	StagedHashes map[string]string
	Diags        []string
	Kept         []string
	Slug         string
	Hooks        []deploy.HookEntry
	ChangedHooks []deploy.HookEntry
	CopilotHooks []string
	hookFiles    map[string][]byte
	Raw          map[string]bool
	Unfinished   error
}

type Options struct {
	Recorded   map[string]string
	Staged     map[string]string
	Deployed   map[string]string
	HookOwners map[string]string
	ModuleDirs map[string]bool
	Force      bool
}

type targetRouting struct {
	RootDir    string
	SkillsRoot string
}

var targetRoutingTable = map[string]targetRouting{
	"claude":       {RootDir: ".claude"},
	"copilot":      {RootDir: ".github", SkillsRoot: ".agents"},
	"codex":        {RootDir: ".codex", SkillsRoot: ".agents"},
	"opencode":     {RootDir: ".opencode", SkillsRoot: ".agents"},
	"antigravity":  {RootDir: ".agents"},
	"agent-skills": {RootDir: ".agents"},
}

func IntegrateLocalBundle(bundleDir string, meta *bundle.PackMetadata, targets []string, projectDir string, opts Options) (*IntegrateResult, error) {
	projectRW, err := rootfs.OpenRootWriter(projectDir)
	if err != nil {
		return nil, err
	}
	defer projectRW.Close()

	result := &IntegrateResult{Hashes: map[string]string{}, StagedHashes: map[string]string{}, Raw: map[string]bool{}, hookFiles: map[string][]byte{}}
	if len(targets) == 0 {
		return result, nil
	}

	relKeys := bundleDeployFileRels(bundleDir, meta)
	slug := bundleSlug(bundleDir)
	result.Slug = slug
	taken := opts.packageIn(projectDir, slug)

	mcpPrims, mcpDiags := collectBundleMCPPrimitives(bundleDir)
	result.Diags = append(result.Diags, mcpDiags...)

	for _, target := range targets {
		routing, ok := targetRoutingTable[target]
		if !ok {
			continue
		}
		hooks, err := readBundleHooks(bundleDir, slug, target, relKeys)
		if err != nil {
			result.Unfinished = err
			return result.sorted(), nil
		}
		for _, rel := range relKeys {
			if taken != "" && stagingTargets[target] && strings.HasPrefix(rel, bundleInstructionsDir) {
				result.diag(takenDirDiag(slug, taken, StagingTargets(targets)))
				continue
			}
			if isBundleHookPart(rel) {
				if hook := hooks[rel]; hook != nil {
					result.hookFiles[rel] = hook.Source
				}
				if err := integrateBundleHook(hooks[rel], target, projectDir, projectRW, opts, result); err != nil {
					result.Unfinished = err
					return result.sorted(), nil
				}
				continue
			}
			if err := deployBundleFile(bundleDir, rel, routing, target, slug, projectDir, projectRW, opts, result); err != nil {
				result.Unfinished = err
				return result.sorted(), nil
			}
		}
	}

	if len(mcpPrims) > 0 {
		handled := false
		for _, target := range targets {
			added, err := deploy.AddMCPServers(projectDir, target, mcpPrims, opts.Force)
			if added == nil {
				continue
			}
			result.Diags = append(result.Diags, added.Diags...)
			if err != nil {
				result.Diags = append(result.Diags, fmt.Sprintf("write mcp config for %s failed: %v", target, err))
				continue
			}
			handled = true
			if added.File == "" {
				continue
			}
			mcpBytes, err := projectRW.ReadFile(added.File)
			if err != nil {
				result.Unfinished = fmt.Errorf("hash mcp file %s: %w", added.File, err)
				return result.sorted(), nil
			}
			result.Hashes[added.File] = lockfile.HashBytes(lockfile.CanonicalDeployedBytes(mcpBytes))
		}
		if !handled {
			result.Diags = append(result.Diags, fmt.Sprintf(
				"bundle .mcp.json declared %d server(s); no MCP config changes for the resolved target(s)", len(mcpPrims)))
		}
	}

	return result.sorted(), nil
}

func (r *IntegrateResult) sorted() *IntegrateResult {
	r.Files = slices.Sorted(maps.Keys(r.Hashes))
	r.Staged = slices.Sorted(maps.Keys(r.StagedHashes))
	return r
}

func DeployPaths(bundleDir string, meta *bundle.PackMetadata, projectDir string, opts Options) map[string]bool {
	paths := map[string]bool{}
	slug := bundleSlug(bundleDir)
	taken := opts.packageIn(projectDir, slug)
	rels := bundleDeployFileRels(bundleDir, meta)
	for target, routing := range targetRoutingTable {
		if hooks, err := readBundleHooks(bundleDir, slug, target, rels); err == nil {
			for _, hook := range hooks {
				for _, f := range hook.Files {
					paths[f.Rel] = true
				}
			}
		}
		for _, rel := range rels {
			if isBundleHookPart(rel) {
				continue
			}
			if dest, refusal := routing.dest(target, slug, rel); refusal == "" && !(dest.staged && taken != "") {
				paths[path.Join(dest.root, dest.rel)] = true
			}
		}
	}
	return paths
}

func (r targetRouting) dest(target, slug, rel string) (dest bundleDest, refusal string) {
	root := r.RootDir
	if strings.HasPrefix(rel, "skills/") && r.SkillsRoot != "" {
		root = r.SkillsRoot
	}
	if strings.HasPrefix(rel, bundleInstructionsDir) {
		return instructionDest(target, root, slug, rel)
	}
	if record := path.Join(root, rel); deploy.NamesMCPConfig(record) {
		return dest, fmt.Sprintf("skipped bundle file %q: %s is an MCP config file, which only the MCP servers of a bundle are written to", rel, record)
	} else if deploy.NamesHookConfig(record) {
		return dest, fmt.Sprintf("skipped bundle file %q: %s can hold hooks, which only the hook files of a bundle are written to", rel, record)
	}
	return bundleDest{root: root, rel: rel}, ""
}

func (r *IntegrateResult) installed(projectDir, record string) (hash string, ok bool) {
	if hash, ok = hashOf(projectDir, record, r.StagedHashes); ok {
		return hash, true
	}
	return hashOf(projectDir, record, r.Hashes)
}

func deployBundleFile(bundleDir, rel string, routing targetRouting, target, slug, projectDir string, projectRW *rootfs.RootWriter, opts Options, result *IntegrateResult) error {
	if !safeBundleRelPath(rel) {
		result.Diags = append(result.Diags, fmt.Sprintf("skipped unsafe bundle entry %q", rel))
		return nil
	}

	dest, refusal := routing.dest(target, slug, rel)
	if refusal != "" {
		result.diag(refusal)
		return nil
	}

	if hasReparsePointAncestor(bundleDir, rel) {
		return nil
	}

	srcPath := filepath.Join(bundleDir, filepath.FromSlash(rel))
	info, lerr := os.Lstat(srcPath)
	if lerr != nil || isSymlinkOrReparsePoint(info) || !info.Mode().IsRegular() {
		return nil
	}

	data, rerr := os.ReadFile(srcPath)
	if rerr != nil {
		return fmt.Errorf("read bundle file %s: %w", rel, rerr)
	}
	if normalized, isText := normalizedBundleText(rel, data); isText {
		data = normalized
	}
	if dest.render != nil {
		rendered, cerr := dest.render(data)
		if cerr != nil {
			result.Diags = append(result.Diags, fmt.Sprintf("skipped bundle file %s for target %q: %v", rel, target, cerr))
			return nil
		}
		data = rendered
	}
	return writeBundleFile(rel, dest, data, 0o644, target, projectDir, projectRW, opts, result)
}

func writeBundleFile(rel string, dest bundleDest, data []byte, mode os.FileMode, target, projectDir string, projectRW *rootfs.RootWriter, opts Options, result *IntegrateResult) error {
	record := path.Join(dest.root, dest.rel)
	if slices.Contains(result.Kept, record) {
		return nil
	}
	if diag := linkedSkillDiag(projectDir, record); diag != "" {
		result.keep(record, diag)
		return nil
	}
	if diag := fileInTheWayDiag(projectDir, record); diag != "" {
		result.keep(record, diag)
		return nil
	}
	if _, derr := build.EnsureWithinRoot(inProject(projectDir, dest.root), filepath.FromSlash(dest.rel)); derr != nil {
		result.keep(record, fmt.Sprintf("skipped unsafe bundle entry %q: %v", rel, derr))
		return nil
	}

	hash := lockfile.HashBytes(lockfile.CanonicalDeployedBytes(data))
	hashes, recorded := result.Hashes, opts.Recorded
	if dest.staged {
		hashes, recorded = result.StagedHashes, opts.Staged
	}
	if prior, done := result.installed(projectDir, record); done {
		if prior != hash {
			result.Diags = append(result.Diags, fmt.Sprintf("skipped bundle file %s for target %q: another file of the bundle is already at %s", rel, target, record))
		}
		return nil
	}
	switch place, diag := opts.place(projectDir, record, recorded, data); place {
	case placeKeep:
		result.keep(record, diag)
		return nil
	case placeAdopt:
		hashes[record] = hash
		return nil
	}
	rootRW, rerr := projectRW.Sub(dest.root)
	if rerr != nil {
		return rerr
	}
	defer rootRW.Close()
	if err := rootRW.WriteFileAtomicMode(dest.onDisk(projectDir), data, mode); err != nil {
		return fmt.Errorf("write bundle file %s: %w", rel, err)
	}
	hashes[record] = hash
	return nil
}

// hasReparsePointAncestor reports whether any path segment from bundleDir
// down to (and including) rel is a symlink or Windows reparse point
// (isSymlinkOrReparsePoint) -- not just rel's own leaf component, which
// os.Lstat(filepath.Join(bundleDir, rel)) alone cannot see through an
// intermediate junction.
func hasReparsePointAncestor(bundleDir, rel string) bool {
	cur := bundleDir
	for _, seg := range strings.Split(path.Clean(filepath.ToSlash(rel)), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			return false // let the caller's own Lstat/ReadFile surface this
		}
		if isSymlinkOrReparsePoint(info) {
			return true
		}
	}
	return false
}

// textBundleSuffixes is the exact set install/services.py's
// integrate_local_bundle (v0.23.1+) applies CRLF->LF text normalization to
// -- a lowercase, dot-prefixed extension match against services.py:779
// (`{".json", ".md", ".toml", ".txt", ".yaml", ".yml"}`).
var textBundleSuffixes = map[string]bool{
	".json": true, ".md": true, ".toml": true, ".txt": true, ".yaml": true, ".yml": true,
}

// normalizedBundleText returns rel's CRLF-normalized content when rel's
// extension is a text bundle suffix AND data decodes as valid UTF-8, else
// (nil, false) meaning "deploy data verbatim" -- mirrors
// _normalized_bundle_text + normalize_crlf_to_lf (install/services.py +
// utils/atomic_io.py, v0.23.1+): a bundle's markdown/JSON/TOML/YAML/txt
// files are LF-normalized on deploy so their content hash never diverges
// between a Windows-checked-out source repo (CRLF) and the consuming
// project (which always gets LF); a suffix match that fails UTF-8 decoding
// (rare, e.g. a binary file misnamed with a text extension) falls back to a
// raw byte copy, matching Python's UnicodeDecodeError fallback.
func normalizedBundleText(rel string, data []byte) ([]byte, bool) {
	if !textBundleSuffixes[strings.ToLower(path.Ext(rel))] {
		return nil, false
	}
	if !utf8.Valid(data) {
		return nil, false
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	return []byte(normalized), true
}

// bundleDeployFileRels returns the sorted, deduplicated set of bundle-
// relative paths this bundle should deploy, mirroring integrate_local_bundle's
// pack_files derivation (services.py:766-806): meta.BundleFiles's keys when
// available (already vetted for path-safety/hash-integrity by an earlier
// VerifyBundleIntegrity call whenever meta came from a HasPackMeta bundle),
// else a fallback walk of bundleDir (matching Python's fallback for an
// older/non-apm-go-produced bundle with no bundle_files manifest -- issue
// #1098's "prevents zero-deploy when an older bundle lands"), skipping any
// symlink/reparse-point entry (isSymlinkOrReparsePoint) and never descending
// into one even if it looks like a directory. Either way, apm.lock.yaml/
// plugin.json/.mcp.json are excluded CASE-INSENSITIVELY (Gate 6b's A6
// finding: an uppercase-named metadata file -- e.g. a bundle carrying
// "APM.LOCK.YAML" verbatim on an NTFS volume, which is case-preserving, not
// case-sensitive -- must be excluded exactly like the lowercase form; the
// previous code only case-folded plugin.json/.mcp.json here, while the
// fallback walk excluded apm.lock.yaml via a separate, case-SENSITIVE
// comparison, so an uppercase-named lockfile fell through both filters and
// deployed as ordinary bundle content) -- they are bundle metadata, never
// deployable content, mirroring services.py:801-806's `_rel.lower() in
// {...}` filter.
func bundleDeployFileRels(bundleDir string, meta *bundle.PackMetadata) []string {
	seen := map[string]bool{}
	if meta != nil && len(meta.BundleFiles) > 0 {
		for rel := range meta.BundleFiles {
			seen[rel] = true
		}
	} else {
		_ = filepath.WalkDir(bundleDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			info, lerr := os.Lstat(p)
			if lerr != nil {
				return nil
			}
			if isSymlinkOrReparsePoint(info) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !info.Mode().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(bundleDir, p)
			if rerr != nil {
				return nil
			}
			seen[filepath.ToSlash(rel)] = true
			return nil
		})
	}

	out := make([]string, 0, len(seen))
	for rel := range seen {
		lower := strings.ToLower(rel)
		if lower == "plugin.json" || lower == ".mcp.json" || lower == "apm.lock.yaml" || strings.HasPrefix(rel, "extensions/") {
			continue
		}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

// collectBundleMCPPrimitives parses bundleDir/.mcp.json's mcpServers into
// deploy.Primitive (Type: TypeMCP), mirroring
// _parse_bundle_mcp_servers (install/local_bundle_handler.py:300-345):
// every bundle-shipped server is self-defined (Registry=false) -- a bundle's
// .mcp.json carries transport/command/url directly, never a registry
// indirection. Missing/unparseable/malformed input is fail-open (no
// servers, no error) matching Python; a per-server validation failure is
// reported as a diagnostic and that entry is skipped, not the whole file.
func collectBundleMCPPrimitives(bundleDir string) ([]deploy.Primitive, []string) {
	data, err := os.ReadFile(filepath.Join(bundleDir, ".mcp.json"))
	if err != nil {
		return nil, nil
	}
	root, derr := bundle.DecodeJSONValue(data)
	if derr != nil || root.Kind != bundle.KindObject {
		return nil, nil
	}
	servers, ok := root.Get("mcpServers")
	if !ok || servers.Kind != bundle.KindObject {
		return nil, nil
	}

	var prims []deploy.Primitive
	var diags []string
	for _, f := range servers.O {
		if f.Val.Kind != bundle.KindObject {
			continue
		}
		dep := mcpDependencyFromJSON(f.Key, f.Val)
		if verr := manifest.ValidateMCP(dep); verr != nil {
			diags = append(diags, fmt.Sprintf("bundle mcp server %q: %v; skipped", f.Key, verr))
			continue
		}
		prims = append(prims, deploy.Primitive{Name: dep.Name, Type: deploy.TypeMCP, Source: "local", MCP: dep})
	}
	return prims, diags
}

// mcpDependencyFromJSON converts one bundle .mcp.json server object (the
// Claude-Code-native mcpServers schema: {"type"|omitted implies
// stdio,"command","args","env"} for stdio, {"type","url","headers"} for a
// remote transport) into a *manifest.MCPDependency, mirroring
// MCPDependency.from_dict's field aliasing ("type" -> transport) applied by
// _parse_bundle_mcp_servers.
func mcpDependencyFromJSON(name string, v bundle.JSONValue) *manifest.MCPDependency {
	dep := &manifest.MCPDependency{Name: name, Registry: false}
	if t, ok := v.Get("type"); ok && t.Kind == bundle.KindString {
		dep.Transport = t.S
	}
	if c, ok := v.Get("command"); ok && c.Kind == bundle.KindString {
		dep.Command = c.S
	}
	if u, ok := v.Get("url"); ok && u.Kind == bundle.KindString {
		dep.URL = u.S
	}
	if a, ok := v.Get("args"); ok && a.Kind == bundle.KindArray {
		args := make([]string, 0, len(a.A))
		for _, e := range a.A {
			if e.Kind == bundle.KindString {
				args = append(args, e.S)
			}
		}
		dep.Args = &args
	}
	if e, ok := v.Get("env"); ok && e.Kind == bundle.KindObject {
		dep.Env = map[string]string{}
		for _, f := range e.O {
			if f.Val.Kind == bundle.KindString {
				dep.Env[f.Key] = f.Val.S
			}
		}
	}
	if h, ok := v.Get("headers"); ok && h.Kind == bundle.KindObject {
		dep.Headers = map[string]string{}
		for _, f := range h.O {
			if f.Val.Kind == bundle.KindString {
				dep.Headers[f.Key] = f.Val.S
			}
		}
	}
	return dep
}
