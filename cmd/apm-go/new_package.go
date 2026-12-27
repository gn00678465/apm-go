package main

import (
	"fmt"
	"strings"

	yamllib "go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/manifest"
)

type newPackage struct {
	text   string
	remote *manifest.DependencyReference
}

func newPackageFor(text string, ref *manifest.DependencyReference, resolved bool) newPackage {
	if !resolved || ref.IsLocal || ref.Owner == "" || readsBackAs(text, ref) {
		return newPackage{text: text}
	}
	remote := *ref
	return newPackage{text, &remote}
}

func readsBackAs(text string, ref *manifest.DependencyReference) bool {
	if ref.Host != "" && !strings.EqualFold(ref.Host, "github.com") || ref.Port != 0 || ref.Scheme != "" && (ref.Scheme != "https" || ref.VirtualPath != "") {
		return false
	}
	read, err := manifest.ParseDepString(text)
	return err == nil && deploy.CanonicalDepKey(read) == deploy.CanonicalDepKey(ref) && read.Reference == ref.Reference && read.Alias == ref.Alias
}

func (p newPackage) identity() string {
	if p.remote != nil {
		return deploy.CanonicalDepKey(p.remote)
	}
	return canonicalIdentityForDepString(p.text)
}

func (p newPackage) reference() (string, bool) {
	if p.remote != nil {
		return p.remote.Reference, true
	}
	return refOfDepString(p.text)
}

func (p newPackage) entry(subset []string) *yamllib.Node {
	switch {
	case p.remote != nil:
		return remoteEntry(p.remote, subset)
	case len(subset) > 0:
		return newGitSkillEntry(p.text, subset)
	case isInsecureDepString(p.text):
		return insecureGitEntry(p.text)
	}
	value := p.text
	if ref, err := manifest.ParseDepString(p.text); err == nil && ref.IsLocal {
		value = ref.LocalPath
	}
	return stringScalar(value)
}

func remoteEntry(ref *manifest.DependencyReference, subset []string) *yamllib.Node {
	url := ref.CloneURL("github.com")
	if ref.Scheme != "ssh" && ref.Scheme != "git" {
		url = strings.TrimSuffix(url, ".git")
	}
	entry := &yamllib.Node{Kind: yamllib.MappingNode, Tag: "!!map"}
	for _, field := range [][2]string{{"git", url}, {"path", ref.VirtualPath}, {"ref", ref.Reference}, {"alias", ref.Alias}} {
		if field[1] != "" {
			entry.Content = append(entry.Content, stringScalar(field[0]), stringScalar(field[1]))
		}
	}
	if ref.AllowInsecure {
		entry.Content = append(entry.Content, stringScalar("allow_insecure"), &yamllib.Node{Kind: yamllib.ScalarNode, Value: "true", Tag: "!!bool"})
	}
	if len(subset) > 0 {
		entry.Content = append(entry.Content, stringScalar("skills"), newSkillSeqNode(subset))
	}
	return entry
}

func stringScalar(value string) *yamllib.Node {
	return &yamllib.Node{Kind: yamllib.ScalarNode, Value: value, Tag: "!!str"}
}

func checkSameRemoteDeclared(pkg string, ref *manifest.DependencyReference, m *manifest.Manifest) error {
	key := deploy.DepRefKey(ref)
	for _, declared := range allDirectDeps(m) {
		if ref.Owner == "" || declared.Owner == "" || declared.Source == "registry" || deploy.DepRefKey(declared) != key {
			continue
		}
		if hostLabel(declared) != hostLabel(ref) || declared.ArtifactoryPrefix != ref.ArtifactoryPrefix {
			return fmt.Errorf("%s is %s, but apm.yml declares %s from %s, and a project can have only one of them; run 'apm-go uninstall %s', then run this command again. Nothing was changed",
				pkg, ref.ToCanonical(""), key, hostLabel(declared), key)
		}
	}
	return nil
}

func hostLabel(ref *manifest.DependencyReference) string {
	host := strings.ToLower(ref.Host)
	if host == "" {
		host = "github.com"
	}
	if ref.Port != 0 {
		host = fmt.Sprintf("%s:%d", host, ref.Port)
	}
	return host
}
