package lockfile

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/manifest"
)

var commitSHARegex = regexp.MustCompile(`^[0-9a-f]{40}$`)

// validatePathComponent rejects lockfile-sourced path components that would
// escape their on-disk root. repo_url / virtual_path drive apm_modules/<key>
// (extraction + git materialization); deployed_file paths are joined onto the
// project root for hashing. A tampered ".." / absolute / Windows-volume value
// MUST fail closed (req-sc-002 / §10.4 lockfile tampering) rather than let a
// later filepath.Join write or read outside the intended root.
func validatePathComponent(field, value string) error {
	if value == "" {
		return nil
	}
	if isAbsolutePathValue(value) {
		return fmt.Errorf("lockfile: %s %q must be a relative path (absolute path rejected)", field, value)
	}
	return validateNoDotDotSegments(field, value)
}

// isAbsolutePathValue reports whether value is an OS-absolute path in any
// recognized form (POSIX, Windows drive-letter, or Windows volume/UNC).
func isAbsolutePathValue(value string) bool {
	norm := strings.ReplaceAll(value, "\\", "/")
	return path.IsAbs(norm) || filepath.IsAbs(value) || filepath.VolumeName(filepath.FromSlash(value)) != ""
}

func validateNoDotDotSegments(field, value string) error {
	norm := strings.ReplaceAll(value, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("lockfile: %s %q must not contain \"..\" path segments", field, manifest.SafeSource(value))
		}
	}
	return nil
}

// validateRepoURLAbsoluteness enforces this task's approved design: only a
// "git"-sourced dependency may carry an absolute repo_url -- mkt-025's
// local-marketplace fast path (and a plain `apm install /abs/path` local git
// dependency) legitimately resolve to one and must round-trip through a
// later `apm install` read (install.go's ResolvedDep.RepoURL is ALWAYS the
// absolute canonical for this case, regardless of whether apm.yml persisted
// a relativized or absolute form -- see cmd/apm-go's localPathForManifest). A
// non-"git" source -- in particular "registry" (req-sc-002 / lockfile
// tampering §10.4, TestParseLockfile_RejectsPathTraversal's "repo_url
// absolute" case) -- must never carry an absolute repo_url: that would let a
// materialization step treat a package-registry identifier as an arbitrary
// filesystem path. Called AFTER parseLockedDep's field loop completes (not
// inline, unlike every other validatePathComponent call site) because this
// decision needs d.Source, and apm's own lockfile writer emits "repo_url"
// before "source" (write.go's fixed field order) -- so d.Source is not yet
// populated at the point "repo_url" is encountered in the YAML.
func validateRepoURLAbsoluteness(repoURL, source string) error {
	if repoURL == "" || !isAbsolutePathValue(repoURL) {
		return nil
	}
	if source == "git" {
		return nil
	}
	return fmt.Errorf("lockfile: dependency repo_url %q must be a relative path (absolute path rejected)", repoURL)
}

// ParseLockfile parses a validated yaml.Node into a Lockfile.
// The node must have been loaded via SafeLoad.
func ParseLockfile(doc *yaml.Node) (*Lockfile, error) {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("lockfile: expected document node")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("lockfile: top-level must be a mapping")
	}

	lf := &Lockfile{}
	bundled := map[string]bool{}
	for i := 0; i < len(root.Content)-1; i += 2 {
		key := root.Content[i].Value
		val := root.Content[i+1]

		switch key {
		case "lockfile_version":
			lf.Version = val.Value
		case "generated_at":
			lf.GeneratedAt = val.Value
		case "apm_version":
			lf.APMVersion = val.Value
		case "dependencies":
			if val.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("lockfile: dependencies must be a sequence")
			}
			for j, entry := range val.Content {
				dep, err := parseLockedDep(entry, j)
				if err != nil {
					return nil, err
				}
				lf.Dependencies = append(lf.Dependencies, *dep)
			}
		case "local_deployed_files":
			if val.Kind == yaml.SequenceNode {
				for _, item := range val.Content {
					if err := validatePathComponent("local_deployed_files entry", item.Value); err != nil {
						return nil, err
					}
					lf.LocalDeployedFiles = append(lf.LocalDeployedFiles, item.Value)
				}
			}
		case "local_deployed_file_hashes":
			if val.Kind == yaml.MappingNode {
				lf.LocalDeployedHashes = make(map[string]string)
				for j := 0; j < len(val.Content)-1; j += 2 {
					if err := validatePathComponent("local_deployed_file_hashes path", val.Content[j].Value); err != nil {
						return nil, err
					}
					lf.LocalDeployedHashes[val.Content[j].Value] = val.Content[j+1].Value
				}
			}
		case "local_staged_files":
			if val.Kind == yaml.SequenceNode {
				for _, item := range val.Content {
					if err := validatePathComponent("local_staged_files entry", item.Value); err != nil {
						return nil, err
					}
					lf.LocalStagedFiles = append(lf.LocalStagedFiles, item.Value)
				}
			}
		case "local_staged_file_hashes":
			if val.Kind == yaml.MappingNode {
				lf.LocalStagedHashes = make(map[string]string)
				for j := 0; j < len(val.Content)-1; j += 2 {
					if err := validatePathComponent("local_staged_file_hashes path", val.Content[j].Value); err != nil {
						return nil, err
					}
					lf.LocalStagedHashes[val.Content[j].Value] = val.Content[j+1].Value
				}
			}
		case "mcp_servers":
			if val.Kind == yaml.SequenceNode {
				for _, item := range val.Content {
					lf.MCPServers = append(lf.MCPServers, item.Value)
				}
			}
		case "deployments":
			if val.Kind == yaml.SequenceNode {
				lf.PathTargets = make(map[string]string)
				for _, row := range val.Content {
					if row.Kind != yaml.MappingNode {
						continue
					}
					fields := buildOriginalPairs(row)
					kind, target, value := fields["kind"], fields["target"], fields["value"]
					if kind.val != nil && kind.val.Value == "project-relative" && target.val != nil && value.val != nil {
						lf.PathTargets[value.val.Value] = target.val.Value
						if active := fields["active_owner"].val; active != nil && active.Value == bundleOwner {
							bundled[value.val.Value] = true
						}
					}
				}
			}
		case "mcp_configs":
			if val.Kind == yaml.MappingNode {
				lf.MCPConfigs = make(map[string]*yaml.Node)
				for j := 0; j < len(val.Content)-1; j += 2 {
					// Typed as the Oracle's loader reads its own lock, so a
					// plain 1e3 it wrote is the string apm.yml declared.
					lf.MCPConfigs[val.Content[j].Value] = manifest.PyYAML11Value(val.Content[j+1])
				}
			}
		case "mcp_config_provenance":
			if val.Kind == yaml.MappingNode {
				lf.MCPConfigProvenance = make(map[string]MCPOwners)
				for j := 0; j < len(val.Content)-1; j += 2 {
					owner := val.Content[j+1]
					switch owner.Kind {
					case yaml.ScalarNode:
						lf.MCPConfigProvenance[val.Content[j].Value] = MCPOwners{Names: []string{owner.Value}}
					case yaml.SequenceNode:
						names := []string{}
						for _, item := range owner.Content {
							names = append(names, item.Value)
						}
						lf.MCPConfigProvenance[val.Content[j].Value] = MCPOwners{Names: names, List: true}
					}
				}
			}
		case "hook_configs":
			if val.Kind == yaml.MappingNode {
				lf.HookConfigs = make(map[string]map[string]string)
				for j := 0; j < len(val.Content)-1; j += 2 {
					hashes, sources := make(map[string]string), val.Content[j+1]
					for k := 0; sources.Kind == yaml.MappingNode && k < len(sources.Content)-1; k += 2 {
						hashes[sources.Content[k].Value] = sources.Content[k+1].Value
					}
					if len(hashes) > 0 {
						lf.HookConfigs[val.Content[j].Value] = hashes
					}
				}
			}
		case "mcp_target_servers":
			if val.Kind == yaml.MappingNode {
				lf.MCPTargetServers = make(map[string][]string)
				for j := 0; j < len(val.Content)-1; j += 2 {
					servers := []string{}
					if val.Content[j+1].Kind == yaml.SequenceNode {
						for _, item := range val.Content[j+1].Content {
							servers = append(servers, item.Value)
						}
					}
					lf.MCPTargetServers[val.Content[j].Value] = servers
				}
			}
		}
	}

	for _, f := range lf.LocalDeployedFiles {
		if bundled[f] {
			lf.addBundleFile(f)
			for i := range lf.Dependencies {
				dep := &lf.Dependencies[i]
				dep.DeployedFiles = slices.DeleteFunc(dep.DeployedFiles, func(p string) bool { return p == f })
				delete(dep.DeployedHashes, f)
			}
		}
	}

	maps.DeleteFunc(lf.LocalStagedHashes, func(f, _ string) bool { return !slices.Contains(lf.LocalStagedFiles, f) })

	if lf.Version == "" {
		return nil, fmt.Errorf("lockfile: missing lockfile_version")
	}
	if lf.Version != "1" && lf.Version != "2" {
		hint := "delete apm.lock.yaml, then run 'apm-go install' to regenerate it from apm.yml (deleting the lockfile re-resolves unpinned or branch-tracking dependencies, so previously pinned commits are lost)"
		return nil, fmt.Errorf("lockfile: unsupported lockfile_version %q (supported versions: 1, 2); %s", lf.Version, EndWithInstallNote(hint, "apm-go install"))
	}

	return lf, nil
}

func parseLockedDep(node *yaml.Node, idx int) (*LockedDep, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("lockfile: dependency %d must be a mapping", idx)
	}

	// The Oracle writes depth only when it is not 1.
	d := &LockedDep{Depth: 1}
	for i := 0; i < len(node.Content)-1; i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]

		switch key {
		case "repo_url":
			// Absoluteness is validated AFTER the loop (validateRepoURLAbsoluteness
			// below), once d.Source is known -- only the ".." segment check
			// applies unconditionally here.
			if err := validateNoDotDotSegments("dependency repo_url", val.Value); err != nil {
				return nil, err
			}
			d.RepoURL = val.Value
		case "alias":
			alias, err := manifest.ParseAliasField(val)
			if err != nil {
				return nil, lockAliasError(val)
			}
			d.Alias = alias
		case "name":
			d.Name = val.Value
		case "local_path":
			d.LocalPath = val.Value
		case "host":
			d.Host = val.Value
		case "port":
			if n, err := strconv.Atoi(val.Value); err == nil && n > 0 {
				d.Port = n
			}
		case "registry_prefix":
			d.RegistryPrefix = val.Value
		case "virtual_path":
			if err := validatePathComponent("dependency virtual_path", val.Value); err != nil {
				if rel := strings.TrimLeft(val.Value, `/\`); rel != val.Value && validatePathComponent("dependency virtual_path", rel) == nil {
					hint := fmt.Sprintf("change it to %q, or delete apm.lock.yaml, then run 'apm-go install'", rel)
					return nil, fmt.Errorf("%w. An earlier apm-go wrote it for a 'path:' with a leading separator: %s", err, EndWithInstallNote(hint, "apm-go install"))
				}
				return nil, err
			}
			d.VirtualPath = val.Value
		case "source":
			d.Source = val.Value
		case "constraint":
			d.Constraint = val.Value
		case "resolved_tag":
			d.ResolvedTag = val.Value
		case "resolved_commit":
			if val.Value != "" && !commitSHARegex.MatchString(val.Value) {
				return nil, fmt.Errorf("lockfile: dependency %d has invalid resolved_commit %q (expected 40-char hex)", idx, val.Value)
			}
			d.ResolvedCommit = val.Value
		case "resolved_ref":
			d.ResolvedRef = val.Value
		case "resolved_url":
			d.ResolvedURL = val.Value
		case "resolved_hash":
			d.ResolvedHash = val.Value
		case "resolved_by":
			d.ResolvedBy = val.Value
		case "resolved_at":
			d.ResolvedAt = val.Value
		case "version":
			d.Version = val.Value
		case "depth":
			if n, err := strconv.Atoi(val.Value); err == nil && n >= 0 {
				d.Depth = n
			}
		case "tree_sha256":
			d.TreeSHA256 = val.Value
		case "content_hash":
			d.ContentHash = val.Value
		case "directory_hash":
			d.DirectoryHash = val.Value
		case "skill_subset":
			if val.Kind == yaml.SequenceNode {
				for _, s := range val.Content {
					d.SkillSubset = append(d.SkillSubset, s.Value)
				}
			}
		case "target_subset":
			if val.Kind == yaml.SequenceNode {
				for _, s := range val.Content {
					d.TargetSubset = append(d.TargetSubset, s.Value)
				}
			}
		case "deployed_files":
			if val.Kind == yaml.SequenceNode {
				for _, f := range val.Content {
					if err := validatePathComponent("deployed_files entry", f.Value); err != nil {
						return nil, err
					}
					d.DeployedFiles = append(d.DeployedFiles, f.Value)
				}
			}
		case "deployed_file_hashes":
			if val.Kind == yaml.MappingNode {
				d.DeployedHashes = make(map[string]string)
				for j := 0; j < len(val.Content)-1; j += 2 {
					if err := validatePathComponent("deployed_file_hashes path", val.Content[j].Value); err != nil {
						return nil, err
					}
					d.DeployedHashes[val.Content[j].Value] = val.Content[j+1].Value
				}
			}
		case "discovered_via":
			d.DiscoveredVia = val.Value
		case "marketplace_plugin_name":
			d.MarketplacePluginName = val.Value
		case "source_url":
			d.SourceURL = val.Value
		case "source_digest":
			d.SourceDigest = val.Value
		case "package_type":
			d.PackageType = val.Value
		case "is_virtual":
			d.IsVirtual = pyTrue(val)
		case "is_insecure":
			d.IsInsecure = pyTrue(val)
		case "allow_insecure":
			d.AllowInsecure = pyTrue(val)
		}
	}

	if err := validateRepoURLAbsoluteness(d.RepoURL, d.Source); err != nil {
		return nil, err
	}

	return d, nil
}

// pyTrue reads a boolean field as the Oracle's lock reader does: PyYAML
// loads the YAML 1.1 spellings of true, and the field is taken as given
// (deps/lockfile.py:532,548-549).
func pyTrue(val *yaml.Node) bool {
	if val.Kind != yaml.ScalarNode || val.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0 {
		return false
	}
	switch val.Value {
	case "yes", "Yes", "YES", "true", "True", "TRUE", "on", "On", "ON":
		return true
	}
	return false
}

// lockAliasError is the Oracle's refusal of a lock entry's alias
// (deps/lockfile.py:286-296): the alias names a directory below apm_modules,
// so a lock that names another package's directory, or one outside, is not
// read at all. The value is Python's repr() of what the lock holds.
func lockAliasError(val *yaml.Node) error {
	raw := val.Value
	if val.Kind != yaml.ScalarNode {
		raw = "<" + val.ShortTag() + ">"
	} else if val.ShortTag() == "!!str" {
		raw = manifest.PyRepr(val.Value)
	}
	return fmt.Errorf("Invalid lockfile dependency alias %s. Restore a known-good apm.lock.yaml from version control or correct this entry's alias to its intended placement. Do not delete content at a rejected alias destination.", raw)
}
