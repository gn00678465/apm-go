package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/manifest"

	"github.com/apm-go/apm/internal/rootfs"
	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"
)

// ResolvedMCPServer is a self-defined MCP server after mf-013 resolution for
// one target's dispatch mode. Refused==true means the caller must not write
// this server at all (an unresolved ${input:} or ${VAR} in its URL).
type ResolvedMCPServer struct {
	Name      string
	Transport string
	Command   string
	Args      []string
	URL       string
	Env       map[string]string
	Headers   map[string]string
	Enabled   *yaml.Node // manifest.MCPDependency.Enabled, unresolved
	Fields    []manifest.MCPField
	Refused   bool
	Diags     []string
}

func envLookup(name string) (string, bool) {
	return os.LookupEnv(name)
}

func resolveMCPServer(s *manifest.MCPDependency, mode manifest.ResolveMode, envPos manifest.FieldPos, headerMode manifest.ResolveMode) *ResolvedMCPServer {
	r := &ResolvedMCPServer{Name: s.Name, Transport: s.Transport, Command: s.Command, Enabled: s.Enabled, Fields: s.Fields}

	if s.Args != nil {
		for _, a := range *s.Args {
			out, diags, refuse, _ := manifest.ResolvePlaceholders(a, mode, manifest.PosArgs, envLookup)
			r.Diags = append(r.Diags, diags...)
			if refuse {
				r.Refused = true
			}
			r.Args = append(r.Args, out)
		}
	}

	if len(s.Env) > 0 {
		r.Env = map[string]string{}
		for _, k := range sortedKeys(s.Env) {
			v := s.Env[k]
			out, diags, refuse, omit := manifest.ResolvePlaceholders(v, mode, envPos, envLookup)
			r.Diags = append(r.Diags, diags...)
			if refuse {
				r.Refused = true
				continue
			}
			if omit {
				continue
			}
			if mode == manifest.ResolveTranslate && !manifest.HasPlaceholder(v) {
				out = fmt.Sprintf("${%s}", k)
			}
			r.Env[k] = out
		}
	}

	if len(s.Headers) > 0 {
		r.Headers = map[string]string{}
		for _, k := range sortedKeys(s.Headers) {
			v := s.Headers[k]
			out, diags, refuse, omit := manifest.ResolvePlaceholders(v, headerMode, manifest.PosHeader, envLookup)
			r.Diags = append(r.Diags, diags...)
			if refuse {
				r.Refused = true
				continue
			}
			if omit {
				continue
			}
			r.Headers[k] = out
		}
	}

	if s.URL != "" {
		out, diags, refuse, _ := manifest.ResolvePlaceholders(s.URL, mode, manifest.PosURL, envLookup)
		r.Diags = append(r.Diags, diags...)
		if refuse {
			r.Refused = true
		}
		// manifest.ValidateMCP's embedded-credential guard only ever sees
		// the AUTHORED value (e.g. "${MCP_URL}", which has no literal "@"),
		// not what a placeholder resolves to at deploy time. If the actual
		// environment has MCP_URL=https://user:pass@host/mcp, bake-mode
		// resolution just substituted that credential in here -- refuse to
		// deploy it rather than let it reach a target's config file in
		// plaintext (found by codex review: this is the same
		// embedded-credential policy as ValidateMCP, applied at the point
		// a placeholder actually becomes a literal value).
		if strings.Contains(out, "@") {
			r.Refused = true
			r.Diags = append(r.Diags, fmt.Sprintf("mcp %q: resolved url contains embedded credentials; refusing to deploy", s.Name))
		}
		r.URL = out
	}

	return r
}

// consideredNames returns the set of MCP server names evaluated in this
// deploy run, for mergeMCPServers's redeploy-cleanup logic.
func consideredNames(prims []Primitive, entries map[string]map[string]any) map[string][]string {
	names := make(map[string][]string, len(prims))
	for _, p := range prims {
		names[p.Name] = p.mcpFieldNames(entries[p.Name])
	}
	return names
}

func (p Primitive) mcpFieldNames(entry map[string]any) []string {
	var names []string
	for _, f := range p.writtenMCPFields(entry) {
		names = append(names, f.Name)
	}
	return append(names, p.MCPFields...)
}

func (p Primitive) writtenMCPFields(entry map[string]any) []manifest.MCPField {
	if p.MCP == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(p.MCP.Fields), func(f manifest.MCPField) bool {
		_, reserved := manifest.MCPFieldAlias(f.Name)
		_, written := entry[f.Name]
		return reserved || !written
	})
}

// entryNames returns the server names that buildMCPEntries actually
// produced an entry for, i.e. the servers this target is about to write
// (excludes refused/skipped names), for MCPTarget.WriteMCP's written return.
func entryNames(entries map[string]map[string]any) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// mcpEntryBuilder converts a resolved server into a target-specific JSON/TOML
// entry. ok=false with a non-empty skipReason means the server is diagnosed
// and skipped (e.g. codex SSE); ok=false with an empty skipReason means the
// caller already diagnosed it (used for the shared refuse/https checks).
type mcpEntryBuilder func(r *ResolvedMCPServer) (entry map[string]any, ok bool, skipReason string)

func buildMCPEntries(target string, prims []Primitive, mode manifest.ResolveMode, envPos manifest.FieldPos, headerMode manifest.ResolveMode, build mcpEntryBuilder) (entries map[string]map[string]any, diags []string) {
	entries = map[string]map[string]any{}
	for _, p := range prims {
		s := p.MCP
		r := resolveMCPServer(s, mode, envPos, headerMode)
		diags = append(diags, r.Diags...)
		if r.Refused {
			diags = append(diags, fmt.Sprintf("mcp %q: refused (unresolved placeholder)", s.Name))
			continue
		}
		// A translate-mode URL that starts with an unresolved placeholder was
		// passed through verbatim by resolveMCPServer (design.md D4: runtime
		// resolves it, e.g. via GitHub Actions/Copilot's own secret/input
		// substitution) -- its eventual scheme is unknowable at deploy time.
		// Placeholders later in the URL do not hide a literal scheme such as
		// http://, so those URLs still go through the https guard.
		deferredToRuntime := remoteURLDeferredToRuntime(mode, r.URL)
		if r.Transport != "stdio" && !deferredToRuntime && !strings.HasPrefix(r.URL, "https://") {
			diags = append(diags, fmt.Sprintf("mcp %q: non-https remote URL, skipped", s.Name))
			continue
		}
		entry, ok, skipReason := build(r)
		if !ok {
			if skipReason != "" {
				diags = append(diags, fmt.Sprintf("mcp %q: %s", s.Name, skipReason))
			}
			continue
		}
		diags = append(diags, addMCPFields(target, r, entry)...)
		entries[s.Name] = entry
	}
	return entries, diags
}

func remoteURLDeferredToRuntime(mode manifest.ResolveMode, rawURL string) bool {
	if mode != manifest.ResolveTranslate {
		return false
	}
	return placeholderAtStart(rawURL)
}

func placeholderAtStart(s string) bool {
	if spans := manifest.ActionsSpans(s); len(spans) > 0 && spans[0][0] == 0 {
		return true
	}
	if loc := manifest.InputVarRe.FindStringIndex(s); loc != nil && loc[0] == 0 {
		return true
	}
	if loc := manifest.EnvVarRe.FindStringIndex(s); loc != nil && loc[0] == 0 {
		return true
	}
	return false
}

var managedMCPKeys = map[string]bool{
	"command": true, "args": true, "env": true, "headers": true,
	"url": true, "serverUrl": true, "httpUrl": true, "type": true, "id": true, "http_headers": true,
	"bearer_token_env_var": true, "env_http_headers": true,
	"environment": true, "enabled": true,
}

var codexManagedMCPKeys = func() map[string]bool {
	keys := map[string]bool{}
	for k := range managedMCPKeys {
		if k != "enabled" {
			keys[k] = true
		}
	}
	return keys
}()

// mergeMCPServers folds this run's entries into the existing servers map.
// considered is every server name evaluated this run, whether it ended up in
// entries or was refused/skipped -- those names are fully replaced (dropped
// entirely if refused/skipped, since a stale copy of a now-invalid server
// must not survive a redeploy). Names outside considered are left completely
// untouched: a server no longer declared is removed by install's stale-server
// cleanup (RemoveStaleMCPServers), which knows from the old lock which names
// apm-go wrote.
func mergeMCPServers(existing map[string]any, entries map[string]map[string]any, considered map[string][]string) map[string]any {
	merged := map[string]any{}
	for name, v := range existing {
		if _, now := considered[name]; !now {
			merged[name] = v
		}
	}
	for name, fields := range considered {
		entry, written := entries[name]
		if !written {
			continue
		}
		out := map[string]any{}
		if prev, ok := existing[name].(map[string]any); ok {
			for k, v := range prev {
				if !managedMCPKeys[k] && !slices.Contains(fields, k) {
					out[k] = v
				}
			}
		}
		for k, v := range entry {
			out[k] = v
		}
		merged[name] = out
	}
	return merged
}

// readExistingMCPRoot loads an existing merged-MCP-config root.
// A missing file starts fresh (root=empty map). Any other read failure (e.g.
// permission denied) or a file that exists but fails to parse is an error --
// silently discarding either would destroy whatever the user had, possibly
// including hand-authored foreign keys.
// It reads through a directory handle on projectDir rather than a joined path
// string: an MCP config can embed a resolved secret, and both the read that
// decides what to preserve and the write that follows must land on the file
// the project actually contains, not on whatever an ancestor swapped for a
// link between them (external audit 2026-09-08).
func readExistingMCPRoot(projectDir, rel string, isTOML bool) (map[string]any, error) {
	rw, err := rootfs.OpenRootWriter(projectDir)
	if err != nil {
		return nil, err
	}
	defer rw.Close()

	data, err := rw.ReadFile(rel)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, mcpFileFailed(projectDir, rel, fmt.Errorf("read existing %s: %w", rw.Path(rel), err))
	}
	unmarshal := unmarshalJSON
	if isTOML {
		unmarshal = toml.Unmarshal
	}
	root := map[string]any{}
	if err := unmarshal(data, &root); err != nil {
		return nil, &KeptMCPConfigError{fmt.Errorf("existing %s is not valid, refusing to overwrite: %w", rw.Path(rel), err)}
	}
	return root, nil
}

// writeMergedMCPJSON reads an existing JSON file at path (if any), merges
// entries (keyed by server name) into the map at topKey per mergeMCPServers,
// and writes the result with perm.
func writeMergedMCPJSON(projectDir, rel, topKey string, entries map[string]map[string]any, considered map[string][]string, perm os.FileMode) error {
	root, err := readExistingMCPRoot(projectDir, rel, false)
	if err != nil {
		return err
	}
	existing, _ := root[topKey].(map[string]any)
	root[topKey] = mergeMCPServers(existing, entries, considered)

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return writeMCPFile(projectDir, rel, data, perm)
}

// writeMCPFile writes data at rel under projectDir with perm enforced on
// every write, not just on create.
//
// The perm enforcement is the point: os.WriteFile's mode argument is only
// honored on create (POSIX open() semantics), so an existing file left at
// 0644 by a git checkout, or by a prior config another tool authored, would
// keep its old mode after a plain rewrite. A bake-mode MCP config can embed
// resolved secret values verbatim, so 0600 has to be re-asserted each time.
//
// rootfs.WriteFileAtomicMode supplies both halves of what this needs: the
// mode is forced (WriteFileAtomic's own mode-preserving behaviour would be
// exactly wrong here), and the file arrives by rename rather than by
// truncation, so a hard link planted at rel keeps its own contents. The
// previous chmod/WriteFile/chmod sequence had neither property.
func writeMCPFile(projectDir, rel string, data []byte, perm os.FileMode) error {
	rw, err := rootfs.OpenRootWriter(projectDir)
	if err != nil {
		return err
	}
	defer rw.Close()
	return writeMCPBytes(rw, rel, data, perm)
}
