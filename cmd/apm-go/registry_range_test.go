package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func registryRangeProject(t *testing.T, url, deps string) *dryRunProject {
	t.Helper()
	p := newDryRunProject(t, map[string]string{"apm.yml": registryManifest(url, "p", deps)})
	if res := p.run("experimental", "enable", "registries"); res.code != 0 {
		t.Fatal(res.text())
	}
	return p
}

func rangeDep(spec string) string { return strings.Replace(libDep, "1.0.0", "'"+spec+"'", 1) }

func TestRegistryRange(t *testing.T) {
	r := newPackageRegistry(t)
	publish := func(v string) string { return r.publish(t, "acme/lib", v, packageWithAgent("lib", v)) }
	publish("1.0.0")
	digest := publish("1.2.0")
	publish("1.4.0-beta.1")
	publish("2.0.0")
	p := registryRangeProject(t, r.URL, rangeDep("^1.0.0"))
	p.install()
	lock := p.file("apm.lock.yaml")
	for _, want := range []string{"version: 1.2.0", "resolved_ref: 1.2.0", digest, r.URL + "/v1/packages/acme/lib/versions/1.2.0/download"} {
		if !strings.Contains(lock, want) {
			t.Errorf("missing %s in %s", want, lock)
		}
	}
	publish("1.3.0")
	count := r.requests()
	p.install()
	if r.requests() != count {
		t.Fatal("contacted registry on cache hit")
	}
	for _, state := range []string{"edited", "fresh"} {
		if state == "fresh" {
			p.likeAFreshClone()
		} else {
			p.write(map[string]string{"apm_modules/acme/lib/.apm/agents/lib.agent.md": "edited"})
		}
		p.install()
		if p.file("apm.lock.yaml") != lock || !strings.Contains(p.file(".claude/agents/lib.md"), "1.2.0") {
			t.Fatal(state, p.file("apm.lock.yaml"))
		}
	}
	if res := p.run("install", "--frozen"); res.code != 0 {
		t.Fatal(res.text())
	}
	p.likeAFreshClone()
	if err := os.WriteFile(filepath.Join(p.dir, "lib.tar.gz"), r.archives["acme/lib"]["1.2.0"], 0600); err != nil {
		t.Fatal(err)
	}
	count = r.requests()
	if res := p.run("install", "--frozen"); res.code != 0 || r.requests() != count || p.file("apm.lock.yaml") != lock {
		t.Fatal(res.text())
	}
	before := p.state()
	if res := p.run("update", "--dry-run"); res.code != 0 || !strings.Contains(res.text(), "1.3.0") || !strings.Contains(res.text(), "1.2.0") {
		t.Fatal(res.text())
	}
	p.sameState("dry run", before)
	if res := p.run("update"); res.code != 0 || !strings.Contains(p.file("apm.lock.yaml"), "version: 1.3.0") {
		t.Fatal(res.text())
	}
	r.publish(t, "acme/lib", "1.3.0", packageWithAgent("lib", "changed"))
	if res := p.run("update"); res.code != 1 || !strings.Contains(res.text(), "other content") {
		t.Fatal(res.text())
	}
	p.write(map[string]string{"apm.yml": registryManifest(r.URL, "p", rangeDep("^2.0.0"))})
	if res := p.run("install", "--frozen"); res.code != 1 {
		t.Fatal(res.text())
	}
	p.install()
	if !strings.Contains(p.file("apm.lock.yaml"), "version: 2.0.0") {
		t.Fatal(p.file("apm.lock.yaml"))
	}
}

func TestRegistryRangeIntersection(t *testing.T) {
	r := newPackageRegistry(t)
	for _, v := range []string{"1.0.2+b1", "1.0.2+b2", "1.2.0", "1.3.0-beta.1", "2.0.0"} {
		r.publish(t, "acme/lib", v, packageWithAgent("lib", v))
	}
	top := packageWithAgent("top", "top")
	top["apm.yml"] = registryManifest(r.URL, "top", rangeDep("<1.1.0"))
	r.publish(t, "acme/top", "1.0.0", top)
	parent := strings.Replace(libDep, "lib", "top", 1)
	for _, tc := range []struct{ deps, want string }{
		{rangeDep("^1.0.0") + parent, "1.0.2+b2"}, {parent + rangeDep("^1.0.0"), "1.0.2+b2"},
		{rangeDep("1.0.2+b1") + rangeDep("^1.0.0"), "1.0.2+b1"}, {rangeDep("^1.0.0") + rangeDep("1.0.2+b1"), "1.0.2+b1"},
		{strings.Replace(rangeDep("^1.0.0"), "      registry: r\n", "", 1) + parent, "1.0.2+b2"},
		{rangeDep("^1.3.0-beta.1"), "1.3.0-beta.1"},
	} {
		p := registryRangeProject(t, r.URL, tc.deps)
		p.install()
		lock := p.file("apm.lock.yaml")
		if strings.Count(lock, "repo_url: acme/lib") != 1 || !strings.Contains(lock, "version: "+tc.want) || !strings.Contains(p.file(".claude/agents/lib.md"), tc.want) {
			t.Fatal(tc, lock)
		}
	}
	p := registryRangeProject(t, r.URL, rangeDep("^1.0.0"))
	p.install()
	p.write(map[string]string{"apm.yml": registryManifest(r.URL, "p", parent+rangeDep("^2.0.0"))})
	before := p.state()
	res := p.run("install")
	for _, want := range []string{"acme/lib", "^2.0.0", "<1.1.0", "registry \"r\"", "1.2.0", "2.0.0"} {
		if res.code != 1 || !strings.Contains(res.text(), want) {
			t.Errorf("missing %s: %s", want, res.text())
		}
	}
	p.sameState("conflict", before)
}

func TestRegistryRangeMissingBuild(t *testing.T) {
	r := newPackageRegistry(t)
	r.publish(t, "acme/lib", "1.0.2+b2", packageWithAgent("lib", "b2"))
	for _, deps := range []string{rangeDep("1.0.2+b1") + rangeDep("^1.0.0"), rangeDep("^1.0.0") + rangeDep("1.0.2+b1")} {
		p := registryRangeProject(t, r.URL, deps)
		before := p.state()
		res := p.run("install")
		for _, want := range []string{"^1.0.0", "1.0.2+b1", "1.0.2+b2"} {
			if res.code != 1 || !strings.Contains(res.text(), want) {
				t.Errorf("missing %s: %s", want, res.text())
			}
		}
		p.sameState("missing build", before)
	}
}

func TestRegistryRangeOldLocks(t *testing.T) {
	fx := loadOldLockFixture(t)
	remotes := t.TempDir()
	fx.makeRemotes(t, remotes)
	r := newPackageRegistry(t)
	r.publish(t, "acme/lib", "1.2.0", packageWithAgent("lib", "1.2.0"))
	for _, producer := range []string{"apm-go-v0.4.4", "oracle-0.33.0"} {
		p := registryRangeProject(t, r.URL, "")
		if err := fx.prepare(p.dir, remotes, producer, "in place"); err != nil {
			t.Fatal(err)
		}
		manifest := strings.Replace(fx.project["apm.yml"], "  apm:\n", "  apm:\n"+rangeDep("^1.0.0"), 1)
		p.write(map[string]string{"apm.yml": manifest + "registries:\n  r:\n    url: " + r.URL + "\n"})
		p.install()
		if !strings.Contains(p.file("apm.lock.yaml"), "resolved_ref: 1.2.0") {
			t.Fatal(producer, p.file("apm.lock.yaml"))
		}
	}
}

func TestRegistryRangeListFailure(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer s.Close()
	p := registryRangeProject(t, s.URL, rangeDep("^1.0.0"))
	if res := p.run("install"); res.code != 1 || !strings.Contains(res.text(), "500") {
		t.Fatal(res.text())
	}
}
