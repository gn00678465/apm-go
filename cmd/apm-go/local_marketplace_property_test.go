package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/yamlcore"
)

func isUsableMarketplaceAliasOracle(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func captureStdoutRun(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&out, r)
		close(done)
	}()
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	<-done
	_ = r.Close()
	return out.String(), runErr
}

func createLocalMarketplacePlugin(t *testing.T, mktDir, manifestName, pluginName, pluginRel string) {
	t.Helper()
	pluginDir := filepath.Join(mktDir, filepath.FromSlash(pluginRel))
	if err := os.MkdirAll(filepath.Join(pluginDir, ".apm", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mktDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := json.Marshal(map[string]any{
		"name":  manifestName,
		"owner": map[string]any{"name": "x"},
		"plugins": []map[string]any{
			{
				"name":    pluginName,
				"source":  "./" + strings.TrimPrefix(pluginRel, "./"),
				"version": "1.0.0",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mktDir, ".claude-plugin", "marketplace.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "apm.yml"), []byte("name: "+pluginName+"\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, ".apm", "agents", "rev.agent.md"), []byte("---\nname: rev\ndescription: d\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func enterTempProject(t *testing.T, apmYML string) string {
	t.Helper()
	dir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	isolatedMarketplaceRegistry(t)
	if err := os.WriteFile(filepath.Join(cwd, "apm.yml"), []byte(apmYML), 0o644); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestInstall_LocalMarketplaceInTree_LockPathMatchesManifestAndIsIdempotent(t *testing.T) {
	dir := enterTempProject(t, "name: proj\nversion: 1.0.0\ntargets: [claude]\n")
	mktDir := filepath.Join(dir, "shop")
	createLocalMarketplacePlugin(t, mktDir, "shop", "demo", "plugins/demo")

	if out, err := runMarketplaceCmd(t, "add", "./shop"); err != nil {
		t.Fatalf("marketplace add failed: %v\n%s", err, out)
	}

	deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}, verbose: false}
	firstOut, err := captureStdoutRun(t, func() error {
		return runInstall(deps, false, false, "", nil, []string{"demo@shop"})
	})
	if err != nil {
		t.Fatalf("first install failed: %v\n%s", err, firstOut)
	}

	wantRel := "./shop/plugins/demo"
	wantAbs := filepath.Join(dir, "shop", "plugins", "demo")
	if strings.Contains(firstOut, wantAbs) {
		t.Errorf("first install output leaked absolute path %q:\n%s", wantAbs, firstOut)
	}
	if !strings.Contains(firstOut, "Resolving "+wantRel+"...") {
		t.Errorf("first install output missing %q:\n%s", "Resolving "+wantRel+"...", firstOut)
	}
	if !strings.Contains(firstOut, "   + "+wantRel+" (local)") {
		t.Errorf("first install output missing %q:\n%s", "   + "+wantRel+" (local)", firstOut)
	}

	apmBytes, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(apmBytes), wantRel) {
		t.Errorf("apm.yml missing %q:\n%s", wantRel, apmBytes)
	}

	firstLockBytes, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	firstLockNode, err := yamlcore.SafeLoad(firstLockBytes)
	if err != nil {
		t.Fatal(err)
	}
	firstLock, err := lockfile.ParseLockfile(firstLockNode)
	if err != nil {
		t.Fatal(err)
	}
	row := firstLock.FindByKey("_local/demo")
	if row == nil {
		t.Fatalf("first lockfile missing _local/demo:\n%s", firstLockBytes)
	}
	if row.LocalPath != wantRel {
		t.Errorf("first lock local_path = %q, want %q", row.LocalPath, wantRel)
	}

	secondOut, err := captureStdoutRun(t, func() error {
		return runInstall(deps, false, false, "", nil, nil)
	})
	if err != nil {
		t.Fatalf("second install failed: %v\n%s", err, secondOut)
	}
	secondLockBytes, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(secondLockBytes) != string(firstLockBytes) {
		t.Errorf("apm.lock.yaml changed between first and second install:\n--- first ---\n%s\n--- second ---\n%s", firstLockBytes, secondLockBytes)
	}
}

func TestLocalMarketplaceInstallLockIdempotencyProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(154, 165))
	mktDirs := []string{"shop", "vendor/mkt", "my shop", "a.b_c-d", "plugins_dir/local mkt"}
	pluginDirs := []string{"demo", "plugins/demo", "sub/my-plugin", "p"}
	manifestNames := []string{"shop", "mkt_1", "bad name"}

	for i := range 30 {
		dir := enterTempProject(t, "name: proj\nversion: 1.0.0\ntargets: [claude]\n")
		inTree := rng.IntN(4) != 0
		mktRel := mktDirs[rng.IntN(len(mktDirs))]
		pluginRel := pluginDirs[rng.IntN(len(pluginDirs))]
		manifestName := manifestNames[rng.IntN(len(manifestNames))]
		alias := "mkt"
		if isUsableMarketplaceAliasOracle(manifestName) {
			alias = manifestName
		}

		var mktDir string
		if inTree {
			mktDir = filepath.Join(dir, filepath.FromSlash(mktRel))
		} else {
			mktDir = filepath.Join(t.TempDir(), filepath.FromSlash(mktRel))
		}
		createLocalMarketplacePlugin(t, mktDir, manifestName, "p", pluginRel)

		args := []string{"add", mktDir}
		if !isUsableMarketplaceAliasOracle(manifestName) {
			args = append(args, "--name", alias)
		}
		if out, err := runMarketplaceCmd(t, args...); err != nil {
			t.Fatalf("case %d: marketplace add failed: %v\n%s", i, err, out)
		}

		pluginAbs := filepath.Join(mktDir, filepath.FromSlash(pluginRel))
		wantPath := pluginAbs
		if inTree {
			wantPath = "./" + filepath.ToSlash(filepath.Join(filepath.FromSlash(mktRel), filepath.FromSlash(pluginRel)))
		}

		deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}, verbose: false}
		firstOut, err := captureStdoutRun(t, func() error {
			return runInstall(deps, false, false, "", nil, []string{"p@" + alias})
		})
		if err != nil {
			t.Fatalf("case %d (inTree=%v, mkt=%q, plugin=%q): first install failed: %v\n%s", i, inTree, mktRel, pluginRel, err, firstOut)
		}

		if inTree && strings.Contains(firstOut, pluginAbs) {
			t.Errorf("case %d: first install stdout leaked absolute path %q:\n%s", i, pluginAbs, firstOut)
		}
		if !strings.Contains(firstOut, "Resolving "+wantPath+"...") {
			t.Errorf("case %d: first install stdout missing Resolving %q:\n%s", i, wantPath, firstOut)
		}

		apmBytes, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(apmBytes), wantPath) {
			t.Errorf("case %d: apm.yml missing %q:\n%s", i, wantPath, apmBytes)
		}

		firstLockBytes, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		firstLockNode, err := yamlcore.SafeLoad(firstLockBytes)
		if err != nil {
			t.Fatal(err)
		}
		firstLock, err := lockfile.ParseLockfile(firstLockNode)
		if err != nil {
			t.Fatal(err)
		}
		key := "_local/" + filepath.Base(pluginAbs)
		row := firstLock.FindByKey(key)
		if row == nil {
			t.Fatalf("case %d: first lockfile missing %s:\n%s", i, key, firstLockBytes)
		}
		if row.LocalPath != wantPath {
			t.Errorf("case %d: first lock local_path = %q, want %q", i, row.LocalPath, wantPath)
		}

		secondOut, err := captureStdoutRun(t, func() error {
			return runInstall(deps, false, false, "", nil, nil)
		})
		if err != nil {
			t.Fatalf("case %d: second install failed: %v\n%s", i, err, secondOut)
		}
		secondLockBytes, err := os.ReadFile(filepath.Join(dir, "apm.lock.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(secondLockBytes) != string(firstLockBytes) {
			t.Errorf("case %d: lockfile differs between first and second install:\n--- first ---\n%s\n--- second ---\n%s", i, firstLockBytes, secondLockBytes)
		}
	}
}

func TestMarketplaceAdd_InvalidFallbackAliasRejected(t *testing.T) {
	t.Run("user scope rejects invalid manifest and directory name", func(t *testing.T) {
		dir := enterTempProject(t, "name: demo\nversion: 1.0.0\ntargets: [claude]\n")
		mktDir := filepath.Join(dir, "my shop")
		createLocalMarketplacePlugin(t, mktDir, "my shop", "p", "p")

		out, err := runMarketplaceCmd(t, "add", "./my shop")
		if err == nil {
			t.Fatalf("expected error for invalid fallback alias, got nil (output: %s)", out)
		}
		if !strings.Contains(err.Error(), "name 'my shop' must only contain letters, digits, '.', '_' and '-'. Give it another name with --name.") {
			t.Errorf("unexpected error: %v", err)
		}
		sources, lerr := marketplace.LoadRegistry()
		if lerr != nil {
			t.Fatal(lerr)
		}
		if len(sources) != 0 {
			t.Errorf("expected empty registry, got %+v", sources)
		}
	})

	t.Run("user scope rejects empty manifest name with invalid directory name", func(t *testing.T) {
		dir := enterTempProject(t, "name: demo\nversion: 1.0.0\ntargets: [claude]\n")
		mktDir := filepath.Join(dir, "bad shop")
		createLocalMarketplacePlugin(t, mktDir, "", "p", "p")

		out, err := runMarketplaceCmd(t, "add", "./bad shop")
		if err == nil {
			t.Fatalf("expected error for invalid fallback alias, got nil (output: %s)", out)
		}
		if !strings.Contains(err.Error(), "--name") {
			t.Errorf("expected error to suggest --name, got: %v", err)
		}
		sources, lerr := marketplace.LoadRegistry()
		if lerr != nil {
			t.Fatal(lerr)
		}
		if len(sources) != 0 {
			t.Errorf("expected empty registry, got %+v", sources)
		}
	})

	t.Run("user scope allows explicit valid --name on invalid dir", func(t *testing.T) {
		dir := enterTempProject(t, "name: demo\nversion: 1.0.0\ntargets: [claude]\n")
		mktDir := filepath.Join(dir, "my shop")
		createLocalMarketplacePlugin(t, mktDir, "my shop", "p", "p")

		if out, err := runMarketplaceCmd(t, "add", "./my shop", "--name", "shop"); err != nil {
			t.Fatalf("marketplace add with --name failed: %v\n%s", err, out)
		}
		if _, _, _, ok, err := marketplace.ParseRef("p@shop"); err != nil || !ok {
			t.Fatalf("ParseRef(p@shop) = ok=%v err=%v, want ok=true err=nil", ok, err)
		}
		deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}, verbose: false}
		if out, err := captureStdoutRun(t, func() error {
			return runInstall(deps, false, false, "", nil, []string{"p@shop"})
		}); err != nil {
			t.Fatalf("install p@shop failed: %v\n%s", err, out)
		}
	})

	t.Run("project scope rejects invalid manifest and directory name without modifying apm.yml", func(t *testing.T) {
		const initial = "name: demo\nversion: 1.0.0\ntargets: [claude]\n"
		dir := enterTempProject(t, initial)
		mktDir := filepath.Join(dir, "my shop")
		createLocalMarketplacePlugin(t, mktDir, "a b", "p", "p")

		out, err := runMarketplaceCmd(t, "add", mktDir, "--scope", "project")
		if err == nil {
			t.Fatalf("expected error for invalid fallback alias in project scope, got nil (output: %s)", out)
		}
		if !strings.Contains(err.Error(), "name 'my shop' must only contain letters, digits, '.', '_' and '-'. Give it another name with --name.") {
			t.Errorf("unexpected error: %v", err)
		}
		after, rerr := os.ReadFile(filepath.Join(dir, "apm.yml"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(after) != initial {
			t.Errorf("apm.yml changed on rejected project-scope add:\n%s", after)
		}
	})

	t.Run("user scope falls back when manifest name is invalid and dir name is valid", func(t *testing.T) {
		dir := enterTempProject(t, "name: demo\nversion: 1.0.0\ntargets: [claude]\n")
		mktDir := filepath.Join(dir, "my-shop")
		createLocalMarketplacePlugin(t, mktDir, "my shop", "p", "p")

		out, err := runMarketplaceCmd(t, "add", "./my-shop")
		if err != nil {
			t.Fatalf("expected fallback to valid dir name to succeed, got: %v\n%s", err, out)
		}
		if src, _ := marketplace.FindByName("my-shop"); src == nil {
			t.Fatalf("expected my-shop to be registered")
		}
	})
}

func TestMarketplaceAddRegisteredAliasProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(165, 154))
	dirNames := []string{"shop", "my_shop-1.0", "my shop", "shop@home", "shop!", "café", "a b c"}
	manifestNames := []string{"", "valid-name", "also_valid.1", "my shop", "bad@name", "日本語"}
	explicitNames := []string{"", "", "override-alias", "good_name.1"}
	scopes := []string{"user", "project"}

	for i := range 50 {
		const initial = "name: demo\nversion: 1.0.0\ntargets: [claude]\n"
		dir := enterTempProject(t, initial)
		dirName := dirNames[rng.IntN(len(dirNames))]
		manifestName := manifestNames[rng.IntN(len(manifestNames))]
		explicit := explicitNames[rng.IntN(len(explicitNames))]
		scope := scopes[rng.IntN(len(scopes))]

		mktDir := filepath.Join(dir, dirName)
		createLocalMarketplacePlugin(t, mktDir, manifestName, "p", "p")

		args := []string{"add", mktDir, "--scope", scope}
		if explicit != "" {
			args = append(args, "--name", explicit)
		}

		var wantName string
		switch {
		case explicit != "":
			wantName = explicit
		case isUsableMarketplaceAliasOracle(manifestName):
			wantName = manifestName
		default:
			wantName = dirName
		}
		wantOK := isUsableMarketplaceAliasOracle(wantName)

		out, err := runMarketplaceCmd(t, args...)
		if !wantOK {
			if err == nil {
				t.Errorf("case %d (scope=%s dir=%q manifest=%q explicit=%q): expected error for unusable alias %q, got nil (out=%s)", i, scope, dirName, manifestName, explicit, wantName, out)
				continue
			}
			if !strings.Contains(err.Error(), "--name") {
				t.Errorf("case %d: error %v does not suggest --name", i, err)
			}
			if scope == "user" {
				sources, lerr := marketplace.LoadRegistry()
				if lerr != nil {
					t.Fatal(lerr)
				}
				if len(sources) != 0 {
					t.Errorf("case %d: unusable alias %q was registered: %+v", i, wantName, sources)
				}
			} else {
				after, rerr := os.ReadFile(filepath.Join(dir, "apm.yml"))
				if rerr != nil {
					t.Fatal(rerr)
				}
				if string(after) != initial {
					t.Errorf("case %d: apm.yml modified for unusable alias %q:\n%s", i, wantName, after)
				}
			}
			continue
		}

		if err != nil {
			t.Errorf("case %d (scope=%s dir=%q manifest=%q explicit=%q): expected success for %q, got %v\n%s", i, scope, dirName, manifestName, explicit, wantName, err, out)
			continue
		}
		if !marketplace.IsAlias(wantName) {
			t.Errorf("case %d: registered alias %q failed marketplace.IsAlias", i, wantName)
		}
		plugin, mkt, _, ok, perr := marketplace.ParseRef("p@" + wantName)
		if perr != nil || !ok || plugin != "p" || mkt != wantName {
			t.Errorf("case %d: ParseRef(p@%s) = (%q, %q, ok=%v, err=%v)", i, wantName, plugin, mkt, ok, perr)
		}
		if scope == "user" {
			src, serr := marketplace.FindByName(wantName)
			if serr != nil || src == nil {
				t.Errorf("case %d: FindByName(%q) = (%v, %v)", i, wantName, src, serr)
			}
			deps := &installDeps{tags: &mockInstallTagLister{}, loader: &mockInstallLoader{}, verbose: false}
			if iout, ierr := captureStdoutRun(t, func() error {
				return runInstall(deps, false, false, "", nil, []string{"p@" + wantName})
			}); ierr != nil {
				t.Errorf("case %d: install p@%s failed: %v\n%s", i, wantName, ierr, iout)
			}
		}
	}
}
