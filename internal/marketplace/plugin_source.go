package marketplace

import (
	"fmt"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
)

func remotePluginSource(plugin *MarketplacePlugin) (*manifest.DependencyReference, error) {
	src, ok := plugin.Source.(map[string]any)
	if !ok {
		return nil, nil
	}
	sourceType := coercePluginType(src)
	remote := pluginLocator(src, sourceType)
	switch sourceType {
	case "url", "github":
	case "git-subdir", "gitlab":
		if strings.Contains(remote, "://") {
			return nil, nil
		}
	default:
		return nil, nil
	}
	if !locatorNamesHost(remote) {
		return nil, nil
	}

	ref, err := manifest.ParseDepString(remote)
	if err != nil {
		return nil, manifest.WithoutCredentials(fmt.Errorf("plugin %q: cannot resolve %s source %q: %w", plugin.Name, sourceType, manifest.SafeSource(remote), err), remote)
	}
	if ref.IsLocal {
		return nil, fmt.Errorf("plugin %q: %s source %q resolves to a local path, not a git coordinate", plugin.Name, sourceType, remote)
	}
	subdir, err := pluginSubdirectory(plugin.Name, src, sourceType)
	if err != nil {
		return nil, err
	}
	if subdir != "" {
		ref.VirtualPath, ref.VirtualType = subdir, manifest.VirtualTypeOf(subdir)
	}
	if pin := pluginRef(src, sourceType); pin != "" {
		ref.Reference = pin
	}
	return ref, nil
}

func pluginLocator(src map[string]any, sourceType string) string {
	keys := []string{"repo", "repository"}
	switch sourceType {
	case "url":
		keys = []string{"url"}
	case "git-subdir", "gitlab":
		keys = []string{"repo", "repository", "url"}
	}
	for _, key := range keys {
		if v := strings.TrimSpace(stringField(src, key)); v != "" {
			return v
		}
	}
	return ""
}

func pluginRef(src map[string]any, sourceType string) string {
	if sourceType == "url" {
		return ""
	}
	return strings.TrimSpace(stringField(src, "ref"))
}

func locatorNamesHost(locator string) bool {
	if strings.Contains(locator, "://") || strings.HasPrefix(locator, "git@") {
		return true
	}
	first, rest, _ := strings.Cut(locator, "/")
	return strings.Contains(rest, "/") && strings.ContainsAny(first, ".:")
}

func pluginSubdirectory(pluginName string, src map[string]any, sourceType string) (string, error) {
	keys := []string{"subdir", "path"}
	if sourceType == "url" {
		keys = []string{"path"}
	}
	for _, key := range keys {
		value, present := src[key]
		if !present || value == nil {
			continue
		}
		raw, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("plugin %q has an invalid %s source: '%s' must be a string, got %s", pluginName, sourceType, key, manifest.PyRepr(fmt.Sprint(value)))
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return "", fmt.Errorf("plugin %q has an invalid %s source path %q: control character", pluginName, sourceType, raw)
		}
		path := strings.Join(nonEmptySegments(strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))), "/")
		if path == "" || path == "." && sourceType == "url" {
			return "", nil
		}
		if err := validateRelativeSourcePath(path, sourceType+" source path"); err != nil {
			return "", fmt.Errorf("plugin %q: %w", pluginName, err)
		}
		return path, nil
	}
	return "", nil
}
