package localbundle

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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

// IntegrateResult mirrors integrate_local_bundle's return shape (Python:
// {"deployed_files": [...], "deployed_file_hashes": {...}}), narrowed to
// what cmd/apm-go/install.go's caller needs to print a summary and persist
// LocalDeployedFiles/LocalDeployedHashes.
type IntegrateResult struct {
	Files        []string
	Hashes       map[string]string
	Staged       []string
	StagedHashes map[string]string
	Diags        []string
}

type Options struct {
	Recorded map[string]string
	Force    bool
}

type targetRouting struct {
	RootDir    string
	SkillsRoot string
}

// targetRoutingTable is a literal, hand-verified transcription of
// targets.py's KNOWN_TARGETS entries for exactly the six targets apm-go's
// deploy.Adapters registers (adapter.go) -- an adapterless target
// (cursor/gemini/windsurf/...) never reaches this table because
// cmd/apm-go/install.go's deploy.ResolveTargets already filters to
// deploy.Adapters keys before calling IntegrateLocalBundle.
var targetRoutingTable = map[string]targetRouting{
	"claude":       {RootDir: ".claude"},
	"copilot":      {RootDir: ".github", SkillsRoot: ".agents"},
	"codex":        {RootDir: ".codex", SkillsRoot: ".agents"},
	"opencode":     {RootDir: ".opencode", SkillsRoot: ".agents"},
	"antigravity":  {RootDir: ".agents"},
	"agent-skills": {RootDir: ".agents"},
}

func IntegrateLocalBundle(bundleDir string, meta *bundle.PackMetadata, targets []string, projectDir string, opts Options) (*IntegrateResult, error) {
	// One directory handle for every file this deploys. EnsureWithinRoot still
	// decides which entries are safe to deploy at all (and still logs the ones
	// it drops), but the handle is what the bytes actually go through: a
	// resolved path string cannot survive an ancestor being swapped for a
	// junction between the check and the write (external audit 2026-08-13,
	// reproduced locally).
	//
	// The MCP config is the one file not written through THIS handle -- it goes
	// through deploy.MCPTarget.WriteMCP, which opens its own handle on the same
	// projectDir (mcp_common.go's writeMCPFile). The integrity hashes below are
	// read back through this one.
	projectRW, err := rootfs.OpenRootWriter(projectDir)
	if err != nil {
		return nil, err
	}
	defer projectRW.Close()

	result := &IntegrateResult{Hashes: map[string]string{}, StagedHashes: map[string]string{}}
	if len(targets) == 0 {
		return result, nil
	}

	relKeys := bundleDeployFileRels(bundleDir, meta)
	slug := bundleSlug(bundleDir)

	mcpPrims, mcpDiags := collectBundleMCPPrimitives(bundleDir)
	result.Diags = append(result.Diags, mcpDiags...)

	for _, target := range targets {
		routing, ok := targetRoutingTable[target]
		if !ok {
			continue
		}
		for _, rel := range relKeys {
			file, deployed, err := deployBundleFile(bundleDir, rel, routing, target, slug, projectDir, projectRW, opts, result)
			if err != nil {
				return nil, err
			}
			if !deployed {
				continue
			}
			// Read back through the same handle the file was written through.
			// A joined path string would walk the directory chain again, and this
			// hash IS the integrity manifest install verifies against later: an
			// ancestor swapped between write and read would record the digest of
			// a file outside the project as if it were the deployed one.
			deployedBytes, rerr := projectRW.ReadFile(file.written)
			if rerr != nil {
				return nil, fmt.Errorf("hash deployed file %s: %w", file.record, rerr)
			}
			hash := lockfile.HashBytes(deployedBytes)
			if file.staged {
				result.Staged = append(result.Staged, file.record)
				result.StagedHashes[file.record] = hash
				continue
			}
			result.Files = append(result.Files, file.record)
			result.Hashes[file.record] = hash
		}
	}

	if len(mcpPrims) > 0 {
		mcpFilesWritten := 0
		for _, target := range targets {
			adapter, ok := deploy.Adapters[target]
			if !ok {
				continue
			}
			mcpAdapter, ok := adapter.(deploy.MCPTarget)
			if !ok {
				continue
			}
			files, _, diags, err := mcpAdapter.WriteMCP(mcpPrims, projectDir)
			if err != nil {
				result.Diags = append(result.Diags, fmt.Sprintf("write mcp config for %s failed: %v", target, err))
				continue
			}
			result.Diags = append(result.Diags, diags...)
			for _, f := range files {
				mcpFilesWritten++
				// The MCP file is still WRITTEN through WriteMCP's own path
				// string (see this function's opening comment); reading it back
				// through the handle at least confines what the manifest records.
				mcpBytes, rerr := projectRW.ReadFile(f)
				if rerr != nil {
					return nil, fmt.Errorf("hash mcp file %s: %w", f, rerr)
				}
				hash := lockfile.HashBytes(mcpBytes)
				result.Files = append(result.Files, f)
				result.Hashes[f] = hash
			}
		}
		if mcpFilesWritten == 0 {
			result.Diags = append(result.Diags, fmt.Sprintf(
				"bundle .mcp.json declared %d server(s); no MCP config changes for the resolved target(s)", len(mcpPrims)))
		}
	}

	sort.Strings(result.Files)
	result.Files = dedupeSorted(result.Files)
	sort.Strings(result.Staged)
	result.Staged = dedupeSorted(result.Staged)
	return result, nil
}

type bundleFile struct {
	record  string
	written string
	staged  bool
}

func deployBundleFile(bundleDir, rel string, routing targetRouting, target, slug, projectDir string, projectRW *rootfs.RootWriter, opts Options, result *IntegrateResult) (file bundleFile, ok bool, err error) {
	firstSeg := ""
	if idx := strings.IndexByte(rel, '/'); idx >= 0 {
		firstSeg = rel[:idx]
	}

	if firstSeg == "extensions" {
		return bundleFile{}, false, nil
	}
	if !safeBundleRelPath(rel) {
		result.Diags = append(result.Diags, fmt.Sprintf("skipped unsafe bundle entry %q", rel))
		return bundleFile{}, false, nil
	}

	root := routing.RootDir
	if firstSeg == "skills" && routing.SkillsRoot != "" {
		root = routing.SkillsRoot
	}
	dest := bundleDest{root: root, rel: rel}
	instruction := firstSeg == "instructions"
	if instruction {
		var refusal string
		if dest, refusal = instructionDest(target, root, slug, rel); refusal != "" {
			result.Diags = append(result.Diags, refusal)
			return bundleFile{}, false, nil
		}
	}
	record := path.Join(dest.root, dest.rel)

	// A leaf-only os.Lstat(srcPath) is fooled by a reparse point (e.g. an
	// NTFS junction) sitting at an INTERMEDIATE path segment: Windows
	// transparently resolves every path component except the final one, so
	// Lstat on the full joined path reports whatever regular file sits on
	// the OTHER side of the junction, never the junction itself (Gate 6b's
	// B2 finding -- VerifyBundleIntegrity's own sweep already rejects this
	// case for a normal `install` call, but IntegrateLocalBundle must not
	// rely on always being called after it).
	if hasReparsePointAncestor(bundleDir, rel) {
		return bundleFile{}, false, nil
	}

	srcPath := filepath.Join(bundleDir, filepath.FromSlash(rel))
	info, lerr := os.Lstat(srcPath)
	if lerr != nil || isSymlinkOrReparsePoint(info) || !info.Mode().IsRegular() {
		return bundleFile{}, false, nil
	}

	// Validation only: the returned path is deliberately dropped. What this
	// call still buys is the SKIP decision -- an entry that escapes the
	// target's own root is logged and left undeployed rather than failing
	// the install -- and it makes that decision against the tighter
	// projectDir/<root> boundary than the handle below enforces.
	if _, derr := build.EnsureWithinRoot(filepath.Join(projectDir, filepath.FromSlash(dest.root)), filepath.FromSlash(dest.rel)); derr != nil {
		result.Diags = append(result.Diags, fmt.Sprintf("skipped unsafe bundle entry %q: %v", rel, derr))
		return bundleFile{}, false, nil
	}

	data, rerr := os.ReadFile(srcPath)
	if rerr != nil {
		return bundleFile{}, false, fmt.Errorf("read bundle file %s: %w", rel, rerr)
	}
	if normalized, isText := normalizedBundleText(rel, data); isText {
		data = normalized
	}
	if dest.render != nil {
		rendered, cerr := dest.render(data)
		if cerr != nil {
			result.Diags = append(result.Diags, fmt.Sprintf("skipped bundle file %s for target %q: %v", rel, target, cerr))
			return bundleFile{}, false, nil
		}
		data = rendered
	}
	if instruction {
		if prior, done := result.Hashes[record]; done && prior != lockfile.HashBytes(data) {
			result.Diags = append(result.Diags, fmt.Sprintf("skipped bundle file %s for target %q: another file of the bundle is already at %s", rel, target, record))
			return bundleFile{}, false, nil
		}
		if !opts.mayReplace(projectDir, record, data) {
			result.Diags = append(result.Diags, keptFileDiag(record))
			return bundleFile{}, false, nil
		}
	}
	written := dest.rel
	if instruction {
		written = dest.onDisk(projectDir)
	}
	// Narrow the handle to this target's own root before writing. A handle on
	// projectDir alone would be a WIDER boundary than the check above:
	// os.Root follows links that stay inside it, so swapping .claude for a
	// link to .github would land the file in .github while the record still
	// says .claude (external audit 2026-08-13). Sub confines the write to the
	// same directory EnsureWithinRoot just validated against.
	rootRW, rerr := projectRW.Sub(dest.root)
	if rerr != nil {
		return bundleFile{}, false, rerr
	}
	defer rootRW.Close()
	// Atomic, not in-place: WriteFile truncates the inode, which writes
	// through every name it has. A hard link planted at rel is invisible to
	// Lstat and to every path check above it, so only the rename-based form
	// keeps an outside file intact (rootwriter.go says so at WriteFile's own
	// doc comment; this caller was using the wrong one).
	if err := rootRW.WriteFileAtomic(written, data); err != nil {
		return bundleFile{}, false, fmt.Errorf("write bundle file %s: %w", rel, err)
	}

	return bundleFile{record: record, written: path.Join(dest.root, written), staged: dest.staged}, true, nil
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
		if lower == "plugin.json" || lower == ".mcp.json" || lower == "apm.lock.yaml" {
			continue
		}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

func dedupeSorted(sorted []string) []string {
	if len(sorted) < 2 {
		return sorted
	}
	out := sorted[:1]
	for _, f := range sorted[1:] {
		if f != out[len(out)-1] {
			out = append(out, f)
		}
	}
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
