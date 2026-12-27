package manifest

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/yamlcore"
)

func RemovePackagesFromManifest(src []byte, doc *yaml.Node, identities map[string]bool) (out []byte, removed map[string]bool, err error) {
	removed = map[string]bool{}
	if len(identities) == 0 {
		return src, removed, nil
	}

	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return src, removed, nil
	}

	prodPlan := planSequenceRemoval(root, []string{"dependencies", "apm"}, identities, removed)
	devPlan := planSequenceRemoval(root, []string{"devDependencies", "apm"}, identities, removed)

	var ops []func(cur []byte) ([]byte, error)

	if prodPlan != nil {
		plan := prodPlan
		ops = append(ops, func(cur []byte) ([]byte, error) {
			return removeSeqIndices(cur, doc, []string{"dependencies", "apm"}, plan.indices)
		})
	}
	if devPlan != nil {
		plan := devPlan
		deleteWholeWrapper := len(plan.indices) == plan.total && devMappingHasOnlyApmKey(root)
		ops = append(ops, func(cur []byte) ([]byte, error) {
			return applyDevRemoval(cur, doc, plan, deleteWholeWrapper)
		})
	}

	cur := src
	for _, op := range ops {
		if doc, err = yamlcore.SafeLoad(cur); err != nil {
			return nil, nil, err
		}
		if cur, err = op(cur); err != nil {
			return nil, nil, err
		}
	}
	return cur, removed, nil
}

// seqRemovalPlan describes which elements of one apm.yml dependency sequence
// (dependencies.apm or devDependencies.apm) are to be removed.
type seqRemovalPlan struct {
	total   int // total elements currently in the sequence
	indices []int
}

// planSequenceRemoval walks path (e.g. ["dependencies","apm"]) within root,
// parses each of its entries into a DependencyReference (reusing the same
// dict/string parsers validateDepBlock's "apm" branch uses), and collects
// the indices whose IdentityKey() (or, for a local-path entry, the synthetic
// "local:<path>" key) is in identities -- marking each matched
// identity as found in removed. Returns nil when the sequence doesn't
// exist, isn't a block-style sequence, or has no matches (nothing to do).
func planSequenceRemoval(root *yaml.Node, path []string, identities map[string]bool, removed map[string]bool) *seqRemovalPlan {
	cur := root
	for i, key := range path {
		idx := findKeyIndex(cur, key)
		if idx == -1 {
			return nil
		}
		val := cur.Content[idx+1]
		if i == len(path)-1 {
			if val.Kind != yaml.SequenceNode {
				return nil
			}
			plan := &seqRemovalPlan{total: len(val.Content)}
			for elIdx, entry := range val.Content {
				ref, perr := parseApmSeqEntry(entry, elIdx)
				if perr != nil {
					// Malformed/unparseable entry: leave it alone rather
					// than fail the whole removal.
					continue
				}
				idKey := ref.IdentityKey()
				if idKey == "" && ref.IsLocal {
					// A local-path entry deliberately has no IdentityKey()
					// (matching deploy.DepRefKey). Mirror cmd/apm-go's
					// uninstallIdentity synthetic "local:<path>" key so a
					// caller can still name a local dependency for removal
					// (ag-23).
					idKey = "local:" + ref.LocalPath
				}
				if idKey == "" || !identities[idKey] {
					continue
				}
				plan.indices = append(plan.indices, elIdx)
				removed[idKey] = true
			}
			if len(plan.indices) == 0 {
				return nil
			}
			return plan
		}
		if val.Kind != yaml.MappingNode {
			return nil
		}
		cur = val
	}
	return nil
}

func parseApmSeqEntry(entry *yaml.Node, idx int) (*DependencyReference, error) {
	switch entry.Kind {
	case yaml.MappingNode:
		return ParseDepDict(entry, idx)
	case yaml.ScalarNode:
		return ParseDepString(entry.Value)
	default:
		return nil, fmt.Errorf("dependency entry %d: unsupported node kind", idx)
	}
}

func findKeyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// devMappingHasOnlyApmKey reports whether root's devDependencies mapping
// contains exactly one key ("apm") and nothing else.
func devMappingHasOnlyApmKey(root *yaml.Node) bool {
	idx := findKeyIndex(root, "devDependencies")
	if idx == -1 {
		return false
	}
	val := root.Content[idx+1]
	if val.Kind != yaml.MappingNode {
		return false
	}
	return len(val.Content) == 2 && val.Content[0].Value == "apm"
}

func applyDevRemoval(src []byte, doc *yaml.Node, plan *seqRemovalPlan, deleteWholeWrapper bool) ([]byte, error) {
	if len(plan.indices) == plan.total {
		path := []string{"devDependencies", "apm"}
		if deleteWholeWrapper {
			path = []string{"devDependencies"}
		}
		out, ok, err := yamlcore.RemoveMappingKey(src, doc, path)
		if err != nil {
			return nil, fmt.Errorf("remove %v: %w", path, err)
		}
		if !ok {
			return nil, fmt.Errorf("%v: unexpected document shape while removing", path)
		}
		return out, nil
	}
	return removeSeqIndices(src, doc, []string{"devDependencies", "apm"}, plan.indices)
}

func removeSeqIndices(src []byte, doc *yaml.Node, path []string, indices []int) ([]byte, error) {
	out, ok, err := yamlcore.RemoveSequenceElements(src, doc, path, indices)
	if err != nil {
		return nil, fmt.Errorf("remove from %s: %w", strings.Join(path, "."), err)
	}
	if !ok {
		return nil, fmt.Errorf("remove from %s: unexpected document shape", strings.Join(path, "."))
	}
	return out, nil
}
