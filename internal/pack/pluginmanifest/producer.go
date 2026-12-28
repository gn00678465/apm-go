package pluginmanifest

import (
	"io"
	"slices"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/rootfs"
)

// ecosystems are the targets that have a plugin.json:
// PLUGIN_MANIFEST_ECOSYSTEMS (core/plugin_manifest.py:58).
var ecosystems = map[string]bool{"claude": true, "copilot": true}

// Manifests holds the absolute plugin.json paths Produce handled, by the
// outcome Write gave each, in the order apm.yml's targets name them: the
// Oracle's plugin_manifests payload (core/build_orchestrator.py:411-438).
type Manifests struct {
	Written []string
	Skipped []string
	DryRun  []string
}

func selected(targets []string) []string {
	var out []string
	for _, target := range targets {
		if ecosystems[target] && !slices.Contains(out, target) {
			out = append(out, target)
		}
	}
	return out
}

func Produce(w io.Writer, batch *rootfs.Batch, root *yaml.Node, targets []string, force, dryRun bool) (out Manifests, err error) {
	var say []func()
	for _, ecosystem := range selected(targets) {
		m, err := bundle.Synthesize(root)
		if err != nil {
			return out, err
		}

		if ecosystem == "claude" {
			servers, err := bundle.ReadMCPServers(batch.Root().Dir())
			if err != nil {
				return out, err
			}
			sanitized, dropped := bundle.SanitizeServers(servers)
			if err := batch.Halted(); err != nil {
				return out, err
			}
			bundle.PrintSecretWarning(w, dropped)
			m.MCPServers = &sanitized
		}

		path, outcome, lines, err := write(w, batch, ecosystem, m, force, dryRun)
		if err != nil {
			return out, err
		}
		say = append(say, lines...)
		switch outcome {
		case Written:
			out.Written = append(out.Written, path)
		case DryRun:
			out.DryRun = append(out.DryRun, path)
		default:
			out.Skipped = append(out.Skipped, path)
		}
	}
	for _, line := range say {
		line()
	}
	return out, nil
}
