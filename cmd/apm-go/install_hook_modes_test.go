package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func modeArchive(t *testing.T, scriptMode int64, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		mode := int64(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = scriptMode
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(files[name])), Mode: mode}); err != nil {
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
	return buf.Bytes()
}

func wantExecutable(t *testing.T, step, script string) {
	t.Helper()
	info, err := os.Stat(script)
	if err != nil {
		t.Errorf("%s: %v", step, err)
	} else if runtime.GOOS != "windows" && info.Mode() != 0o755 {
		t.Errorf("%s: %s has mode %v, want 0755", step, script, info.Mode())
	}
}

func TestInstallHookScripts_ModeFromTheRegistry(t *testing.T) {
	enableRegistries(t)
	proj := hookProject(t, "claude")
	archive := modeArchive(t, 0o6755, map[string]string{
		"apm.yml": "name: tools\nversion: 1.0.0\n", ".apm/hooks/h.json": hookSourceText("Stop", "${PLUGIN_ROOT}/scripts/run.sh"), "scripts/run.sh": "echo run\n",
	})
	srv := startE2EServer(t, archive, sha256Of(string(archive)))
	manifest := "name: proj\nversion: 1.0.0\ntargets: [claude]\nregistries:\n  local:\n    url: " + srv.URL + "\n    insecure: true\n  default: local\ndependencies:\n  apm:\n"
	for _, id := range []string{"acme/tools", "beta/tools"} {
		manifest += "    - id: " + id + "\n      version: 1.0.0\n"
	}
	writeCompileFile(t, proj, "apm.yml", manifest)
	const script = ".claude/hooks/tools/scripts/run.sh"
	run(t, 0, "install")
	wantExecutable(t, "install", script)
	mustRemove(t, script)
	run(t, 0, "install", "--frozen")
	wantExecutable(t, "frozen install of a removed script", script)
	mustRemoveAll(t, "apm_modules")
	mustRemoveAll(t, ".claude")
	run(t, 0, "install", "--frozen")
	wantExecutable(t, "frozen install of a clean clone", script)
	run(t, 0, "uninstall", "acme/tools")
	wantExecutable(t, "hand-over", script)
	wantIn(t, hookFile(t, "apm.lock.yaml"), "beta/tools", script)
	wantNotIn(t, hookFile(t, "apm.lock.yaml"), "acme/tools")
}

func TestInstallHookScripts_ModeFromABundle(t *testing.T) {
	files := map[string]string{"plugin.json": `{"name":"kit","version":"1.0.0"}`, "hooks.json": hookSourceText("Stop", "./hooks/run.sh"), "hooks/run.sh": "echo run\n"}
	for _, kind := range []string{"directory", "zip", "tar.gz"} {
		t.Run(kind, func(t *testing.T) {
			proj := hookProject(t, "claude")
			bundle := filepath.Join(proj, "kit."+kind)
			switch kind {
			case "directory":
				for name, text := range files {
					writeCompileFile(t, bundle, name, text)
				}
				if err := os.Chmod(filepath.Join(bundle, "hooks/run.sh"), 0o755); err != nil {
					t.Fatal(err)
				}
			case "zip":
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				for _, name := range slices.Sorted(maps.Keys(files)) {
					h := &zip.FileHeader{Name: name, Method: zip.Deflate}
					h.SetMode(0o644)
					if strings.HasSuffix(name, ".sh") {
						h.SetMode(0o755)
					}
					w, err := zw.CreateHeader(h)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := w.Write([]byte(files[name])); err != nil {
						t.Fatal(err)
					}
				}
				if err := zw.Close(); err != nil {
					t.Fatal(err)
				}
				writeCompileFile(t, proj, "kit.zip", buf.String())
			default:
				writeCompileFile(t, proj, "kit.tar.gz", string(modeArchive(t, 0o755, files)))
			}
			run(t, 0, "install", bundle)
			wantExecutable(t, kind, ".claude/hooks/kit/hooks/run.sh")
		})
	}
}

func TestGlobalInstall_RegistryModesAreNotPartOfTheRevision(t *testing.T) {
	files := map[string]string{"SKILL.md": skillDoc("demo", "one"), "scripts/run.sh": "echo run\n"}
	h := sha256.New()
	fmt.Fprintf(h, "f\x00SKILL.md\x00%d\x00%sd\x00scripts\x00f\x00scripts/run.sh\x00%d\x00%s", len(files["SKILL.md"]), files["SKILL.md"], len(files["scripts/run.sh"]), files["scripts/run.sh"])
	want := "sha256-" + hex.EncodeToString(h.Sum(nil))
	e := newGlobalEnv(t)
	reg := newTestRegistry(t)
	reg.versions["1.0.0"] = modeArchive(t, 0o755, files)
	e.mustRun("global", "install", "--registry", reg.ref(), "--target", "claude")
	if got := string(e.state().Skills["demo"].ActiveRev); got != want {
		t.Errorf("revision %s, want %s, as before the modes of an archive were kept", got, want)
	}
	e.assertSkill(projector.TargetClaude, "demo", files["SKILL.md"])
}
