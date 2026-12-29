package main

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func TestProperty_ProxyTrackerMatchesReferenceModel(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	keys := []string{"o/a", "o/b", "o/c", "o/d"}
	hosts := []string{"", "github.com", "art.corp", "new.corp"}
	ports := []int{0, 8443, 9443}
	prefixes := []string{"", "artifactory/github", "artifactory/other"}

	type modelKept struct {
		host   string
		port   int
		prefix string
	}

	for trial := 0; trial < 200; trial++ {
		tracker := newProxyTracker()
		fetched := map[string]bool{}
		kept := map[string]modelKept{}
		skipped := map[string]bool{}
		var order []string
		seen := map[string]bool{}

		steps := 1 + rng.Intn(25)
		for step := 0; step < steps; step++ {
			key := keys[rng.Intn(len(keys))]
			ref := &manifest.DependencyReference{
				RepoURL:           key,
				Host:              hosts[rng.Intn(len(hosts))],
				Port:              ports[rng.Intn(len(ports))],
				ArtifactoryPrefix: prefixes[rng.Intn(len(prefixes))],
			}
			locked := &lockfile.LockedDep{
				RepoURL:        key,
				Host:           hosts[rng.Intn(len(hosts))],
				Port:           ports[rng.Intn(len(ports))],
				RegistryPrefix: prefixes[rng.Intn(len(prefixes))],
			}
			switch rng.Intn(3) {
			case 0:
				tracker.recordFetched(ref)
				fetched[key] = true
				delete(kept, key)
				delete(skipped, key)
			case 1:
				tracker.recordKeptRemote(ref, locked)
				if !fetched[key] {
					if !seen[key] {
						seen[key] = true
						order = append(order, key)
					}
					kept[key] = modelKept{host: locked.Host, port: locked.Port, prefix: locked.RegistryPrefix}
				}
			case 2:
				tracker.recordSkipped(ref)
				if !fetched[key] {
					if !seen[key] {
						seen[key] = true
						order = append(order, key)
					}
					skipped[key] = true
				}
			}
		}

		if got, want := tracker.skippedCount(), len(skipped); got != want {
			t.Fatalf("trial %d: skippedCount = %d, want %d", trial, got, want)
		}

		var wantOrder []string
		for _, k := range order {
			if _, ok := kept[k]; ok {
				wantOrder = append(wantOrder, k)
			}
		}
		gotList := tracker.keptRemoteList()
		if len(gotList) != len(wantOrder) {
			t.Fatalf("trial %d: len(keptRemoteList) = %d, want %d", trial, len(gotList), len(wantOrder))
		}
		for i, wantKey := range wantOrder {
			if gotList[i].key != wantKey {
				t.Fatalf("trial %d: keptRemoteList[%d].key = %q, want %q", trial, i, gotList[i].key, wantKey)
			}
			if fetched[gotList[i].key] {
				t.Fatalf("trial %d: fetched key %q appeared in keptRemoteList", trial, gotList[i].key)
			}
		}

		lock := &lockfile.Lockfile{}
		for _, k := range keys {
			lock.Dependencies = append(lock.Dependencies, lockfile.LockedDep{
				RepoURL:        k,
				Host:           "overwritten.example",
				Port:           1234,
				RegistryPrefix: "artifactory/new",
				ResolvedCommit: "deadbeef",
			})
		}
		tracker.applyKeptRemotes(lock)
		for _, dep := range lock.Dependencies {
			if dep.ResolvedCommit != "deadbeef" {
				t.Fatalf("trial %d: ResolvedCommit mutated for %s: %q", trial, dep.RepoURL, dep.ResolvedCommit)
			}
			if want, ok := kept[dep.RepoURL]; ok {
				if dep.Host != want.host || dep.Port != want.port || dep.RegistryPrefix != want.prefix {
					t.Fatalf("trial %d: %s = (%q,%d,%q), want (%q,%d,%q)",
						trial, dep.RepoURL, dep.Host, dep.Port, dep.RegistryPrefix, want.host, want.port, want.prefix)
				}
			} else {
				if dep.Host != "overwritten.example" || dep.Port != 1234 || dep.RegistryPrefix != "artifactory/new" {
					t.Fatalf("trial %d: non-kept %s mutated to (%q,%d,%q)",
						trial, dep.RepoURL, dep.Host, dep.Port, dep.RegistryPrefix)
				}
			}
		}
	}
}

func TestProperty_ResolveProxyReuseMatchesReferenceModel(t *testing.T) {
	rng := rand.New(rand.NewSource(20261230))
	hosts := []string{"art.corp", "new.corp", "github.com"}
	ports := []int{0, 8443}
	prefixes := []string{"", "artifactory/github", "artifactory/other"}
	type originCase struct {
		raw    string
		has    bool
		parsed bool
		host   string
		port   int
		prefix string
	}
	origins := []originCase{
		{raw: "", has: false},
		{raw: "/tmp/o/a", has: true, parsed: false},
		{raw: "file:///tmp/o/a", has: true, parsed: false},
		{raw: `C:\repos\o\a`, has: true, parsed: false},
		{raw: "ext::sh -c echo", has: true, parsed: false},
		{raw: "https://art.corp/artifactory/github/o/a.git", has: true, parsed: true, host: "art.corp", port: 0, prefix: "artifactory/github"},
		{raw: "https://art.corp:8443/artifactory/github/o/a.git", has: true, parsed: true, host: "art.corp", port: 8443, prefix: "artifactory/github"},
		{raw: "https://new.corp/artifactory/github/o/a.git", has: true, parsed: true, host: "new.corp", port: 0, prefix: "artifactory/github"},
		{raw: "https://art.corp/artifactory/other/o/a.git", has: true, parsed: true, host: "art.corp", port: 0, prefix: "artifactory/other"},
		{raw: "https://github.com/o/a.git", has: true, parsed: true, host: "github.com", port: 0, prefix: ""},
		{raw: "git@art.corp:artifactory/github/o/a.git", has: true, parsed: true, host: "art.corp", port: 0, prefix: "artifactory/github"},
		{raw: "https://art.corp/artifactory/github/o/other.git", has: true, parsed: true, host: "art.corp", port: 0, prefix: "artifactory/github/o/other"},
	}

	norm := func(h string) string {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			return "github.com"
		}
		return h
	}

	for trial := 0; trial < 500; trial++ {
		ref := &manifest.DependencyReference{
			RepoURL:           "o/a",
			Host:              hosts[rng.Intn(len(hosts))],
			Port:              ports[rng.Intn(len(ports))],
			ArtifactoryPrefix: prefixes[rng.Intn(len(prefixes))],
		}
		reusable := rng.Intn(2) == 0
		origin := origins[rng.Intn(len(origins))]

		var locked *lockfile.LockedDep
		if rng.Intn(2) == 0 {
			locked = &lockfile.LockedDep{
				RepoURL:        "o/a",
				Host:           hosts[rng.Intn(len(hosts))],
				Port:           ports[rng.Intn(len(ports))],
				RegistryPrefix: prefixes[rng.Intn(len(prefixes))],
			}
		}

		gotAction, gotSource := resolveProxyReuse(ref, locked, reusable, origin.raw, origin.has)

		wantAction := proxyActionFetch
		var wantHost, wantPrefix string
		var wantPort int
		switch {
		case !reusable:
			wantAction = proxyActionFetch
		case locked != nil:
			if norm(ref.Host) == norm(locked.Host) && ref.Port == locked.Port && ref.ArtifactoryPrefix == locked.RegistryPrefix {
				wantAction = proxyActionReuse
			} else {
				wantAction = proxyActionKeepOldRemote
				wantHost, wantPort, wantPrefix = locked.Host, locked.Port, locked.RegistryPrefix
			}
		case !origin.has || !origin.parsed:
			wantAction = proxyActionFetch
		default:
			if norm(ref.Host) == norm(origin.host) && ref.Port == origin.port && ref.ArtifactoryPrefix == origin.prefix {
				wantAction = proxyActionReuse
			} else {
				wantAction = proxyActionKeepOldRemote
				wantHost, wantPort, wantPrefix = origin.host, origin.port, origin.prefix
			}
		}

		if gotAction != wantAction {
			t.Fatalf("trial %d: ref=(%s,%d,%s) reusable=%v locked=%v origin=%q -> action=%d, want %d",
				trial, ref.Host, ref.Port, ref.ArtifactoryPrefix, reusable, locked != nil, origin.raw, gotAction, wantAction)
		}
		if wantAction == proxyActionKeepOldRemote {
			if gotSource == nil {
				t.Fatalf("trial %d: got nil source for keepOldRemote", trial)
			}
			if gotSource.Host != wantHost || gotSource.Port != wantPort || gotSource.RegistryPrefix != wantPrefix {
				t.Fatalf("trial %d: source=(%q,%d,%q), want (%q,%d,%q)",
					trial, gotSource.Host, gotSource.Port, gotSource.RegistryPrefix, wantHost, wantPort, wantPrefix)
			}
			tracker := newProxyTracker()
			tracker.recordKeptRemote(ref, gotSource)
			lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{
				RepoURL:        "o/a",
				Host:           ref.Host,
				Port:           ref.Port,
				RegistryPrefix: ref.ArtifactoryPrefix,
				ResolvedCommit: "deadbeef",
			}}}
			tracker.applyKeptRemotes(lock)
			got := lock.Dependencies[0]
			if got.Host != wantHost || got.Port != wantPort || got.RegistryPrefix != wantPrefix || got.ResolvedCommit != "deadbeef" {
				t.Fatalf("trial %d: lock after apply = %+v, want (%q,%d,%q,deadbeef)",
					trial, got, wantHost, wantPort, wantPrefix)
			}
		} else if gotSource != nil {
			t.Fatalf("trial %d: expected nil source for action %d, got %+v", trial, gotAction, gotSource)
		}
		if locked == nil && (!origin.has || !origin.parsed) && gotAction != proxyActionFetch {
			t.Fatalf("trial %d: unverifiable origin without lock must fetch, got action %d (%s)",
				trial, gotAction, fmt.Sprintf("%+v", gotSource))
		}
	}
}
