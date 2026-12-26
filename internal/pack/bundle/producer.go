package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/marketplace/build"
	"github.com/apm-go/apm/internal/rootfs"
	"github.com/apm-go/apm/internal/security"
	"github.com/apm-go/apm/internal/ux"
)

// DepSource is one dependency's already-resolved install location, fed to
// BundleProducer's collection loop (findings §3.2 step 6). Name attributes
// collision messages; VirtualPath/RepoURL feed CollectBareSkill's slug
// derivation. Callers must already have filtered out dev dependencies
// before building this slice -- apm-go's lockfile has no is_dev flag
// (unlike Python's LockedDependency), so the caller derives the skip set
// from manifest.ParsedDevDeps + deploy.DepRefKey, matching Python's
// _get_dev_dependency_urls fallback path (findings §3.2 point 1).
type DepSource struct {
	Name        string
	InstallPath string
	VirtualPath string
	RepoURL     string
}

// ProduceOptions carries BundleProducer's inputs, mirroring
// export_plugin_bundle's parameters (plugin_exporter.py:416-425) restricted
// to this task's scope (§3.1/§3.7: --format apm/--archive/-t are out of
// scope).
type ProduceOptions struct {
	ProjectRoot string
	OutputDir   string // parent directory for the generated bundle, e.g. "<root>/build"
	PkgName     string
	PkgVersion  string // caller already applied the "0.0.0" fallback
	Target      string // pack.target metadata (comma-joined); pure informational metadata
	Force       bool
	DryRun      bool

	// HasLocalDep mirrors export_plugin_bundle's guard (plugin_exporter.py:
	// 454-462): true when any DIRECT dependencies.apm entry IsLocal ->
	// Produce rejects the whole bundle. Computed by the caller so this
	// package need not import internal/manifest.
	HasLocalDep bool

	Deps []DepSource

	// ApmYMLNode is apm.yml's parsed root mapping node, used only as the
	// Synthesize fallback when no on-disk plugin.json is found.
	ApmYMLNode *yaml.Node
	// SuppressMissingPluginJSONInfo mirrors _has_marketplace_block: true
	// when apm.yml also has a marketplace: block, suppressing the "No
	// plugin.json found; synthesising..." info line (it's the expected
	// path for authoring-plus-marketplace projects).
	SuppressMissingPluginJSONInfo bool

	Lockfile     *lockfile.Lockfile
	LockfileNode *yaml.Node

	// Format is the resolved selector's canonical BundleFormat.lock_value
	// (bundle/formats.py:15-17, e.g. "claude-plugin"), embedded verbatim as
	// the bundle lockfile's pack.format. Empty defaults to "claude-plugin"
	// (embedPackLockfile) -- every caller of Produce today only ever
	// builds the Claude-compatible bundle.
	Format string

	// Archive mirrors --archive (ticket 17 phase 2): when true, the built
	// bundle directory is compressed into a single archive file and the
	// intermediate directory is removed, mirroring export_plugin_bundle's
	// own real-run sequence (plugin_exporter.py: build directory -> embed
	// lockfile -> archive -> shutil.rmtree(bundle_dir)).
	Archive bool
	// ArchiveFormat mirrors --archive-format ("zip" or "tar.gz"); only
	// meaningful when Archive is true. Empty defaults to "zip" (Oracle's
	// own Click default), mirrored here rather than by the caller so
	// dry-run's projected path and the real write agree on the same
	// fallback.
	ArchiveFormat string
}

// ProduceResult mirrors Python's PackResult.
type ProduceResult struct {
	BundleDir string
	Files     []string // sorted output-relative file list
}

type Bundle struct {
	opts       ProduceOptions
	fileMap    *FileMap
	hooks, mcp JSONValue
	files      []string
	rel        string
}

func Produce(w io.Writer, opts ProduceOptions) (*ProduceResult, error) {
	b, err := Prepare(w, opts)
	if err != nil {
		return nil, err
	}
	if !opts.Force {
		occupied, err := b.Occupied()
		if err != nil {
			return nil, err
		}
		if len(occupied) > 0 {
			return nil, fmt.Errorf("%s holds content that pack did not write", occupied[0].Path)
		}
	}
	return b.Write(w)
}

func Prepare(w io.Writer, opts ProduceOptions) (*Bundle, error) {
	if opts.HasLocalDep {
		return nil, fmt.Errorf("cannot pack -- apm.yml contains a local path dependency. " +
			"Local dependencies are for development only. Replace them with remote " +
			"references (e.g., 'owner/repo') before packing.")
	}

	fileMap := NewFileMap()
	mergedHooks := JSONValue{Kind: KindObject}
	mergedMCP := JSONValue{Kind: KindObject}
	var err error

	for _, dep := range opts.Deps {
		if !isDir(dep.InstallPath) {
			continue
		}
		depApmDir := filepath.Join(dep.InstallPath, ".apm")
		components := CollectAPMComponents(depApmDir)
		components = append(components, CollectRootPluginComponents(dep.InstallPath)...)
		components = append(components, CollectBareSkill(dep.InstallPath, dep.VirtualPath, dep.RepoURL, components)...)
		fileMap.MergeFileMap(components, dep.Name, opts.Force)

		depHooks, herr := DeepMerge(collectHooksFromAPM(depApmDir), collectHooksFromRoot(dep.InstallPath), false)
		if herr != nil {
			return nil, herr
		}
		if mergedHooks, err = DeepMerge(mergedHooks, depHooks, false); err != nil {
			return nil, err
		}

		sanitizedDepMCP, dropped := SanitizeServers(ReadMCPServers(dep.InstallPath))
		PrintSecretWarning(w, dropped)
		if mergedMCP, err = DeepMerge(mergedMCP, sanitizedDepMCP, false); err != nil {
			return nil, err
		}
	}

	// Root package's own components merge LAST -- file_map's collision
	// rule (dep wins without --force) falls directly out of this ordering,
	// not a separate branch (merge.go's MergeFileMap doc comment).
	ownApmDir := filepath.Join(opts.ProjectRoot, ".apm")
	ownComponents := CollectAPMComponents(ownApmDir)
	ownComponents = append(ownComponents, CollectRootPluginComponents(opts.ProjectRoot)...)
	fileMap.MergeFileMap(ownComponents, opts.PkgName, opts.Force)

	rootHooks, herr := DeepMerge(collectHooksFromAPM(ownApmDir), collectHooksFromRoot(opts.ProjectRoot), false)
	if herr != nil {
		return nil, herr
	}
	// Root package wins hooks/mcp unconditionally (overwrite=true) -- the
	// OPPOSITE direction from file_map.
	if mergedHooks, err = DeepMerge(mergedHooks, rootHooks, true); err != nil {
		return nil, err
	}
	rootMCP, rootDropped := SanitizeServers(ReadMCPServers(opts.ProjectRoot))
	PrintSecretWarning(w, rootDropped)
	if mergedMCP, err = DeepMerge(mergedMCP, rootMCP, true); err != nil {
		return nil, err
	}

	for _, c := range fileMap.Collisions {
		ux.Warn(w, "%s", c)
	}

	outputFiles := fileMap.Keys()
	sort.Strings(outputFiles)
	if !mergedHooks.IsEmptyObject() {
		outputFiles = append(outputFiles, "hooks.json")
	}
	if !mergedMCP.IsEmptyObject() {
		outputFiles = append(outputFiles, ".mcp.json")
	}
	outputFiles = append(outputFiles, "plugin.json")

	bundleRel := sanitizeBundleName(opts.PkgName) + "-" + sanitizeBundleName(opts.PkgVersion)
	if _, err := build.EnsureWithinRoot(opts.OutputDir, bundleRel); err != nil {
		return nil, err
	}
	return &Bundle{opts: opts, fileMap: fileMap, hooks: mergedHooks, mcp: mergedMCP, files: outputFiles, rel: bundleRel}, nil
}

func (b *Bundle) archiveRel() string {
	return archiveRelName(b.rel, effectiveArchiveFormat(b.opts.ArchiveFormat))
}

func (b *Bundle) result() *ProduceResult {
	rel := b.rel
	if b.opts.Archive {
		rel = b.archiveRel()
	}
	return &ProduceResult{BundleDir: filepath.Join(b.opts.OutputDir, rel), Files: b.files}
}

func (b *Bundle) Write(w io.Writer) (*ProduceResult, error) {
	if b.opts.DryRun {
		return b.result(), nil
	}
	scanBundleSources(w, b.fileMap, b.opts.Force)

	projRW, err := rootfs.OpenRootWriter(b.opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	defer projRW.Close()
	outRel, err := projRW.Rel(b.opts.OutputDir)
	if err != nil {
		return nil, err
	}
	outRW, err := projRW.Sub(outRel)
	if err != nil {
		return nil, err
	}
	defer outRW.Close()

	stage, err := outRW.MkdirTemp()
	if err != nil {
		return nil, err
	}
	s := &swap{rw: outRW, stage: stage}
	err = b.build(w, outRW, stage)
	if err == nil {
		err = b.replace(s)
	}
	if err != nil {
		return nil, s.abort(err)
	}
	if err := outRW.RemoveAll(stage); err != nil {
		ux.Warn(w, "The bundle is written, but the old output it replaced could not be deleted: %v. Delete %s by hand.", err, outRW.Path(stage))
	}
	return b.result(), nil
}

func (b *Bundle) build(w io.Writer, outRW *rootfs.RootWriter, stage string) error {
	rw, err := outRW.Sub(stage + "/" + b.rel)
	if err != nil {
		return err
	}
	defer rw.Close()
	if err := writeBundleFiles(rw, b.fileMap); err != nil {
		return err
	}
	generated, err := b.generated(w)
	if err != nil {
		return err
	}
	for _, f := range generated {
		if err := rw.WriteFile(f.rel, f.data, 0o644); err != nil {
			return err
		}
	}
	lock := b.opts.Lockfile
	if lock == nil {
		lock = &lockfile.Lockfile{Version: "1"}
	}
	if err := embedPackLockfile(rw, lock, b.opts.LockfileNode, b.opts.Target, b.opts.Format); err != nil {
		return err
	}
	if !b.opts.Archive {
		return nil
	}
	return writeArchive(rw, outRW, b.rel, stage+"/"+b.archiveRel(), effectiveArchiveFormat(b.opts.ArchiveFormat))
}

type generatedFile struct {
	rel  string
	data []byte
}

// hooks.json/.mcp.json use sort_keys=True (plugin_exporter.py:616,622)
// -- unlike plugin.json's sort_keys=False -- and neither gets a
// trailing newline (only write_plugin_manifest's standalone top-level
// plugin.json does).
func (b *Bundle) generated(w io.Writer) ([]generatedFile, error) {
	var files []generatedFile
	if !b.hooks.IsEmptyObject() {
		files = append(files, generatedFile{"hooks.json", MarshalIndent(b.hooks.SortedClone())})
	}
	if !b.mcp.IsEmptyObject() {
		wrapped := ObjectValue(JSONField{Key: "mcpServers", Val: b.mcp})
		files = append(files, generatedFile{".mcp.json", MarshalIndent(wrapped.SortedClone())})
	}
	pluginJSON, err := findOrSynthesizePluginJSON(w, b.opts.ProjectRoot, b.opts.ApmYMLNode, b.opts.SuppressMissingPluginJSONInfo)
	if err != nil {
		return nil, err
	}
	return append(files, generatedFile{"plugin.json", MarshalIndent(stripSchemaInvalidKeys(w, pluginJSON))}), nil
}

// effectiveArchiveFormat applies Oracle's own Click default ("zip") when
// ArchiveFormat is empty (ticket 17 phase 2: the Cobra/pflag flag default
// is deliberately "" -- see cmd/apm-go/pack.go -- so this fallback lives in
// exactly one place shared by both the dry-run projection and the real
// write).
func effectiveArchiveFormat(v string) string {
	if v == "" {
		return "zip"
	}
	return v
}

// PrintSecretWarning mirrors _sanitize_mcp_servers's warning
// (core/plugin_manifest.py:270-277), printed by every caller of
// ReadMCPServers+SanitizeServers (both PluginManifestProducer and
// BundleProducer -- collect_mcp_servers is the single Python function that
// does both steps together and emits this warning internally). Exported so
// package pluginmanifest -- which calls ReadMCPServers/SanitizeServers
// separately too -- can print the identical warning.
func PrintSecretWarning(w io.Writer, dropped []string) {
	if len(dropped) == 0 {
		return
	}
	ux.Warn(w, "Secrets withheld from plugin.json so they are never committed as "+
		"plaintext -- stripped from .mcp.json before writing: %s. Use $ENV_VAR references in "+
		".mcp.json to keep secrets out of the manifest.", strings.Join(dropped, ", "))
}

// collectHooksFromAPM returns merged hooks from apmDir/hooks/*.json,
// mirroring _collect_hooks_from_apm (plugin_exporter.py:237-251).
func collectHooksFromAPM(apmDir string) JSONValue {
	hooks := JSONValue{Kind: KindObject}
	entries, err := os.ReadDir(filepath.Join(apmDir, "hooks"))
	if err != nil {
		return hooks
	}
	for _, e := range entries {
		data, ok := readRegularFile(filepath.Join(apmDir, "hooks", e.Name()))
		if !ok || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		v, perr := DecodeJSONValue(data)
		if perr != nil || v.Kind != KindObject {
			continue
		}
		if merged, merr := DeepMerge(hooks, v, false); merr == nil {
			hooks = merged
		}
	}
	return hooks
}

// collectHooksFromRoot returns hooks from packageRoot/hooks.json and/or
// packageRoot/hooks/*.json, mirroring _collect_hooks_from_root
// (plugin_exporter.py:254-277).
func collectHooksFromRoot(packageRoot string) JSONValue {
	hooks := JSONValue{Kind: KindObject}
	if data, ok := readRegularFile(filepath.Join(packageRoot, "hooks.json")); ok {
		if v, perr := DecodeJSONValue(data); perr == nil && v.Kind == KindObject {
			if merged, merr := DeepMerge(hooks, v, false); merr == nil {
				hooks = merged
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(packageRoot, "hooks"))
	if err == nil {
		for _, e := range entries {
			data, ok := readRegularFile(filepath.Join(packageRoot, "hooks", e.Name()))
			if !ok || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			v, perr := DecodeJSONValue(data)
			if perr != nil || v.Kind != KindObject {
				continue
			}
			if merged, merr := DeepMerge(hooks, v, false); merr == nil {
				hooks = merged
			}
		}
	}
	return hooks
}

// readRegularFile reads path's contents, but only when it is a regular
// file that is not a symlink -- mirroring the "is_file() and not
// is_symlink()" guard every Python collector in this file applies.
func readRegularFile(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// scanBundleSources runs the warn-only hidden-Unicode scan over every
// file_map SOURCE (pre-copy) entry, mirroring plugin_exporter.py:568-593:
// symlinks are skipped, directories walk via SecurityGate.ScanFiles, files
// via SecurityGate.ScanText (WARN_POLICY never blocks regardless of
// force -- force only affects file_map/plugin.json overwrite, never the
// scan). Only the total finding count is reported (no per-file detail).
func scanBundleSources(w io.Writer, fileMap *FileMap, force bool) {
	total := 0
	for _, key := range fileMap.Keys() {
		src, _ := fileMap.Source(key)
		info, err := os.Lstat(src)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			verdict := security.SecurityGate{}.ScanFiles(src, security.WarnPolicy, force)
			total += len(verdict.AllFindings())
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		verdict := security.SecurityGate{}.ScanText(string(data), src, security.WarnPolicy)
		total += len(verdict.AllFindings())
	}
	if total > 0 {
		ux.Warn(w, "Bundle contains %d hidden character(s) across source files "+
			"-- run 'apm-go audit' to inspect before publishing", total)
	}
}

func bundleSources(fileMap *FileMap) map[string]string {
	sources := map[string]string{}
	for _, key := range fileMap.Keys() {
		src, _ := fileMap.Source(key)
		if info, err := os.Lstat(src); err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		sources[key] = src
	}
	return sources
}

func writeBundleFiles(rw *rootfs.RootWriter, fileMap *FileMap) error {
	for key, src := range bundleSources(fileMap) {
		if _, err := build.EnsureWithinRoot(rw.Dir(), key); err != nil {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(src); err == nil {
			mode = fi.Mode()
		}
		if err := rw.WriteFile(key, data, mode); err != nil {
			return err
		}
	}
	return nil
}

// PluginJSONCandidates mirrors find_plugin_json's search order
// (utils/helpers.py:105-129): project-root plugin.json first, then each
// known ecosystem's convention path. Exported (mission
// plugin-manifest-validate-01M21E5Q, WP03/T013) so `cmd/apm-go/plugin_
// validate.go` probes the same list rather than restating it -- the probe
// order has exactly one definition and cannot drift between `pack` and
// `plugin validate`.
var PluginJSONCandidates = []string{
	"plugin.json",
	filepath.Join(".github", "plugin", "plugin.json"),
	filepath.Join(".claude-plugin", "plugin.json"),
	filepath.Join(".cursor-plugin", "plugin.json"),
}

// findOrSynthesizePluginJSON locates an existing plugin.json or synthesizes
// one from apmYMLNode, mirroring _find_or_synthesize_plugin_json
// (plugin_exporter.py:336-352) -> find_or_synthesize_plugin_json
// (core/plugin_manifest.py:286-330). A found-but-unparsable plugin.json
// warns and falls back to synthesis rather than erroring.
func findOrSynthesizePluginJSON(w io.Writer, projectRoot string, apmYMLNode *yaml.Node, suppressMissingInfo bool) (JSONValue, error) {
	for _, rel := range PluginJSONCandidates {
		p := filepath.Join(projectRoot, rel)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, perr := DecodeJSONValue(data)
		if perr != nil {
			ux.Warn(w, "Found plugin.json at %s but could not parse it: %v. Falling back to synthesis from apm.yml.", p, perr)
			break
		}
		return v, nil
	}
	if !suppressMissingInfo {
		ux.Info(w, "No plugin.json found; synthesising from apm.yml.")
	}
	m, err := Synthesize(apmYMLNode)
	if err != nil {
		return JSONValue{}, err
	}
	return m.ToJSONValue(), nil
}

var schemaInvalidPluginJSONKeys = map[string]bool{
	"agents": true, "skills": true, "commands": true, "instructions": true,
}

// stripSchemaInvalidKeys mirrors _update_plugin_json_paths
// (plugin_exporter.py:365-397): the convention directories are
// auto-discovered by plugin hosts, so an authored plugin.json's
// agents/skills/commands/instructions keys (which point at files OUTSIDE
// those directories per the official schema) are stripped, with a warning
// naming every key removed.
func stripSchemaInvalidKeys(w io.Writer, v JSONValue) JSONValue {
	if v.Kind != KindObject {
		return v
	}
	var stripped []string
	kept := JSONValue{Kind: KindObject}
	for _, f := range v.O {
		if schemaInvalidPluginJSONKeys[f.Key] {
			stripped = append(stripped, f.Key)
			continue
		}
		kept.O = append(kept.O, f)
	}
	if len(stripped) > 0 {
		ux.Warn(w, "Stripped schema-invalid keys from authored plugin.json: %s "+
			"-- convention directories are auto-discovered by Claude Code", strings.Join(stripped, ", "))
	}
	return kept
}

var safeBundleNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// sanitizeBundleName mirrors _sanitize_bundle_name (plugin_exporter.py:
// 52-61): replace path separators/traversal characters with hyphens, strip
// leading/trailing hyphens, then double-check the result is a single safe
// path component (defense in depth against the regex missing an edge
// case).
func sanitizeBundleName(name string) string {
	sanitized := strings.Trim(safeBundleNameRe.ReplaceAllString(name, "-"), "-")
	if sanitized == "" {
		return "unnamed"
	}
	if strings.Contains(sanitized, "..") || strings.Contains(sanitized, "/") || strings.Contains(sanitized, "\\") {
		return "unnamed"
	}
	return sanitized
}

// embedPackLockfile computes each bundle file's bare-hex sha256 (excluding
// apm.lock.yaml itself) and writes apm.lock.yaml with an embedded pack:
// section, mirroring export_plugin_bundle step 14b (plugin_exporter.py:
// 632-660).
// The walk reads through rw's handle rather than the filesystem path: its
// result becomes the integrity manifest install later verifies against, so a
// link planted mid-walk must not be able to get an outside file hashed in.
func embedPackLockfile(rw *rootfs.RootWriter, lf *lockfile.Lockfile, original *yaml.Node, target, format string) error {
	bundleFiles := map[string]string{}
	walkErr := fs.WalkDir(rw.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if p == "apm.lock.yaml" {
			return nil
		}
		data, rerr := rw.ReadFile(p)
		if rerr != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		bundleFiles[p] = hex.EncodeToString(sum[:])
		return nil
	})
	if walkErr != nil {
		return walkErr
	}

	effectiveTarget := target
	if effectiveTarget == "" {
		effectiveTarget = "all"
	}
	effectiveFormat := format
	if effectiveFormat == "" {
		effectiveFormat = "claude-plugin"
	}
	meta := NewPackMetadata(effectiveFormat, effectiveTarget, bundleFiles)
	enriched, err := EnrichLockfileForPack(lf, meta, original)
	if err != nil {
		return err
	}
	return rw.WriteFile("apm.lock.yaml", enriched, 0o644)
}
