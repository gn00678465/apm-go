package main

import (
	"maps"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func TestMCPUserServers_InstallUninstall_Property(t *testing.T) {
	t.Parallel()
	const seed = 20261226
	names := []string{"db", "io.example/demo", "own", "x y"}
	for i, target := range slices.Sorted(maps.Keys(mcpUserFiles)) {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(seed + int64(i)))
			clashes := 0
			for iter := range 6 {
				user := map[string]string{}
				var declared []string
				for _, name := range names {
					if rng.Intn(3) > 0 {
						user[name] = "my-" + name
					}
					if name != "own" && rng.Intn(3) > 0 {
						declared = append(declared, name)
						if user[name] != "" {
							clashes++
						}
					}
				}
				if len(declared) == 0 {
					continue
				}
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":                      "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n" + mcpDeclare(declared...),
					"proj/" + mcpUserFiles[target].path: mcpUserText(t, target, user),
				})
				before := b.mcpServers(t, target)
				steps := [][]string{{"install"}}
				for _, extra := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
					if rng.Intn(2) == 0 {
						steps = append(steps, extra)
					}
				}
				for _, args := range append(steps, append([]string{"uninstall"}, declared...)) {
					b.run(t, args...)
				}
				if after := b.mcpServers(t, target); !reflect.DeepEqual(after, before) {
					t.Fatalf("seed %d iter %d: user %v, declared %q, steps %v\nservers %v\nwant    %v", seed+i, iter, user, declared, steps, after, before)
				}
			}
			if clashes == 0 {
				t.Error("no declared server had the name of one of the user's")
			}
		})
	}
}
