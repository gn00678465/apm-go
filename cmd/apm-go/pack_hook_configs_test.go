package main

import (
	"strings"
	"testing"
)

const lockWithHookConfigs = "lockfile_version: '1'\ndependencies: []\nhook_configs:\n  .claude/settings.json:\n    _local/demo: sha256:aa\n    local-bundle::kit: sha256:bb\n"

func (b packBox) hasHookConfigs(bundle string) bool {
	b.t.Helper()
	text := ""
	switch {
	case strings.HasSuffix(bundle, ".zip"):
		for _, e := range readZip(b.t, b.path(bundle)) {
			text += e[1]
		}
	case strings.HasSuffix(bundle, ".tar.gz"):
		text = string(gunzip([]byte(b.read(bundle))))
	default:
		text = b.read(bundle + "/apm.lock.yaml")
	}
	if !strings.Contains(text, "bundle_files:") {
		b.t.Fatalf("%s has no lock:\n%s", bundle, text)
	}
	return strings.Contains(text, "hook_configs") || strings.Contains(text, "local-bundle::kit")
}

func TestPackKeepsTheHookConfigsOfTheProjectOutOfTheBundle(t *testing.T) {
	t.Parallel()
	for format, args := range map[string][]string{
		"":        {"pack"},
		".zip":    {"pack", "--archive"},
		".tar.gz": {"pack", "--archive", "--archive-format", "tar.gz"},
	} {
		t.Run("bundle"+format, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			b.write("apm.lock.yaml", lockWithHookConfigs)
			b.succeeds(args...)
			if b.hasHookConfigs(bundleDirRel + format) {
				t.Error("the lock in a new bundle has the hook_configs of the project")
			}
			if b.read("apm.lock.yaml") != lockWithHookConfigs {
				t.Error("pack changed the lock of the project")
			}

			b.remove("build")
			b.succeeds("pack")
			lock := b.read(bundleDirRel + "/apm.lock.yaml")
			if !strings.Contains(lock, "hook_configs:") {
				lock += lockWithHookConfigs[strings.Index(lockWithHookConfigs, "hook_configs:"):]
			}
			b.write(bundleDirRel+"/apm.lock.yaml", lock)
			if format != "" {
				var files [][2]string
				for name, kind := range b.tree() {
					if rel, ok := strings.CutPrefix(name, "/build/"); ok && kind != "directory" {
						files = append(files, [2]string{rel, b.read("build/" + rel)})
					}
				}
				b.remove(bundleDirRel)
				write := writeZip
				if format == ".tar.gz" {
					write = writeTarGz
				}
				write(t, b.path(bundleDirRel+format), files)
			}
			if !b.hasHookConfigs(bundleDirRel + format) {
				t.Fatal("the bundle of an earlier apm-go has no hook_configs")
			}
			b.succeeds(args...)
			if b.hasHookConfigs(bundleDirRel + format) {
				t.Error("the lock in the bundle still has the hook_configs of the project")
			}
			b.noScratch()
		})
	}
}
