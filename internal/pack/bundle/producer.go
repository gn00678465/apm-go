package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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

	Stopped func() error
}

func (o ProduceOptions) stopped() error {
	if o.Stopped == nil {
		return nil
	}
	return o.Stopped()
}

// ProduceResult mirrors Python's PackResult.
type ProduceResult struct {
	BundleDir string
	Files     []string // sorted output-relative file list
}

type Bundle struct {
	opts           ProduceOptions
	fileMap        *FileMap
	hooks, mcp     JSONValue
	pluginJSON     string
	files          []string
	rel            string
	absent         map[string]bool
	archiveSum     [sha256.Size]byte
	removedSecrets []string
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
			return nil, &OccupiedError{Places: occupied}
		}
	}
	batch, err := rootfs.OpenBatch(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	defer batch.Close()
	result, err := b.Write(w, batch)
	if err != nil {
		return nil, AfterUndo(err, batch.Undo())
	}
	return result, errors.Join(batch.Finish()...)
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
	var removedSecrets []string
	var err error

	for _, dep := range opts.Deps {
		if !isDir(dep.InstallPath) {
			continue
		}
		components, err := collectPackage(dep.InstallPath)
		if err != nil {
			return nil, err
		}
		skill, err := CollectBareSkill(dep.InstallPath, dep.VirtualPath, dep.RepoURL, components)
		if err != nil {
			return nil, err
		}
		fileMap.MergeFileMap(append(components, skill...), dep.Name, opts.Force)

		depHooks, err := collectHooks(dep.InstallPath)
		if err != nil {
			return nil, err
		}
		if mergedHooks, err = DeepMerge(mergedHooks, depHooks, false); err != nil {
			return nil, err
		}

		servers, err := ReadMCPServers(dep.InstallPath)
		if err != nil {
			return nil, err
		}
		sanitizedDepMCP, dropped, depSecrets := sanitizeServersWithSecrets(servers)
		if err := opts.stopped(); err != nil {
			return nil, err
		}
		PrintSecretWarning(w, dropped)
		removedSecrets = append(removedSecrets, depSecrets...)
		if mergedMCP, err = DeepMerge(mergedMCP, sanitizedDepMCP, false); err != nil {
			return nil, err
		}
	}

	// Root package's own components merge LAST -- file_map's collision
	// rule (dep wins without --force) falls directly out of this ordering,
	// not a separate branch (merge.go's MergeFileMap doc comment).
	ownComponents, err := collectPackage(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	fileMap.MergeFileMap(ownComponents, opts.PkgName, opts.Force)

	rootHooks, err := collectHooks(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	// Root package wins hooks/mcp unconditionally (overwrite=true) -- the
	// OPPOSITE direction from file_map.
	if mergedHooks, err = DeepMerge(mergedHooks, rootHooks, true); err != nil {
		return nil, err
	}
	rootServers, err := ReadMCPServers(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	rootMCP, rootDropped, rootSecrets := sanitizeServersWithSecrets(rootServers)
	if err := opts.stopped(); err != nil {
		return nil, err
	}
	PrintSecretWarning(w, rootDropped)
	removedSecrets = append(removedSecrets, rootSecrets...)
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
	pluginJSON, err := findPluginJSON(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	return &Bundle{opts: opts, fileMap: fileMap, hooks: mergedHooks, mcp: mergedMCP, pluginJSON: pluginJSON, files: outputFiles, rel: bundleRel, removedSecrets: removedSecrets}, nil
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

func (b *Bundle) Write(w io.Writer, batch *rootfs.Batch) (*ProduceResult, error) {
	if b.opts.DryRun {
		return b.result(), nil
	}
	hidden := scanBundleSources(b.fileMap, b.opts.Force)
	if err := b.opts.stopped(); err != nil {
		return nil, err
	}
	if hidden > 0 {
		ux.Warn(w, "Bundle contains %d hidden character(s) across source files "+
			"-- run 'apm-go audit' to inspect before publishing", hidden)
	}

	outRel, err := batch.Root().Rel(b.opts.OutputDir)
	if err != nil {
		return nil, err
	}
	if err := batch.MakeDirs(outRel); err != nil {
		return nil, err
	}
	outRW, err := batch.Root().Sub(outRel)
	if err != nil {
		return nil, err
	}
	stage, err := outRW.MkdirTemp()
	if err != nil {
		return nil, errors.Join(err, outRW.Close())
	}
	s := &swap{Swap: outRW.NewSwap(stage), rw: outRW, outRel: outRel, stage: stage}
	batch.Add(func() error {
		defer outRW.Close()
		return s.Undo()
	}, func() error {
		defer outRW.Close()
		return s.Finish()
	})
	var staged []string
	files, err := b.build(w, outRW, stage, func(name string) { staged = append(staged, name) })
	if err := errors.Join(err, s.Built(staged)); err != nil {
		return nil, err
	}
	if err := batch.Begin(); err != nil {
		return nil, err
	}
	if err := b.replace(s); err != nil {
		return nil, err
	}
	b.files = files
	return b.result(), nil
}

func (b *Bundle) build(w io.Writer, outRW *rootfs.RootWriter, stage string, writes func(name string)) (written []string, err error) {
	rw, err := outRW.Sub(stage + "/" + b.rel)
	if err != nil {
		return nil, err
	}
	defer rw.Close()
	writes(b.rel)
	inBundle := func(name string) { writes(b.rel + "/" + name) }
	if written, err = writeBundleFiles(rw, b.fileMap, inBundle); err != nil {
		return nil, err
	}
	generated, err := b.generated(w)
	if err != nil {
		return nil, err
	}
	for _, f := range generated {
		inBundle(f.rel)
		if err := rw.WriteFile(f.rel, f.data, 0o644); err != nil {
			return nil, err
		}
		written = append(written, f.rel)
	}
	lock := b.opts.Lockfile
	if lock == nil {
		lock = &lockfile.Lockfile{Version: "1"}
	}
	inBundle(lockName)
	lockSecrets, err := embedPackLockfile(rw, lock, b.opts.LockfileNode, b.opts.Target, b.opts.Format)
	if err != nil {
		return nil, err
	}
	allSecrets := make([]string, 0, len(b.removedSecrets)+len(lockSecrets))
	allSecrets = append(allSecrets, b.removedSecrets...)
	allSecrets = append(allSecrets, lockSecrets...)
	if err := checkBundleForLeakedSecrets(rw, allSecrets); err != nil {
		return nil, err
	}
	if !b.opts.Archive {
		return written, nil
	}
	writes(b.archiveRel())
	return written, writeArchive(rw, outRW, b.rel, stage+"/"+b.archiveRel(), b.archiveRel(), effectiveArchiveFormat(b.opts.ArchiveFormat))
}

type generatedFile struct {
	rel  string
	data []byte
}

func (b *Bundle) generated(w io.Writer) ([]generatedFile, error) {
	var files []generatedFile
	if !b.hooks.IsEmptyObject() {
		files = append(files, generatedFile{"hooks.json", MarshalIndent(b.hooks.SortedClone())})
	}
	if !b.mcp.IsEmptyObject() {
		wrapped := ObjectValue(JSONField{Key: "mcpServers", Val: b.mcp})
		files = append(files, generatedFile{".mcp.json", MarshalIndent(wrapped.SortedClone())})
	}
	pluginJSON, err := b.findOrSynthesizePluginJSON(w)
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

func collectPackage(root string) ([]Component, error) {
	fromAPM, err := CollectAPMComponents(filepath.Join(root, ".apm"))
	if err != nil {
		return nil, err
	}
	fromRoot, err := CollectRootPluginComponents(root)
	return append(fromAPM, fromRoot...), err
}

func collectHooks(root string) (JSONValue, error) {
	fromAPM, err := mergeHooks(filepath.Join(root, ".apm", "hooks"))
	if err != nil {
		return fromAPM, err
	}
	fromRoot, err := mergeHooks(filepath.Join(root, "hooks"), filepath.Join(root, "hooks.json"))
	if err != nil {
		return fromRoot, err
	}
	return DeepMerge(fromAPM, fromRoot, false)
}

func mergeHooks(dir string, files ...string) (JSONValue, error) {
	hooks := JSONValue{Kind: KindObject}
	ok, err := readableDir(dir)
	if err != nil {
		return hooks, err
	}
	if ok {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return hooks, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				files = append(files, filepath.Join(dir, e.Name()))
			}
		}
	}
	for _, file := range files {
		data, err := readRegularFile(file)
		if err != nil {
			return hooks, err
		}
		v, err := DecodeJSONValue(data)
		if err != nil || v.Kind != KindObject {
			continue
		}
		if merged, err := DeepMerge(hooks, v, false); err == nil {
			hooks = merged
		}
	}
	return hooks, nil
}

func readRegularFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, denied(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

// scanBundleSources runs the warn-only hidden-Unicode scan over every
// file_map SOURCE (pre-copy) entry, mirroring plugin_exporter.py:568-593:
// symlinks are skipped, directories walk via SecurityGate.ScanFiles, files
// via SecurityGate.ScanText (WARN_POLICY never blocks regardless of
// force -- force only affects file_map/plugin.json overwrite, never the
// scan). Only the total finding count is reported (no per-file detail).
func scanBundleSources(fileMap *FileMap, force bool) (total int) {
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
	return total
}

func (fm *FileMap) read(key string) ([]byte, os.FileMode, error) {
	src, _ := fm.Source(key)
	info, err := os.Lstat(src)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("it is no longer a regular file")
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(src)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", src, err)
	}
	return data, info.Mode(), nil
}

func writeBundleFiles(rw *rootfs.RootWriter, fileMap *FileMap, writes func(name string)) ([]string, error) {
	keys := fileMap.Keys()
	sort.Strings(keys)
	for _, key := range keys {
		if _, err := build.EnsureWithinRoot(rw.Dir(), key); err != nil {
			return nil, err
		}
		data, mode, err := fileMap.read(key)
		if err != nil {
			return nil, err
		}
		writes(key)
		if err := rw.WriteFile(key, data, mode); err != nil {
			return nil, err
		}
	}
	return keys, nil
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

func findPluginJSON(projectRoot string) (string, error) {
	for _, rel := range PluginJSONCandidates {
		p := filepath.Join(projectRoot, rel)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			return p, nil
		}
		if denied(err) != nil {
			return "", err
		}
	}
	return "", nil
}

func (b *Bundle) findOrSynthesizePluginJSON(w io.Writer) (JSONValue, error) {
	var parsed JSONValue
	var unreadable error
	if b.pluginJSON != "" {
		data, err := os.ReadFile(b.pluginJSON)
		if err != nil {
			return JSONValue{}, fmt.Errorf("read %s: %w", b.pluginJSON, err)
		}
		parsed, unreadable = DecodeJSONValue(data)
	}
	if err := b.opts.stopped(); err != nil {
		return JSONValue{}, err
	}
	if b.pluginJSON != "" {
		if unreadable == nil {
			return parsed, nil
		}
		ux.Warn(w, "Found plugin.json at %s but could not parse it: %v. Falling back to synthesis from apm.yml.", b.pluginJSON, unreadable)
	}
	if !b.opts.SuppressMissingPluginJSONInfo {
		ux.Info(w, "No plugin.json found; synthesising from apm.yml.")
	}
	m, err := Synthesize(b.opts.ApmYMLNode)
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
func embedPackLockfile(rw *rootfs.RootWriter, lf *lockfile.Lockfile, original *yaml.Node, target, format string) ([]string, error) {
	bundleFiles := map[string]string{}
	walkErr := fs.WalkDir(rw.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || p == lockName {
			return err
		}
		data, err := rw.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		bundleFiles[p] = hex.EncodeToString(sum[:])
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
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
	enriched, secrets, err := enrichLockfileForPackWithSecrets(lf, meta, original)
	if err != nil {
		return nil, err
	}
	if err := rw.WriteFile("apm.lock.yaml", enriched, 0o644); err != nil {
		return nil, err
	}
	return secrets, nil
}
