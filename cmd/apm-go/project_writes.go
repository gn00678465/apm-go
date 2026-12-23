package main

import (
	"fmt"
	"os"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

var beforeProjectWrite = func(path string) error { return nil }

func writeProjectManifest(content []byte) error {
	err := beforeProjectWrite("apm.yml")
	if err == nil {
		err = os.WriteFile("apm.yml", content, 0o644)
	}
	if err != nil {
		return fmt.Errorf("write apm.yml: %w", err)
	}
	return nil
}

func (o installOutcome) manifestToWrite() ([]byte, error) {
	if len(o.packages) == 0 {
		return nil, nil
	}
	before := cloneNode(o.node)
	if err := persistPackagesToManifest(o.node, o.packages, o.effectiveSubsets, o.dev); err != nil {
		return nil, fmt.Errorf("update apm.yml: %w", err)
	}
	if lockfile.NodesEqual(before, o.node) {
		return nil, nil
	}
	content, err := yamlcore.SafeDump(o.node)
	if err != nil {
		return nil, fmt.Errorf("serialize apm.yml: %w", err)
	}
	return content, nil
}

func cloneNode(n *yamllib.Node) *yamllib.Node {
	c := *n
	c.Content = make([]*yamllib.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = cloneNode(child)
	}
	return &c
}

func (r *installRun) printManifestUpdated() {
	if r.newPackages > 0 {
		ux.Success(os.Stdout, "Updated apm.yml with %d new package(s)", r.newPackages)
		return
	}
	ux.Success(os.Stdout, "Updated apm.yml dependency entries")
}
