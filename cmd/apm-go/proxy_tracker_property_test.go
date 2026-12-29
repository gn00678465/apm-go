package main

import (
	"math/rand"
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
