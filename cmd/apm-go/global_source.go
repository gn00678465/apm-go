package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

func parseGlobalSource(arg, home string, f globalSourceFlags) (globalskill.Source, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return globalskill.Source{}, withUsageError(errors.New("name a source"))
	}
	if f.registry {
		return parseRegistrySource(arg, f.version)
	}
	if _, _, _, ok, err := marketplace.ParseRef(arg); ok || err != nil {
		return globalskill.Source{}, fmt.Errorf("%s is a marketplace reference; global installs do not resolve marketplaces in this release. Use a git URL, owner/repo or a local path instead; nothing was changed", arg)
	}
	ref, err := manifest.ParseDepString(arg)
	if err != nil {
		return globalskill.Source{}, fmt.Errorf("%s: %w", arg, err)
	}
	if ref.IsLocal {
		p := ref.LocalPath
		if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			p = filepath.Join(home, p[1:])
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return globalskill.Source{}, fmt.Errorf("%s: %w", arg, err)
		}
		typ := globalskill.SourceLocalCopy
		if f.link {
			typ = globalskill.SourceLocalLink
		}
		return globalskill.Source{Type: typ, Ref: filepath.Clean(abs)}, nil
	}
	if f.link {
		return globalskill.Source{}, withUsageError(fmt.Errorf("--link takes a local directory, not %s", arg))
	}
	if ref.Source == "marketplace" {
		return globalskill.Source{}, fmt.Errorf("%s is a marketplace reference; use a git URL, owner/repo or a local path instead; nothing was changed", arg)
	}
	return globalskill.Source{Type: globalskill.SourceGit, Ref: gitSourceURL(ref), Subpath: ref.VirtualPath, Branch: ref.Reference}, nil
}

func gitSourceURL(ref *manifest.DependencyReference) string {
	repoPath := ref.RepoURL
	if repoPath == "" {
		repoPath = ref.Owner + "/" + ref.Repo
	}
	if ref.ArtifactoryPrefix != "" {
		repoPath = ref.ArtifactoryPrefix + "/" + repoPath
	}
	host := ref.Host
	if host == "" {
		host = "github.com"
	}
	netloc := host
	if ref.Port > 0 {
		netloc = fmt.Sprintf("%s:%d", host, ref.Port)
	}
	switch ref.Scheme {
	case "http":
		return "http://" + netloc + "/" + repoPath
	case "ssh":
		return "ssh://git@" + netloc + "/" + repoPath + ".git"
	case "git":
		return "git@" + host + ":" + repoPath + ".git"
	}
	return "https://" + netloc + "/" + repoPath
}

func parseRegistrySource(arg, version string) (globalskill.Source, error) {
	u, err := url.Parse(arg)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return globalskill.Source{}, withUsageError(fmt.Errorf("--registry takes https://<registry>[/<prefix>]/<owner>/<repo>, not %s", arg))
	}
	return globalskill.Source{Type: globalskill.SourceRegistry, Ref: strings.TrimRight(arg, "/"), Version: strings.TrimSpace(version)}, nil
}

type globalPackage struct {
	subpath  string
	warnings []string
}

func inspectGlobalPackage(svc globalskill.Service, src globalskill.Source) (globalPackage, error) {
	if src.Type == globalskill.SourceLocalCopy || src.Type == globalskill.SourceLocalLink {
		info, err := os.Stat(src.Ref)
		if err != nil {
			return globalPackage{}, fmt.Errorf("local source %s: %w", src.Ref, err)
		}
		if !info.IsDir() {
			return globalPackage{}, fmt.Errorf("local source %s is not a directory", src.Ref)
		}
		return pickGlobalSkill(src.Ref)
	}
	fetcher, ok := svc.Fetchers[src.Type]
	if !ok || fetcher == nil {
		return globalPackage{}, fmt.Errorf("no fetcher for source type %s", src.Type)
	}
	scratch, err := os.MkdirTemp("", "apm-go-global-inspect-")
	if err != nil {
		return globalPackage{}, err
	}
	defer os.RemoveAll(scratch)
	res, err := fetcher.Fetch(src, scratch)
	if err != nil {
		return globalPackage{}, fmt.Errorf("fetch %s: %w", src.Ref, err)
	}
	return pickGlobalSkill(res.Dir)
}

func pickGlobalSkill(root string) (globalPackage, error) {
	var pkg globalPackage
	candidates := skillCandidates(root)
	if isRegularFile(filepath.Join(root, "SKILL.md")) {
		if len(candidates) > 0 {
			pkg.warnings = append(pkg.warnings, fmt.Sprintf("the package root is a skill; its other skills are not installed: %s", strings.Join(candidates, ", ")))
		}
	} else {
		switch len(candidates) {
		case 0:
			return globalPackage{}, fmt.Errorf("the package has no skill (no SKILL.md at its root, in .apm/skills/<name>/ or in skills/<name>/); %s; nothing was changed", phase2Hint)
		case 1:
			pkg.subpath = candidates[0]
		default:
			return globalPackage{}, fmt.Errorf("the package has %d skills; install one at a time by naming its subpath (for example owner/repo/%s): %s; nothing was changed", len(candidates), candidates[0], strings.Join(candidates, ", "))
		}
	}
	if skipped := nonSkillPrimitives(root); len(skipped) > 0 {
		pkg.warnings = append(pkg.warnings, fmt.Sprintf("skipped what is not a skill: %s; %s", strings.Join(skipped, ", "), phase2Hint))
	}
	return pkg, nil
}

func skillCandidates(root string) []string {
	var out []string
	for _, dir := range []string{".apm/skills", "skills"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if isRegularFile(filepath.Join(root, filepath.FromSlash(dir), e.Name(), "SKILL.md")) {
				out = append(out, dir+"/"+e.Name())
			}
		}
	}
	return out
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func nonSkillPrimitives(root string) []string {
	counts := map[deploy.PrimitiveType]int{}
	prims, err := deploy.CollectDependencyPrimitives("package", root)
	if err == nil {
		for _, p := range prims {
			if p.Type != deploy.TypeSkills {
				counts[p.Type]++
			}
		}
	}
	counts[deploy.TypeMCP] += declaredMCPServers(filepath.Join(root, "apm.yml"))
	var out []string
	for _, t := range []deploy.PrimitiveType{deploy.TypeAgents, deploy.TypeInstructions, deploy.TypePrompts, deploy.TypeCommands, deploy.TypeHooks, deploy.TypeMCP} {
		if n := counts[t]; n > 0 {
			out = append(out, fmt.Sprintf("%d %s", n, t))
		}
	}
	return out
}

func declaredMCPServers(p string) int {
	data, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	doc, err := yamlcore.SafeLoad(data)
	if err != nil || doc.Kind != yamllib.DocumentNode || len(doc.Content) == 0 {
		return 0
	}
	n := 0
	for _, section := range []string{"dependencies", "devDependencies"} {
		if mcp := yamlMapEntry(yamlMapEntry(doc.Content[0], section), "mcp"); mcp != nil && mcp.Kind == yamllib.SequenceNode {
			n += len(mcp.Content)
		}
	}
	return n
}

func yamlMapEntry(node *yamllib.Node, key string) *yamllib.Node {
	if node == nil || node.Kind != yamllib.MappingNode {
		return nil
	}
	return mappingValue(node, key)
}

func joinSubpath(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return path.Join(a, b)
}

func resolveGlobalSkillArgs(svc globalskill.Service, home string, args []string) ([]globalskill.SkillID, error) {
	cfg, _, err := readGlobalLedger(svc)
	if err != nil {
		return nil, err
	}
	var out []globalskill.SkillID
	for _, arg := range args {
		id, err := matchGlobalSkill(cfg, home, arg)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func matchGlobalSkill(cfg globalskill.Config, home, arg string) (globalskill.SkillID, error) {
	if id, err := globalskill.ParseSkillID(arg); err == nil {
		if _, ok := cfg.Skills[id]; ok {
			return id, nil
		}
	}
	src, err := parseGlobalSource(arg, home, globalSourceFlags{})
	if err != nil {
		return "", fmt.Errorf("%s is not an installed global skill; run 'apm-go global list' to see them", arg)
	}
	var found []globalskill.SkillID
	for id, sk := range cfg.Skills {
		if sameGlobalSource(sk.Source, src) && (src.Subpath == "" || sk.Source.Subpath == src.Subpath || strings.HasPrefix(sk.Source.Subpath, src.Subpath+"/")) && (src.Branch == "" || sk.Source.Branch == src.Branch) {
			found = append(found, id)
		}
	}
	slices.Sort(found)
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%s is not an installed global skill; run 'apm-go global list' to see them", arg)
	case 1:
		return found[0], nil
	}
	names := make([]string, len(found))
	for i, id := range found {
		names[i] = string(id)
	}
	return "", fmt.Errorf("%s matches %d global skills: %s; name one of them by its skill id", arg, len(found), strings.Join(names, ", "))
}

func sameGlobalSource(installed, asked globalskill.Source) bool {
	switch {
	case installed.Type == globalskill.SourceGit && asked.Type == globalskill.SourceGit:
		norm := func(s string) string { return strings.TrimSuffix(strings.TrimRight(s, "/"), ".git") }
		return norm(installed.Ref) == norm(asked.Ref)
	case isLocalSource(installed.Type) && isLocalSource(asked.Type):
		a, b := filepath.Clean(installed.Ref), filepath.Clean(asked.Ref)
		return a == b || caseInsensitiveFS() && strings.EqualFold(a, b)
	}
	return false
}

func isLocalSource(t globalskill.SourceType) bool {
	return t == globalskill.SourceLocalCopy || t == globalskill.SourceLocalLink
}

func caseInsensitiveFS() bool {
	return filepath.Separator == '\\'
}
