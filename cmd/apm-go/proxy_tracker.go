package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

type proxyReuseAction int

const (
	proxyActionFetch proxyReuseAction = iota
	proxyActionReuse
	proxyActionKeepOldRemote
)

func resolveProxyReuse(ref *manifest.DependencyReference, locked *lockfile.LockedDep, reusable bool, originURL string, hasOrigin bool) (proxyReuseAction, *lockfile.LockedDep) {
	if !reusable {
		return proxyActionFetch, nil
	}
	if locked != nil {
		if !resolver.SameRemote(ref, locked) {
			return proxyActionKeepOldRemote, locked
		}
		return proxyActionReuse, nil
	}
	if !hasOrigin {
		return proxyActionFetch, nil
	}
	originHost, originPort, originPrefix, ok := parseOriginSource(originURL, ref.RepoURL)
	if !ok {
		return proxyActionFetch, nil
	}
	origin := &lockfile.LockedDep{
		Host:           originHost,
		Port:           originPort,
		RegistryPrefix: originPrefix,
	}
	if !resolver.SameRemote(ref, origin) {
		return proxyActionKeepOldRemote, origin
	}
	return proxyActionReuse, nil
}

func readCheckoutOrigin(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !info.IsDir() {
		return "", false
	}
	cmd := exec.Command("git", "config", "--local", "--get-all", "remote.origin.url")
	cmd.Dir = dir
	gitops.ApplySecureGitEnv(cmd)
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	var urls []string
	for _, line := range strings.Split(string(out), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			urls = append(urls, trimmed)
		}
	}
	if len(urls) != 1 {
		return "", false
	}
	return urls[0], true
}

func parseOriginSource(rawURL, repoURL string) (host string, port int, prefix string, ok bool) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return "", 0, "", false
	}
	var urlPath string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", 0, "", false
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
		default:
			return "", 0, "", false
		}
		host = strings.ToLower(strings.TrimSpace(u.Hostname()))
		if host == "" {
			return "", 0, "", false
		}
		if p := u.Port(); p != "" {
			parsedPort, err := strconv.Atoi(p)
			if err != nil || parsedPort < 0 {
				return "", 0, "", false
			}
			port = parsedPort
		}
		urlPath = u.Path
	} else {
		colon := strings.IndexByte(raw, ':')
		slash := strings.IndexByte(raw, '/')
		backslash := strings.IndexByte(raw, '\\')
		if colon <= 0 || (slash >= 0 && colon > slash) || (backslash >= 0 && colon > backslash) {
			return "", 0, "", false
		}
		if colon == 1 && ((raw[0] >= 'a' && raw[0] <= 'z') || (raw[0] >= 'A' && raw[0] <= 'Z')) {
			return "", 0, "", false
		}
		hostPart := raw[:colon]
		if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
			hostPart = hostPart[at+1:]
		}
		host = strings.ToLower(strings.TrimSpace(hostPart))
		if host == "" {
			return "", 0, "", false
		}
		urlPath = raw[colon+1:]
		if strings.HasPrefix(urlPath, ":") || urlPath == "" || strings.ContainsAny(hostPart, " \t") {
			return "", 0, "", false
		}
	}
	cleanPath := strings.TrimSuffix(strings.Trim(urlPath, "/"), ".git")
	cleanPath = strings.TrimSuffix(cleanPath, "/")
	repo := strings.TrimSuffix(strings.Trim(strings.TrimSpace(repoURL), "/"), ".git")
	repo = strings.TrimSuffix(repo, "/")
	if repo == "" {
		return host, port, cleanPath, true
	}
	if strings.EqualFold(cleanPath, repo) {
		return host, port, "", true
	}
	lowerPath := strings.ToLower(cleanPath)
	lowerSuffix := "/" + strings.ToLower(repo)
	if strings.HasSuffix(lowerPath, lowerSuffix) {
		return host, port, cleanPath[:len(cleanPath)-len(lowerSuffix)], true
	}
	return host, port, cleanPath, true
}

type keptRemoteEntry struct {
	key            string
	moduleDir      string
	host           string
	port           int
	registryPrefix string
	oldRemote      string
	newRemote      string
}

type skippedProxyEntry struct {
	key       string
	moduleDir string
	remote    string
}

type proxyTracker struct {
	fetched map[string]bool
	kept    map[string]keptRemoteEntry
	skipped map[string]skippedProxyEntry
	order   []string
}

func newProxyTracker() *proxyTracker {
	return &proxyTracker{
		fetched: map[string]bool{},
		kept:    map[string]keptRemoteEntry{},
		skipped: map[string]skippedProxyEntry{},
	}
}

func (t *proxyTracker) addOrder(key string) {
	if _, ok := t.kept[key]; ok {
		return
	}
	if _, ok := t.skipped[key]; ok {
		return
	}
	t.order = append(t.order, key)
}

func (t *proxyTracker) recordFetched(ref *manifest.DependencyReference) {
	if t == nil {
		return
	}
	key := deploy.DepRefKey(ref)
	if key == "" {
		return
	}
	t.fetched[key] = true
	delete(t.kept, key)
	delete(t.skipped, key)
}

func (t *proxyTracker) recordKeptRemote(ref *manifest.DependencyReference, locked *lockfile.LockedDep) {
	if t == nil || locked == nil {
		return
	}
	key := deploy.DepRefKey(ref)
	if key == "" || t.fetched[key] {
		return
	}
	t.addOrder(key)
	t.kept[key] = keptRemoteEntry{
		key:            key,
		moduleDir:      deploy.DepRefDir(ref),
		host:           locked.Host,
		port:           locked.Port,
		registryPrefix: locked.RegistryPrefix,
		oldRemote:      formatRemoteSource(locked.Host, locked.Port, locked.RegistryPrefix),
		newRemote:      formatRemoteSource(ref.Host, ref.Port, ref.ArtifactoryPrefix),
	}
}

func (t *proxyTracker) recordSkipped(ref *manifest.DependencyReference) {
	if t == nil {
		return
	}
	key := deploy.DepRefKey(ref)
	if key == "" || t.fetched[key] {
		return
	}
	t.addOrder(key)
	t.skipped[key] = skippedProxyEntry{
		key:       key,
		moduleDir: deploy.DepRefDir(ref),
		remote:    formatRemoteSource(ref.Host, ref.Port, ref.ArtifactoryPrefix),
	}
}

func (t *proxyTracker) applyKeptRemotes(lock *lockfile.Lockfile) {
	if t == nil || lock == nil || len(t.kept) == 0 {
		return
	}
	for i := range lock.Dependencies {
		if k, ok := t.kept[lock.Dependencies[i].UniqueKey()]; ok {
			lock.Dependencies[i].Host = k.host
			lock.Dependencies[i].Port = k.port
			lock.Dependencies[i].RegistryPrefix = k.registryPrefix
		}
	}
}

func (t *proxyTracker) keptRemoteList() []keptRemoteEntry {
	if t == nil || len(t.kept) == 0 {
		return nil
	}
	out := make([]keptRemoteEntry, 0, len(t.kept))
	for _, key := range t.order {
		if k, ok := t.kept[key]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (t *proxyTracker) skippedCount() int {
	if t == nil {
		return 0
	}
	return len(t.skipped)
}

func formatRemoteSource(host string, port int, prefix string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "github.com"
	}
	if port != 0 {
		h = fmt.Sprintf("%s:%d", h, port)
	}
	if prefix != "" {
		h += "/" + prefix
	}
	return h
}

func printUpdateProxyWarnings(t *proxyTracker) {
	if t == nil {
		return
	}
	for _, key := range t.order {
		if k, ok := t.kept[key]; ok {
			if _, alsoSkipped := t.skipped[key]; alsoSkipped {
				ux.Warn(os.Stdout, "[%s] Kept checkout from %s (apm.yml now names %s); remote was not checked for updates. Remove apm_modules/%s and rerun 'apm-go update' to refetch.",
					k.key, k.oldRemote, k.newRemote, k.moduleDir)
			} else {
				ux.Warn(os.Stdout, "[%s] Kept checkout from %s (apm.yml now names %s); remove apm_modules/%s and rerun 'apm-go update' to refetch.",
					k.key, k.oldRemote, k.newRemote, k.moduleDir)
			}
			continue
		}
		if s, ok := t.skipped[key]; ok {
			ux.Warn(os.Stdout, "[%s] Skipped registry proxy package (%s); remote was not checked for updates. Remove apm_modules/%s and rerun 'apm-go update' to refetch.",
				s.key, s.remote, s.moduleDir)
		}
	}
}

func noUpdatesProxySkipped(n int) string {
	return fmt.Sprintf("No updates applied (%d registry proxy %s skipped)", n, pluralWord(n, "package", "packages"))
}
