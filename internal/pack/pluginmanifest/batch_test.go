package pluginmanifest

import (
	"errors"
	"io"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/rootfs"
)

func inBatch(dir string, run func(*rootfs.Batch) error) error {
	batch, err := rootfs.OpenBatch(dir)
	if err != nil {
		return err
	}
	defer batch.Close()
	if err := run(batch); err != nil {
		return errors.Join(err, batch.Undo())
	}
	return errors.Join(batch.Finish()...)
}

func writeAt(w io.Writer, dir, ecosystem string, m *bundle.PluginManifest, force, dryRun bool) (path string, outcome Outcome, err error) {
	err = inBatch(dir, func(batch *rootfs.Batch) error {
		var say []func()
		path, outcome, say, err = write(w, batch, ecosystem, m, force, dryRun)
		for _, line := range say {
			line()
		}
		return err
	})
	return path, outcome, err
}

func produceAt(w io.Writer, dir string, root *yaml.Node, targets []string, force, dryRun bool) (out Manifests, err error) {
	err = inBatch(dir, func(batch *rootfs.Batch) error {
		out, err = Produce(w, batch, root, targets, force, dryRun)
		return err
	})
	return out, err
}
