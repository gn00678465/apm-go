package manifest

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

var virtualFileDirs = map[string]string{
	".prompt.md":       "prompts",
	".instructions.md": "instructions",
	".agent.md":        "agents",
}

func virtualFileName(virtualPath string) string {
	return path.Base(strings.ReplaceAll(virtualPath, `\`, "/"))
}

func VirtualFileAPMPath(virtualPath string) string {
	name := virtualFileName(virtualPath)
	for _, ext := range virtualFileExtensions {
		if strings.HasSuffix(name, ext) {
			return ".apm/" + virtualFileDirs[ext] + "/" + name
		}
	}
	return ""
}

func VirtualPackageName(repoURL, virtualPath string) string {
	last := virtualFileName(virtualPath)
	for _, ext := range virtualFileExtensions {
		if strings.HasSuffix(last, ext) {
			last = strings.TrimSuffix(last, ext)
			break
		}
	}
	return path.Base(repoURL) + "-" + last
}

func VirtualTypeIn(source, virtualPath string) string {
	if source == "registry" && virtualPath != "" {
		return "subdirectory"
	}
	return VirtualTypeOf(virtualPath)
}

func VirtualDisplayName(source, repoURL, virtualPath string) string {
	if VirtualTypeIn(source, virtualPath) == "file" {
		return VirtualPackageName(repoURL, virtualPath)
	}
	return path.Base(repoURL) + "-" + virtualFileName(virtualPath)
}

func ModuleDirIn(source, repoURL, host, virtualPath, alias string) string {
	if alias == "" && VirtualTypeIn(source, virtualPath) == "subdirectory" {
		return repoURL + "/" + virtualPath
	}
	return PackageModuleDir(repoURL, host, virtualPath, alias)
}

func PackageModuleDir(repoURL, host, virtualPath, alias string) string {
	switch {
	case alias != "":
		return alias
	case virtualPath == "":
		return repoURL
	case VirtualTypeOf(virtualPath) != "file":
		return repoURL + "/" + virtualPath
	}
	parts := strings.Split(repoURL, "/")
	if len(parts) < 2 {
		return repoURL + "/" + virtualPath
	}
	n := 1
	if len(parts) >= 3 && IsAzureDevOpsHost(host) {
		n = 2
	}
	return strings.Join(parts[:n], "/") + "/" + VirtualPackageName(repoURL, virtualPath)
}

func VirtualPackageManifest(repoURL, virtualPath string, content []byte) []byte {
	file := virtualFileName(virtualPath)
	description := "Virtual package containing " + file
	if d, ok := frontmatterDescription(content); ok {
		description = d
	}
	return []byte(PyYAMLSafeDumpStrings([][2]string{
		{"name", VirtualPackageName(repoURL, virtualPath)},
		{"version", "1.0.0"},
		{"description", description},
		{"author", strings.Split(repoURL, "/")[0]},
	}))
}

func frontmatterDescription(content []byte) (string, bool) {
	if !utf8.Valid(content) {
		return "", false
	}
	text := string(content)
	if !strings.HasPrefix(text, "---\n") {
		return "", false
	}
	end := strings.Index(text[4:], "\n---\n")
	if end < 0 {
		return "", false
	}
	for _, line := range strings.Split(text[4:4+end], "\n") {
		if value, ok := strings.CutPrefix(line, "description:"); ok {
			return strings.Trim(strings.TrimFunc(value, pyIsSpace), "\"'"), true
		}
	}
	return "", false
}

func pyIsSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}
