package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
)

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
