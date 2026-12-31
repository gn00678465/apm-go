package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

type packageRegistry struct {
	*httptest.Server
	mu       sync.Mutex
	archives map[string]map[string][]byte
	served   int
}

func newPackageRegistry(t *testing.T) *packageRegistry {
	t.Helper()
	r := &packageRegistry{archives: map[string]map[string][]byte{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.served++
		key, rest, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/v1/packages/"), "/versions")
		versions := r.archives[key]
		if rest == "" && versions != nil {
			var entries []string
			for v, body := range versions {
				entries = append(entries, fmt.Sprintf(`{"version":%q,"digest":%q,"published_at":"2026-01-01T00:00:00Z"}`, v, archiveDigest(body)))
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"package":%q,"versions":[%s]}`, key, strings.Join(entries, ","))
			return
		}
		body, ok := versions[strings.TrimSuffix(strings.TrimPrefix(rest, "/"), "/download")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *packageRegistry) requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.served
}

func (r *packageRegistry) withdraw(key, version string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.archives[key], version)
}

func archiveDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r *packageRegistry) publish(t *testing.T, key, version string, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(files[name])), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.archives[key] == nil {
		r.archives[key] = map[string][]byte{}
	}
	r.archives[key][version] = buf.Bytes()
	return archiveDigest(buf.Bytes())
}

func registryManifest(url, name, deps string) string {
	return "name: " + name + "\nversion: 1.0.0\ntargets: [claude]\nregistries:\n  r:\n    url: " + url + "\n    insecure: true\n  default: r\ndependencies:\n  apm:\n" + deps
}

func packageWithAgent(name, body string) map[string]string {
	return map[string]string{
		"apm.yml":                           "name: " + name + "\nversion: 1.0.0\n",
		".apm/agents/" + name + ".agent.md": "---\nname: " + name + "\ndescription: d\n---\n" + body + "\n",
	}
}

const libDep = "    - id: acme/lib\n      registry: r\n      version: 1.0.0\n"

func republishedProject(t *testing.T, transitive bool) (p *dryRunProject, reg *packageRegistry, digest string) {
	t.Helper()
	reg = newPackageRegistry(t)
	digest = reg.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "original"))
	deps := libDep
	if transitive {
		top := packageWithAgent("top", "top")
		top["apm.yml"] = registryManifest(reg.URL, "top", libDep)
		reg.publish(t, "acme/top", "1.0.0", top)
		deps = "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"
	}
	p = newDryRunProject(t, map[string]string{
		"apm.yml":                          registryManifest(reg.URL, "p", deps),
		"extra/apm.yml":                    "name: extra\nversion: 1.0.0\n",
		"extra/.apm/agents/extra.agent.md": "---\nname: extra\ndescription: d\n---\nextra\n",
	})
	if res := p.run("experimental", "enable", "registries"); res.code != 0 {
		t.Fatal(res.text())
	}
	p.install()
	return p, reg, digest
}

func (p *dryRunProject) likeAFreshClone() {
	p.t.Helper()
	for _, dir := range []string{"apm_modules", ".claude"} {
		if err := os.RemoveAll(filepath.Join(p.dir, dir)); err != nil {
			p.t.Fatal(err)
		}
	}
}

func TestRegistryPackage_RepublishedVersionIsRefused(t *testing.T) {
	t.Parallel()
	const agent = ".claude/agents/lib.md"
	for _, kind := range []string{"direct", "transitive"} {
		for _, state := range []string{"fresh clone", "edited cache", "in place"} {
			for _, args := range [][]string{{"install"}, {"install", "./extra"}, {"update"}, {"update", "acme/lib"}, {"update", "--dry-run"}} {
				if state == "in place" && args[0] == "install" || kind == "transitive" && len(args) > 1 && args[1] == "acme/lib" {
					continue
				}
				t.Run(kind+"/"+state+"/"+strings.Join(args, " "), func(t *testing.T) {
					t.Parallel()
					p, reg, locked := republishedProject(t, kind == "transitive")
					served := reg.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "republished"))
					switch state {
					case "fresh clone":
						p.likeAFreshClone()
					case "edited cache":
						p.write(map[string]string{"apm_modules/acme/lib/.apm/agents/lib.agent.md": "edited\n"})
					}
					deployed, lock, manifest, cache := p.file(agent), p.file("apm.lock.yaml"), p.file("apm.yml"), p.file("apm_modules/acme/lib/.apm/agents/lib.agent.md")
					res := p.run(args...)
					if res.code != 1 {
						t.Errorf("exit = %d, want 1\n%s", res.code, res.text())
					}
					for _, want := range []string{"acme/lib 1.0.0", locked, served, "delete the 'resolved_hash:' line of acme/lib in apm.lock.yaml"} {
						if !strings.Contains(res.text(), want) {
							t.Errorf("the output does not have %q:\n%s", want, res.text())
						}
					}
					if got := p.file("apm.lock.yaml"); got != lock {
						t.Errorf("apm.lock.yaml changed:\n%s\nwas\n%s", got, lock)
					}
					if got := p.file("apm.yml"); got != manifest {
						t.Errorf("apm.yml changed:\n%s", got)
					}
					if got := p.file(agent); got != deployed {
						t.Errorf("%s = %q, was %q", agent, got, deployed)
					}
					if got := p.file("apm_modules/acme/lib/.apm/agents/lib.agent.md"); got != cache {
						t.Errorf("the package directory changed: %q, was %q", got, cache)
					}
				})
			}
		}
	}
}

func TestRegistryPackage_RepublishedVersionIsTakenOnceTheHashIsDeleted(t *testing.T) {
	t.Parallel()
	line := regexp.MustCompile(`(?m)(- repo_url: acme/lib\n(?:  .*\n)*?)  resolved_hash: .*\n`)
	for _, kind := range []string{"direct", "transitive"} {
		for _, command := range []string{"install", "update"} {
			for _, fresh := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/fresh=%v", kind, command, fresh), func(t *testing.T) {
					t.Parallel()
					p, reg, _ := republishedProject(t, kind == "transitive")
					served := reg.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "republished"))
					if fresh {
						p.likeAFreshClone()
					}
					lock := p.file("apm.lock.yaml")
					stripped := line.ReplaceAllString(lock, "$1")
					if stripped == lock {
						t.Fatalf("no resolved_hash of acme/lib in\n%s", lock)
					}
					p.write(map[string]string{"apm.lock.yaml": stripped})
					if res := p.run(command); res.code != 0 {
						t.Fatalf("exit = %d\n%s", res.code, res.text())
					}
					if got := p.file(".claude/agents/lib.md"); !strings.Contains(got, "republished") {
						t.Errorf("deployed %q", got)
					}
					if got := p.file("apm.lock.yaml"); !strings.Contains(got, served) {
						t.Errorf("the lock does not record %s:\n%s", served, got)
					}
					p.likeAFreshClone()
					if res := p.run("install", "--frozen"); res.code != 0 {
						t.Errorf("install --frozen exit = %d\n%s", res.code, res.text())
					}
				})
			}
		}
	}
}

func TestRegistryPackage_ADeclaredVersionOrAnotherRegistryIsTaken(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		t.Run("another version/"+command, func(t *testing.T) {
			t.Parallel()
			p, reg, _ := republishedProject(t, false)
			served := reg.publish(t, "acme/lib", "1.1.0", packageWithAgent("lib", "next"))
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "      version: 1.0.0\n", "      version: 1.1.0\n", 1)})
			if res := p.run(command); res.code != 0 {
				t.Fatalf("exit = %d\n%s", res.code, res.text())
			}
			if got := p.file("apm.lock.yaml"); !strings.Contains(got, served) || !strings.Contains(p.file(".claude/agents/lib.md"), "next") {
				t.Errorf("1.1.0 was not installed:\n%s", got)
			}
		})
		t.Run("another registry with the same bytes/"+command, func(t *testing.T) {
			t.Parallel()
			p, _, digest := republishedProject(t, false)
			mirror := newPackageRegistry(t)
			if got := mirror.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "original")); got != digest {
				t.Fatalf("the mirror serves %s, want %s", got, digest)
			}
			p.write(map[string]string{"apm.yml": registryManifest(mirror.URL, "p", libDep)})
			p.likeAFreshClone()
			if res := p.run(command); res.code != 0 {
				t.Fatalf("exit = %d\n%s", res.code, res.text())
			}
			if got := p.file("apm.lock.yaml"); !strings.Contains(got, digest) || !strings.Contains(p.file(".claude/agents/lib.md"), "original") {
				t.Errorf("the package of the mirror was not installed:\n%s", got)
			}
		})
	}
}
