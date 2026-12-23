package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/marketplace/authoring"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

var beforeProjectWrite = func(path string) error { return nil }

func writeProjectManifest(content []byte) error {
	err := beforeProjectWrite("apm.yml")
	if err == nil {
		err = replaceManifestFile(content)
	}
	if err != nil {
		return fmt.Errorf("write apm.yml: %w", err)
	}
	return nil
}

func replaceManifestFile(content []byte) error {
	path, err := filepath.EvalSymlinks("apm.yml")
	if errors.Is(err, fs.ErrNotExist) {
		return os.WriteFile("apm.yml", content, 0o644)
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return authoring.WriteFileKeepingModeAndOwner(path, content)
}

func (o installOutcome) manifestToWrite(source []byte) ([]byte, error) {
	if len(o.packages) == 0 {
		return nil, nil
	}
	content := source
	crlf := bytes.Contains(source, []byte("\r\n")) && bytes.Count(source, []byte("\r\n")) == bytes.Count(source, []byte("\n"))
	if crlf {
		content = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
		doc, err := yamlcore.SafeLoad(content)
		if err != nil {
			return nil, fmt.Errorf("parse apm.yml: %w", err)
		}
		o.node = doc
	}
	before := cloneNode(o.node)
	edits, err := persistPackagesToManifest(o.node, o.packages, o.effectiveSubsets, o.dev)
	if err != nil {
		return nil, fmt.Errorf("update apm.yml: %w", err)
	}
	if lockfile.NodesEqual(before, o.node) {
		return nil, nil
	}
	for i, e := range edits {
		if content == nil {
			break
		}
		if e.op == yamlcore.SeqTake && i+1 < len(edits) && edits[i+1].op == yamlcore.SeqAdd {
			e.entry = edits[i+1].entry
		}
		content = e.apply(content)
	}
	if got, err := yamlcore.SafeLoad(content); content == nil || err != nil || !sameYAML(got, o.node) {
		if content, err = yamlcore.SafeDump(o.node); err != nil {
			return nil, fmt.Errorf("serialize apm.yml: %w", err)
		}
	}
	if crlf {
		content = bytes.ReplaceAll(content, []byte("\n"), []byte("\r\n"))
	}
	return content, nil
}

type manifestEdit struct {
	op      yamlcore.SeqOp
	section string
	idx     int
	entry   *yamllib.Node
}

func (e manifestEdit) apply(src []byte) []byte {
	doc, err := yamlcore.SafeLoad(src)
	if err != nil || doc.Kind != yamllib.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	path := []string{e.section, "apm"}
	last := e.op == yamlcore.SeqTake && e.idx == 0
	if seq := findApmSeq(root, e.section); seq != nil && seq.Kind == yamllib.SequenceNode {
		if e.op == yamlcore.SeqSet {
			if node, value, ok := changedScalar(seq.Content[e.idx], e.entry); ok {
				if out, ok := yamlcore.ReplaceScalarValue(src, node, value); ok {
					return out
				}
			}
		}
		last = last && len(seq.Content) == 1
		if out, ok, err := yamlcore.SpliceSequenceElement(src, doc, path, e.op, e.idx, e.entry); err != nil {
			return nil
		} else if ok && !last {
			return out
		} else if ok {
			if doc, err = yamlcore.SafeLoad(out); err != nil {
				return nil
			}
			src, root = out, doc.Content[0]
		}
	}
	seq, path := findOrCreateApmSeq(root, e.section)
	switch {
	case e.op == yamlcore.SeqAdd:
		seq.Content = append(seq.Content, e.entry)
		seq.Style &^= yamllib.FlowStyle
	case e.op == yamlcore.SeqSet:
		seq.Content[e.idx] = e.entry
	case len(seq.Content) > 0:
		seq.Content = slices.Delete(seq.Content, e.idx, e.idx+1)
	}
	out, ok, err := yamlcore.PatchMappingPath(src, doc, path)
	if err != nil || !ok {
		return nil
	}
	return out
}

func sameYAML(a, b *yamllib.Node) bool {
	return a.Kind == b.Kind && a.ShortTag() == b.ShortTag() && a.Value == b.Value && slices.EqualFunc(a.Content, b.Content, sameYAML)
}

func changedScalar(before, after *yamllib.Node) (node *yamllib.Node, value string, ok bool) {
	if before.Kind != after.Kind || len(before.Content) != len(after.Content) {
		return nil, "", false
	}
	if before.Kind == yamllib.ScalarNode {
		return before, after.Value, before.Value != after.Value
	}
	for i := range before.Content {
		if lockfile.NodesEqual(before.Content[i], after.Content[i]) {
			continue
		}
		if ok {
			return nil, "", false
		}
		if node, value, ok = changedScalar(before.Content[i], after.Content[i]); !ok {
			return nil, "", false
		}
	}
	return node, value, ok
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
