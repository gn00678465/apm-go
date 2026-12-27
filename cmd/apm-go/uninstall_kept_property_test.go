package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

type packageRequest struct {
	to    int
	alias string
}

func (r packageRequest) identity() string {
	if r.alias != "" {
		return marketplaceKeyPrefix + "shop/" + r.alias
	}
	return fmt.Sprintf("acme/p%d", r.to)
}

func (r packageRequest) entry() string {
	if r.alias != "" {
		return fmt.Sprintf("    - {name: %s, marketplace: shop}\n", r.alias)
	}
	return fmt.Sprintf("    - acme/p%d\n", r.to)
}

func TestUninstallKeepsExactlyWhatStaysReachableProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 11))
	exact, withUnrecorded := 0, 0
	dir := t.TempDir()
	for i := range 120 {
		n := 2 + rng.IntN(5)
		aliases := make([][]string, n)
		request := func(to int) packageRequest {
			if rng.IntN(3) == 0 {
				return packageRequest{to: to}
			}
			alias := fmt.Sprintf("p%d-%d", to, rng.IntN(3))
			aliases[to] = append(aliases[to], alias)
			return packageRequest{to, alias}
		}
		edges := make([][]packageRequest, n)
		for from := range n {
			for to := range n {
				if from != to && rng.IntN(4) == 0 {
					edges[from] = append(edges[from], request(to))
				}
			}
		}
		roots := map[string]bool{}
		var queue []packageRequest
		for to := range n {
			if rng.IntN(3) == 0 {
				r := request(to)
				roots[r.identity()], queue = true, append(queue, r)
			}
		}
		lock := &lockfile.Lockfile{}
		recorded := map[string]bool{}
		for p := range n {
			row := lockfile.LockedDep{RepoURL: fmt.Sprintf("acme/p%d", p)}
			if len(aliases[p]) > 0 {
				row.DiscoveredVia, row.MarketplacePluginName = "shop", aliases[p][rng.IntN(len(aliases[p]))]
				recorded[row.MarketplacePluginName] = true
			}
			lock.Dependencies = append(lock.Dependencies, row)
			text := fmt.Sprintf("name: p%d\nversion: 1.0.0\n", p)
			if len(edges[p]) > 0 {
				text += "dependencies:\n  apm:\n"
			}
			for _, r := range edges[p] {
				text += r.entry()
			}
			packageDir := filepath.Join(dir, "apm_modules", "acme", fmt.Sprintf("p%d", p))
			if err := os.MkdirAll(packageDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(packageDir, "apm.yml"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		lock.Reindex()

		reachable := map[string]bool{}
		unrecorded := false
		for len(queue) > 0 {
			r := queue[0]
			queue = queue[1:]
			unrecorded = unrecorded || r.alias != "" && !recorded[r.alias]
			if key := fmt.Sprintf("acme/p%d", r.to); !reachable[key] {
				reachable[key] = true
				queue = append(queue, edges[r.to]...)
			}
		}

		stays := reachableFromRemainingRoots(roots, lock, dir)

		for key := range reachable {
			if _, ok := stays.parent[key]; !ok {
				t.Fatalf("case %d: %s is removed, but a request that stays reaches it\nroots %v\nedges %v\nlock %+v", i, key, roots, edges, lock.Dependencies)
			}
		}
		if unrecorded {
			withUnrecorded++
			continue
		}
		exact++
		for key := range stays.parent {
			if !reachable[key] && !strings.HasPrefix(key, marketplaceKeyPrefix) {
				t.Fatalf("case %d: %s is kept, but no request that stays reaches it\nroots %v\nedges %v\nlock %+v", i, key, roots, edges, lock.Dependencies)
			}
		}
	}
	if exact < 20 || withUnrecorded < 20 {
		t.Fatalf("%d cases with every request recorded and %d without; want 20 of each", exact, withUnrecorded)
	}
}
