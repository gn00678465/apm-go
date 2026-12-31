package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

const libSubDep = "    - id: acme/lib\n      registry: r\n      version: 1.0.0\n      path: sub\n"

func registryProject(t *testing.T, reg *packageRegistry, deps string) *dryRunProject {
	t.Helper()
	p := newDryRunProject(t, map[string]string{"apm.yml": registryManifest(reg.URL, "p", deps)})
	if res := p.run("experimental", "enable", "registries"); res.code != 0 {
		t.Fatal(res.text())
	}
	return p
}

func libWithSub(body string) map[string]string {
	files := packageWithAgent("lib", body)
	for rel, content := range packageWithAgent("sub", body) {
		files["sub/"+rel] = content
	}
	return files
}

func (p *dryRunProject) moduleFiles(rel string) string {
	p.t.Helper()
	root := filepath.Join(p.dir, "apm_modules", filepath.FromSlash(rel))
	var files []string
	for _, f := range slices.Sorted(maps.Keys(treeOf(p.t, root))) {
		if info, err := os.Lstat(f); err == nil && !info.IsDir() {
			name, err := filepath.Rel(root, f)
			if err != nil {
				p.t.Fatal(err)
			}
			files = append(files, filepath.ToSlash(name))
		}
	}
	return strings.Join(files, " ")
}

func TestRegistryPath_EveryCommand(t *testing.T) {
	t.Parallel()
	reg := newPackageRegistry(t)
	reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
	p := registryProject(t, reg, libSubDep)
	const files = ".apm/agents/sub.agent.md apm.yml"
	check := func(what, version string) {
		t.Helper()
		if got := p.agents(); got != "sub" {
			t.Errorf("%s deployed %q, want sub alone", what, got)
		}
		if got := p.moduleFiles("acme/lib/sub"); got != files {
			t.Errorf("%s put %q in the package directory, want %q", what, got, files)
		}
		row := subdirLockEntry(t, p.dir, "acme/lib/sub")
		if row.RepoURL != "acme/lib" || row.VirtualPath != "sub" || !row.IsVirtual || row.Source != "registry" || row.Name != "sub" || row.Version != version || row.ResolvedHash == "" {
			t.Errorf("%s locked %+v", what, *row)
		}
	}
	p.install()
	check("install", "1.0.0")

	before := contentsOf(p.state())
	if res := p.run("install"); res.code != 0 || !strings.Contains(res.stdout, "+ github.com/acme/lib/sub #1.0.0 (cached)") {
		t.Errorf("second install exit = %d\n%s", res.code, res.text())
	}
	p.sameContents("second install", before)

	p.likeAFreshClone()
	if res := p.run("install", "--frozen"); res.code != 0 {
		t.Fatalf("frozen install:\n%s", res.text())
	}
	check("frozen install", "1.0.0")

	reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
	p.updateChangesNothing()
	p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", strings.Replace(libSubDep, "1.0.0", "1.1.0", 1))})
	p.agreesWithUpdate()
	check("update", "1.1.0")
	if !strings.Contains(p.file(".claude/agents/sub.md"), "two") {
		t.Error("update left the old file")
	}
	p.updateChangesNothing()
	if res := p.run("uninstall", "acme/lib/sub"); res.code != 0 {
		t.Fatal(res.text())
	}
	if got := p.agents() + p.moduleFiles("acme"); got != "" {
		t.Errorf("uninstall left %q", got)
	}
}

func TestRegistryPath_RefusalsChangeNothing(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"nope": `acme/lib 1.0.0: path "nope" is not in the package`, "SUB": `path "SUB"`, "sub/apm.yml": "not a directory",
		"../x": "outside the registry package", `a\..\..\x`: "outside the registry package", "~/x": "home directory", "C:/x": "not a directory name",
	} {
		t.Run(want+path[:1], func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
			p := registryProject(t, reg, libSubDep)
			bad := strings.Replace(libSubDep, "path: sub", "path: '"+path+"'", 1)
			good := p.file("apm.yml")
			p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", bad)})
			p.refuses([]string{"install"}, "acme/lib", want)
			p.write(map[string]string{"apm.yml": good})
			p.install()
			p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", bad)})
			for _, args := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
				p.refuses(args, "acme/lib", want)
			}
			p.refuses([]string{"install", "--frozen"})
		})
	}
}

func TestRegistryPath_WithoutAValueIsRefused(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "null", "~", "''", "'  '", "3", "[sub]"} {
		t.Run("path "+value, func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
			p := registryProject(t, reg, libSubDep)
			p.install()
			p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", strings.Replace(libSubDep, "path: sub", "path: "+value, 1))})
			for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"update", "--dry-run"}, {"uninstall", "acme/lib"}} {
				p.refuses(args, "'path' field must be a non-empty string")
			}
		})
	}
}

func TestRegistryPath_LeadingSeparatorIsDropped(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"/sub", `\sub`, " /sub/ "} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
			p := registryProject(t, reg, strings.Replace(libSubDep, "path: sub", "path: '"+value+"'", 1))
			p.install()
			if row := subdirLockEntry(t, p.dir, "acme/lib/sub"); p.agents() != "sub" || row.VirtualPath != "sub" {
				t.Errorf("deployed %q, lock %+v", p.agents(), *row)
			}
			if res := p.run("install", "--frozen"); res.code != 0 {
				t.Error(res.text())
			}
		})
	}
}

func TestRegistryPath_UpgradesFromTheWholePackage(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) *dryRunProject {
		reg := newPackageRegistry(t)
		reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
		p := registryProject(t, reg, libDep)
		p.install()
		p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", libSubDep)})
		return p
	}
	t.Run("lock without the path", func(t *testing.T) {
		t.Parallel()
		p := setup(t)
		p.refuses([]string{"install", "--frozen"}, "acme/lib/sub")
		p.install()
		if got := p.agents(); got != "sub" {
			t.Errorf("install left %q, want sub alone", got)
		}
		if strings.Contains(p.file("apm.lock.yaml"), "lib-ag") || strings.Count(p.file("apm.lock.yaml"), "repo_url:") != 1 {
			t.Errorf("lock:\n%s", p.file("apm.lock.yaml"))
		}
	})
	t.Run("whole package in the directory of the path", func(t *testing.T) {
		t.Parallel()
		p := setup(t)
		p.install()
		whole := libWithSub("one")
		for rel, body := range whole {
			writeTestFile(t, filepath.Join(p.dir, "apm_modules", "acme", "lib", "sub", filepath.FromSlash(rel)), body)
		}
		hash, err := lockfile.ComputePackageHash(filepath.Join(p.dir, "apm_modules", "acme", "lib", "sub"))
		if err != nil {
			t.Fatal(err)
		}
		row := subdirLockEntry(t, p.dir, "acme/lib/sub")
		p.write(map[string]string{"apm.lock.yaml": strings.Replace(p.file("apm.lock.yaml"), row.ContentHash, hash, 1)})
		p.install()
		if got := p.moduleFiles("acme/lib/sub"); got != ".apm/agents/sub.agent.md apm.yml" {
			t.Errorf("install kept %q", got)
		}
		if got := p.agents(); got != "sub" {
			t.Errorf("deployed %q, want sub alone", got)
		}
	})
}

func TestRegistryPath_NestedDirectoriesOfTwoVersions(t *testing.T) {
	t.Parallel()
	reg := newPackageRegistry(t)
	reg.publish(t, "acme/lib", "1.0.0", libWithSub("one"))
	reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
	p := registryProject(t, reg, strings.Replace(libDep, "1.0.0", "1.1.0", 1)+libSubDep)
	p.refuses([]string{"install"}, "acme/lib", "overlap")
	p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", libDep+libSubDep)})
	p.install()
	if got := p.agents(); got != "lib sub" {
		t.Errorf("deployed %q, want both", got)
	}
	p.updateChangesNothing()
}
