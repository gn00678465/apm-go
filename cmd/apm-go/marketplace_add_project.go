package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

const marketplaceAddLong = `Register a marketplace source.

By default the marketplace is registered for you alone, in
~/.apm/marketplaces.json. With --scope project it is written to
'marketplaces:' in the apm.yml of the current directory instead, so everyone
who installs the project has it. SOURCE is then no relative path and no URL
with a query string. Put a path that starts with ~/ in quotes ("~/shop"), or
your shell replaces ~ with your own home directory.

Once apm.yml has 'marketplaces:', the dependencies of your dependencies can
use only the marketplaces it lists, not the ones you registered.`

type marketplaceAddTarget struct {
	inProject bool
	label     string
}

func (t marketplaceAddTarget) announce(w io.Writer) {
	if t.inProject {
		ux.Progress(w, "Adding marketplace '%s' to apm.yml...", t.label)
		return
	}
	ux.Progress(w, "Registering marketplace '%s'...", t.label)
}

func (t marketplaceAddTarget) failed(reason, remedy string) error {
	if t.inProject {
		return t.refused(fmt.Errorf("%s. %s, then run 'apm-go marketplace add --scope project' again.", reason, remedy))
	}
	return fmt.Errorf("Failed to register marketplace '%s': %s. %s, then run 'apm-go marketplace add' again.", t.label, reason, remedy)
}

func (t marketplaceAddTarget) fetchFailed(src *marketplace.MarketplaceSource, err error) error {
	remedy := "Check the source"
	var rejected *marketplace.RewriteRejectedError
	if errors.As(err, &rejected) {
		remedy = "Correct the matching Git configuration"
	}
	return t.failed(marketplace.FetchReason(src, err), remedy)
}

func (t marketplaceAddTarget) refused(err error) error {
	var invalid *manifest.MarketplacesError
	if errors.As(err, &invalid) || errors.Is(err, gitops.ErrInterrupted) {
		return err
	}
	return fmt.Errorf("Failed to add marketplace '%s' to apm.yml: %w", t.label, err)
}

type projectMarketplace struct{ name, source, ref string }

func (m projectMarketplace) fields() [][2]string {
	return [][2]string{{"name", m.name}, {"source", m.source}, {"ref", m.ref}}
}

func (m projectMarketplace) node() *yamllib.Node {
	entry := &yamllib.Node{Kind: yamllib.MappingNode, Tag: "!!map"}
	for _, field := range m.fields() {
		if field[1] != "" {
			entry.Content = append(entry.Content, textNode(field[0]), textNode(field[1]))
		}
	}
	return entry
}

func textNode(value string) *yamllib.Node {
	n := &yamllib.Node{Kind: yamllib.ScalarNode, Tag: "!!str", Value: value}
	if manifest.PyYAMLResolve(value) != "!!str" {
		n.Style = yamllib.SingleQuotedStyle
	}
	return n
}

func (m projectMarketplace) check(src *marketplace.MarketplaceSource) (*marketplace.MarketplaceSource, error) {
	if u, err := url.Parse(src.URL); err == nil && src.Kind() != marketplace.KindLocal && (u.RawQuery != "" || u.ForceQuery) {
		return nil, fmt.Errorf("%s has a query string, which may hold a secret and which --scope project does not write to apm.yml. To use this source, leave out --scope project; it is then registered for you alone.", marketplace.SafeSourceURL(src.URL))
	}
	m.name = "marketplace"
	read, err := marketplace.ParseDeclaration(m.node())
	if err != nil {
		return nil, err
	}
	_, _, err = readProjectMarketplaces()
	return read, err
}

func readProjectMarketplaces() (content []byte, doc *yamllib.Node, err error) {
	content, err = yamlcore.ReadFile("apm.yml", true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errors.New("there is no apm.yml in this directory. Run 'apm-go init' to create one, or leave out --scope project to register the marketplace for you alone.")
	}
	if err != nil {
		return nil, nil, err
	}
	doc, err = parseProjectMarketplaces(content)
	return content, doc, err
}

func parseProjectMarketplaces(content []byte) (*yamllib.Node, error) {
	invalid := func(reason any) error {
		return &manifest.MarketplacesError{Text: fmt.Sprintf("Failed to parse apm.yml: %v", reason)}
	}
	doc, err := yamlcore.SafeLoad(content)
	if err != nil {
		return nil, invalid(err)
	}
	root := doc.Content[0]
	if root.Kind != yamllib.MappingNode {
		return nil, invalid("expected a mapping")
	}
	if err := refuseRepeated(root, "marketplaces"); err != nil {
		return nil, invalid(err)
	}
	list := mappingField(root, "marketplaces")
	if list != nil && list.Kind == yamllib.SequenceNode {
		for i, entry := range list.Content {
			if err := refuseRepeated(entry, "name", "source", "ref"); err != nil {
				return nil, invalid(fmt.Sprintf("Invalid marketplaces[%d] in apm.yml: %v", i, err))
			}
		}
	}
	_, err = marketplace.ParseDeclarations(list, nil)
	return doc, err
}

func refuseRepeated(mapping *yamllib.Node, keys ...string) error {
	seen := map[string]bool{}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		key := mapping.Content[i].Value
		if seen[key] && slices.Contains(keys, key) {
			return fmt.Errorf("it has the key '%s' more than once", key)
		}
		seen[key] = true
	}
	return nil
}

func (m projectMarketplace) write() (done string, err error) {
	content, doc, err := readProjectMarketplaces()
	if err != nil {
		return "", err
	}
	if _, err := marketplace.ParseDeclaration(m.node()); err != nil {
		return "", fmt.Errorf("%w. Give it another name with --name.", err)
	}
	edited, replaced, err := m.addTo(content, doc)
	if err != nil {
		return "", err
	}
	if bytes.Equal(edited, content) {
		return "is already in apm.yml", gitops.Stopped()
	}
	done = "added to apm.yml"
	if replaced {
		done = "updated in apm.yml"
	}
	return done, writeProjectManifest(edited)
}

func (m projectMarketplace) addTo(content []byte, doc *yamllib.Node) (edited []byte, replaced bool, err error) {
	if breaks := bytes.Count(content, []byte("\r\n")); breaks > 0 && breaks == bytes.Count(content, []byte("\n")) {
		content = bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
		if doc, err = parseProjectMarketplaces(content); err != nil {
			return nil, false, err
		}
		edited, replaced, err = m.addTo(content, doc)
		return bytes.ReplaceAll(edited, []byte("\n"), []byte("\r\n")), replaced, err
	}
	path := []string{"marketplaces"}
	want := cloneNode(doc)
	list := marketplacesList(want.Content[0])
	at := -1
	for i, entry := range list.Content {
		if strings.EqualFold(strings.TrimSpace(mappingField(entry, "name").Value), m.name) {
			at = i
		}
	}
	op, entry := yamlcore.SeqAdd, m.node()
	if at < 0 {
		list.Content = append(list.Content, entry)
	} else {
		op, entry = yamlcore.SeqSet, list.Content[at]
		m.update(entry)
		if yamlcore.SameValue(want, doc) {
			return content, true, nil
		}
		if edited := replaceValues(content, marketplacesList(doc.Content[0]).Content[at], entry); holdsMarketplaces(edited, want) {
			return edited, true, nil
		}
	}
	edited, ok, err := yamlcore.SpliceSequenceElement(content, doc, path, op, at, entry)
	switch {
	case ok || err != nil:
	case len(list.Content) > 1 || at >= 0:
		edited, _ = yamlcore.PatchFlowSequence(content, want, path)
	default:
		edited, _, err = yamlcore.PatchMappingPath(content, want, path)
	}
	if err != nil {
		return nil, false, err
	}
	if !bytes.HasSuffix(content, []byte("\n")) {
		edited = bytes.TrimSuffix(bytes.TrimSuffix(edited, []byte("\n")), []byte("\r"))
	}
	if !holdsMarketplaces(edited, want) {
		return nil, false, errors.New("this layout of 'marketplaces:' cannot be edited without changing other lines. Add the entry by hand.")
	}
	return edited, at >= 0, nil
}

func holdsMarketplaces(content []byte, want *yamllib.Node) bool {
	got, err := parseProjectMarketplaces(content)
	return err == nil && yamlcore.SameValue(got, want)
}

func marketplacesList(root *yamllib.Node) *yamllib.Node {
	list := mappingField(root, "marketplaces")
	switch {
	case list == nil:
		list = &yamllib.Node{Kind: yamllib.SequenceNode, Tag: "!!seq"}
		root.Content = append(root.Content, textNode("marketplaces"), list)
	case len(list.Content) == 0:
		*list = yamllib.Node{Kind: yamllib.SequenceNode, Tag: "!!seq"}
	}
	return list
}

func fieldIndex(mapping *yamllib.Node, key string) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func mappingField(mapping *yamllib.Node, key string) *yamllib.Node {
	if at := fieldIndex(mapping, key); at >= 0 {
		return mapping.Content[at+1]
	}
	return nil
}

func (m projectMarketplace) update(entry *yamllib.Node) {
	for _, field := range m.fields() {
		key, value := field[0], field[1]
		at := fieldIndex(entry, key)
		if at < 0 {
			if value != "" {
				entry.Content = append(entry.Content, textNode(key), textNode(value))
			}
			continue
		}
		old := entry.Content[at+1]
		isNull := old.ShortTag() == "!!null"
		switch {
		case value == "" && !isNull:
			removeField(entry, at)
		case value != "" && (isNull || old.Value != value):
			style := old.Style & (yamllib.SingleQuotedStyle | yamllib.DoubleQuotedStyle)
			if style == 0 {
				style = textNode(value).Style
			}
			old.Tag, old.Value, old.Style = "!!str", value, style
		}
	}
}

func removeField(entry *yamllib.Node, at int) {
	comments := []string{entry.HeadComment}
	for _, n := range entry.Content[at : at+2] {
		comments = append(comments, n.HeadComment, n.LineComment, n.FootComment)
	}
	entry.HeadComment = strings.Join(slices.DeleteFunc(comments, func(c string) bool { return c == "" }), "\n")
	entry.Content = slices.Delete(entry.Content, at, at+2)
}

func replaceValues(content []byte, before, after *yamllib.Node) []byte {
	if len(before.Content) != len(after.Content) {
		return nil
	}
	for i := 1; i < len(before.Content); i += 2 {
		if yamlcore.SameValue(before.Content[i], after.Content[i]) {
			continue
		}
		edited, ok := yamlcore.ReplaceScalarValue(content, before.Content[i], after.Content[i].Value)
		if !ok {
			return nil
		}
		content = edited
	}
	return content
}
