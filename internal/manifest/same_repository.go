package manifest

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

func (d *DependencyReference) NamesOwnRepository() bool {
	return d.IsParent || d.IsLocal
}

func (d *DependencyReference) InRepositoryOf(declarer *DependencyReference) (*DependencyReference, error) {
	declared := "'git: parent' with the path"
	written := d.VirtualPath
	if d.IsLocal {
		declared, written = "the local path", d.LocalPath
	}
	refuse := func(reason string) error {
		return fmt.Errorf("package %q declares %s %q, %s", SafeSource(declarer.IdentityKey()), declared, written, reason)
	}
	if kind := withoutRepository(declarer); kind != "" {
		return nil, refuse(fmt.Sprintf("but it is a %s package, so it has no repository to take that from", kind))
	}
	virtualPath := d.VirtualPath
	if d.IsLocal {
		if d.Reference != "" {
			return nil, refuse(fmt.Sprintf("with the ref %q; a local path is taken from the commit of the package itself, so name another ref with 'git: parent', 'path:' and 'ref:'", d.Reference))
		}
		var err error
		if virtualPath, err = pathFromPackage(declarer.VirtualPath, d.LocalPath); err != nil {
			return nil, refuse(err.Error() + "; a package can name only the directories of its own repository")
		}
	}
	child := *declarer
	child.VirtualPath = virtualPath
	child.VirtualType = classifyVirtualPath(virtualPath)
	child.Reference = d.Reference
	child.PinnedCommit = ""
	child.Alias = d.Alias
	child.SkillSubset = d.SkillSubset
	child.TargetSubset = d.TargetSubset
	child.OfferedSkills = nil
	child.MarketplaceName, child.MarketplacePluginName, child.MarketplaceVersionSpec = "", "", ""
	return &child, nil
}

func withoutRepository(d *DependencyReference) string {
	switch {
	case d.Source == "registry":
		return "registry"
	case d.IsLocal, d.LocalSourcePath != "", d.Source == "local", d.Owner == "" || d.Repo == "":
		return "local"
	}
	return ""
}

func (m *Manifest) RefuseRootParent() error {
	if m == nil {
		return nil
	}
	for _, deps := range [][]*DependencyReference{m.ParsedDeps, m.ParsedDevDeps} {
		for _, d := range deps {
			if d.IsParent {
				return fmt.Errorf("apm.yml declares 'git: parent' with the path %q, but only a package of a git repository has a parent repository; name the repository instead, for example 'git: https://github.com/<owner>/<repo>' with 'path: %s'", d.VirtualPath, d.VirtualPath)
			}
		}
	}
	return nil
}

type pathWithin string

const (
	withinRepository pathWithin = "its repository"
	withinRegistry   pathWithin = "the registry package"
)

func (in pathWithin) absolute() error {
	return errors.New("which is an absolute path or a path in a home directory")
}

func (in pathWithin) outside() error {
	return fmt.Errorf("which is outside %s", string(in))
}

func (in pathWithin) root() error {
	return fmt.Errorf("which is the root of %s and not a directory in it", string(in))
}

func pathFromPackage(packagePath, declared string) (string, error) {
	in := withinRepository
	p := strings.TrimSpace(declared)
	if IsAbsoluteLocalPath(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "~") || len(p) > 1 && p[1] == ':' {
		return "", in.absolute()
	}
	var at []string
	for _, seg := range pathSegments(packagePath) {
		if seg != "." {
			at = append(at, seg)
		}
	}
	for _, seg := range pathSegments(p) {
		switch {
		case seg == ".":
		case seg != "..":
			at = append(at, seg)
		case len(at) == 0:
			return "", in.outside()
		default:
			at = at[:len(at)-1]
		}
	}
	return in.join(at)
}

func (in pathWithin) pathFromRoot(declared string) (string, error) {
	segments := pathSegments(strings.TrimSpace(declared))
	if len(segments) > 0 && strings.HasPrefix(segments[0], "~") {
		return "", in.absolute()
	}
	for _, seg := range segments {
		if seg == "." {
			return "", fmt.Errorf("which has a '.' part; write the path from the root of %s", string(in))
		}
	}
	return in.join(segments)
}

func (in pathWithin) join(segments []string) (string, error) {
	if len(segments) == 0 {
		return "", in.root()
	}
	for _, seg := range segments {
		switch {
		case validateEncodedPathSegments(seg, "path") != nil, strings.Trim(seg, ". ") == "":
			return "", in.outside()
		case strings.Contains(seg, ":"), strings.ContainsFunc(seg, unicode.IsControl), strings.TrimRight(seg, ". ") != seg:
			return "", fmt.Errorf("where %q is not a directory name that every system takes", seg)
		case strings.EqualFold(seg, ".git"):
			return "", errors.New("which is in a .git directory")
		}
	}
	return strings.Join(segments, "/"), nil
}

func pathSegments(p string) []string {
	return nonEmptySegments(strings.ReplaceAll(p, `\`, "/"))
}
