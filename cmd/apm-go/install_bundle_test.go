package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
)

const (
	bundleRuleSource = "---\napplyTo: \"src/**\"\n---\n\nTS-RULE\n"
	bundleClaudeRule = "---\npaths:\n  - \"src/**\"\n---\n\nTS-RULE\n"
	bundleStagedRule = "apm_modules/pub/.apm/instructions/ts.instructions.md"
)

func newBundleBox(t *testing.T, manifest string, files map[string]string) staleBox {
	t.Helper()
	b := newStaleBox(t, map[string]string{
		"pub/apm.yml": "name: pub\nversion: 1.0.0\nlicense: MIT\ndependencies:\n  apm: []\n",
		"pub/.apm/instructions/ts.instructions.md": bundleRuleSource,
		"pub/.apm/skills/sk/SKILL.md":              "---\nname: sk\ndescription: d\n---\nSK\n",
	})
	if err := os.MkdirAll(b.path("."), 0o755); err != nil {
		t.Fatal(err)
	}
	if manifest != "" {
		b.write(t, map[string]string{"proj/apm.yml": manifest})
	}
	b.write(t, files)
	res := mustRunChild(t, filepath.Join(b.root, "pub"), filepath.Join(b.root, "home"), nil, "pack")
	if res.code != 0 {
		t.Fatalf("pack: exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	return b
}

const bundleArg = "../pub/build/pub-1.0.0"

func (b staleBox) lock(t *testing.T) *lockfile.Lockfile {
	t.Helper()
	data, err := os.ReadFile(b.path("apm.lock.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func (b staleBox) files(t *testing.T) []string {
	t.Helper()
	var got []string
	err := filepath.WalkDir(b.path("."), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(b.path("."), p)
		got = append(got, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return got
}

func TestBundleInstall_TargetOrder(t *testing.T) {
	t.Parallel()
	claude := []string{".claude/rules/ts.md", ".claude/skills/sk/SKILL.md"}
	copilot := []string{".agents/skills/sk/SKILL.md", ".github/instructions/ts.instructions.md"}
	tests := []struct {
		name, manifest string
		detected       map[string]string
		args           []string
		want           []string
	}{
		{"targets of apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil, nil, claude},
		{"--target before targets", "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil, []string{"--target", "copilot"}, copilot},
		{"targets before detection", "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{"proj/.github/copilot-instructions.md": "x\n"}, nil, claude},
		{"detection without targets", "name: p\nversion: 1.0.0\n", map[string]string{"proj/CLAUDE.md": "x\n"}, nil, claude},
		{"detection without apm.yml", "", map[string]string{"proj/CLAUDE.md": "x\n"}, nil, claude},
		{"--target with a broken apm.yml", "name: [\n", nil, []string{"--target", "copilot"}, copilot},
		{"no target", "name: p\nversion: 1.0.0\n", nil, nil, nil},
	}
	eachConcurrently(len(tests), func(i int) {
		tt := tests[i]
		t.Run(tt.name, func(t *testing.T) {
			b := newBundleBox(t, tt.manifest, tt.detected)
			before := b.files(t)
			b.run(t, append([]string{"install", bundleArg}, tt.args...)...)
			var got []string
			for _, f := range b.files(t) {
				if f != "apm.lock.yaml" && !slices.Contains(before, f) {
					got = append(got, f)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("installed %v, want %v", got, tt.want)
			}
		})
	})
}

func TestBundleInstall_BrokenManifestOrLockWritesNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, line string
		files      map[string]string
	}{
		{"apm.yml", " x parse apm.yml: ", map[string]string{"proj/apm.yml": "name: [\n"}},
		{"apm.lock.yaml", " x parse apm.lock.yaml: ", map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\n", "proj/apm.lock.yaml": "a: [\n"}},
	}
	for _, tt := range tests {
		b := newBundleBox(t, "", tt.files)
		before := b.files(t)
		res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", bundleArg)
		if res.code != 1 || !strings.HasPrefix(res.stdout, tt.line) {
			t.Errorf("%s: exit %d, stdout %q", tt.name, res.code, res.stdout)
		}
		if got := b.files(t); !slices.Equal(got, before) {
			t.Errorf("%s: files %v, want %v", tt.name, got, before)
		}
	}
}

func TestBundleInstall_PackedWithoutLockIsVerified(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil)
	if out := b.run(t, "install", bundleArg); strings.Contains(out, "skipping integrity check") {
		t.Errorf("a new bundle is not verified:\n%s", out)
	}
	b.write(t, map[string]string{"pub/build/pub-1.0.0/skills/sk/SKILL.md": "TAMPERED\n"})
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", bundleArg)
	if res.code != 1 || !strings.Contains(res.stdout, "  - Hash mismatch for skills/sk/SKILL.md") {
		t.Errorf("tampered bundle: exit %d\n%s", res.code, res.stdout)
	}
}

func TestBundleInstall_OldBundleWithoutLock(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil)
	if err := os.Remove(filepath.Join(b.root, "pub", "build", "pub-1.0.0", "apm.lock.yaml")); err != nil {
		t.Fatal(err)
	}
	out := b.run(t, "install", bundleArg)
	if !strings.HasPrefix(out, " ! Bundle has no apm.lock.yaml -- skipping integrity check.") || !strings.Contains(out, " + Installed 2 file(s) from local bundle ") {
		t.Errorf("output:\n%s", out)
	}
	b.run(t, "install", "--frozen")
	b.run(t, "audit")
}

func TestBundleInstall_CleansRetiredInstructionFiles(t *testing.T) {
	t.Parallel()
	const sameHash = "sha256:6cfcba5bd01dfbd02ab8bd9cc8c3d5cf5ce8ff2f0a5c4ee3a4a8fbb8e2ccaa11"
	const oldHash = "sha256:144b85c70a192b8c9e428e83cf57eae38bb98495b59a7c6e2108fd0f18b908a1"
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{
		"proj/.claude/instructions/ts.instructions.md":     "OLD\n",
		"proj/.claude/instructions/old.instructions.md":    "OLD\n",
		"proj/.claude/instructions/edited.instructions.md": "EDITED\n",
		"proj/.claude/instructions/mine.md":                "MINE\n",
		"proj/.github/instructions/old.instructions.md":    "OLD\n",
		"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n" +
			"- .claude/instructions/edited.instructions.md\n- .claude/instructions/old.instructions.md\n- .claude/instructions/ts.instructions.md\n- .github/instructions/old.instructions.md\n" +
			"local_deployed_file_hashes:\n  .claude/instructions/edited.instructions.md: " + sameHash + "\n" +
			"  .claude/instructions/old.instructions.md: " + oldHash + "\n" +
			"  .claude/instructions/ts.instructions.md: " + oldHash + "\n" +
			"  .github/instructions/old.instructions.md: " + oldHash + "\n",
	})
	out := b.run(t, "install", bundleArg)

	for _, want := range []string{
		" i Cleaned 1 stale instruction file of an earlier bundle install\n  - .claude/instructions/ts.instructions.md\n",
		" ! keeping \".claude/instructions/edited.instructions.md\": an earlier bundle install left this instruction file, and it may belong to another bundle; reinstall that bundle to migrate it to the new path\n",
		" ! keeping \".claude/instructions/old.instructions.md\": an earlier bundle install left this instruction file, and it may belong to another bundle; reinstall that bundle to migrate it to the new path\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	want := []string{
		".claude/instructions/edited.instructions.md", ".claude/instructions/mine.md", ".claude/instructions/old.instructions.md",
		".claude/rules/ts.md", ".claude/skills/sk/SKILL.md", ".github/instructions/old.instructions.md", "apm.lock.yaml", "apm.yml",
	}
	if got := b.files(t); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	lock := b.lock(t)
	recorded := []string{".claude/instructions/edited.instructions.md", ".claude/instructions/old.instructions.md", ".claude/rules/ts.md", ".claude/skills/sk/SKILL.md", ".github/instructions/old.instructions.md"}
	if !slices.Equal(lock.LocalDeployedFiles, recorded) || !slices.Equal(slices.Sorted(maps.Keys(lock.LocalDeployedHashes)), recorded) {
		t.Errorf("lock records %v and hashes of %v, want %v", lock.LocalDeployedFiles, slices.Sorted(maps.Keys(lock.LocalDeployedHashes)), recorded)
	}
	if got := lock.LocalDeployedHashes[".claude/instructions/edited.instructions.md"]; got != sameHash {
		t.Errorf("the kept file's hash is %s, want the old %s", got, sameHash)
	}

	b.write(t, map[string]string{"proj/.claude/instructions/ts.instructions.md": "EDITED\n"})
	b.write(t, map[string]string{"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n" +
		"- .claude/instructions/ts.instructions.md\n" +
		"local_deployed_file_hashes:\n  .claude/instructions/ts.instructions.md: " + sameHash + "\n"})
	out = b.run(t, "install", bundleArg)
	if !strings.Contains(out, " ! keeping \".claude/instructions/ts.instructions.md\": modified since deploy (hash mismatch)\n") || strings.Contains(out, "Cleaned") {
		t.Errorf("edited matching instruction:\n%s", out)
	}
}

func TestBundleInstall_OtherBundleOldInstructionPreserved(t *testing.T) {
	t.Parallel()
	const ruleA = "---\napplyTo: \"**\"\n---\n\nrule a\n"
	const oldA = ".claude/instructions/a.instructions.md"
	hashA := lockfile.HashBytes([]byte(ruleA))
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{
		"proj/" + oldA: ruleA,
		"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- " + oldA + "\n" +
			"local_deployed_file_hashes:\n  " + oldA + ": " + hashA + "\n",
	})
	aaa := b.repack(t, "aaa", map[string]string{"instructions/a.instructions.md": ruleA})
	bbb := b.repack(t, "bbb", map[string]string{"agents/b.agent.md": "---\nname: b\ndescription: b\n---\nb\n"})

	out := b.run(t, "install", bbb)
	if strings.Contains(out, "Cleaned") {
		t.Errorf("installing bbb must not clean aaa's instruction:\n%s", out)
	}
	wantWarn := " ! keeping \"" + oldA + "\": an earlier bundle install left this instruction file, and it may belong to another bundle; reinstall that bundle to migrate it to the new path\n"
	if !strings.Contains(out, wantWarn) {
		t.Errorf("missing warning %q in:\n%s", wantWarn, out)
	}
	if _, err := os.Stat(b.path(oldA)); err != nil {
		t.Errorf("%s should remain on disk: %v", oldA, err)
	}
	if !slices.Contains(b.lock(t).LocalDeployedFiles, oldA) {
		t.Errorf("lock dropped %s", oldA)
	}

	out = b.run(t, "install", aaa)
	if !strings.Contains(out, " i Cleaned 1 stale instruction file of an earlier bundle install\n  - "+oldA+"\n") {
		t.Errorf("reinstalling aaa should clean %s:\n%s", oldA, out)
	}
	if _, err := os.Stat(b.path(oldA)); !os.IsNotExist(err) {
		t.Errorf("%s should be removed after reinstalling aaa: %v", oldA, err)
	}
	if _, err := os.Stat(b.path(".claude/rules/a.md")); err != nil {
		t.Errorf(".claude/rules/a.md missing after reinstalling aaa: %v", err)
	}
}

func TestBundleInstall_OldInstructionKeptWhenRuleIsUsersFile(t *testing.T) {
	t.Parallel()
	const oldTS = ".claude/instructions/ts.instructions.md"
	oldHash := lockfile.HashBytes([]byte("OLD\n"))
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{
		"proj/" + oldTS:            "OLD\n",
		"proj/.claude/rules/ts.md": "MINE\n",
		"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- " + oldTS + "\n" +
			"local_deployed_file_hashes:\n  " + oldTS + ": " + oldHash + "\n",
	})
	out := b.run(t, "install", bundleArg)
	if strings.Contains(out, "Cleaned") || strings.Contains(out, "may belong to another bundle") {
		t.Errorf("unexpected output:\n%s", out)
	}
	if _, err := os.Stat(b.path(oldTS)); err != nil {
		t.Errorf("%s should stay on disk when .claude/rules/ts.md is kept: %v", oldTS, err)
	}
	if !slices.Contains(b.lock(t).LocalDeployedFiles, oldTS) {
		t.Errorf("lock dropped %s", oldTS)
	}
}

func TestBundleInstall_AbsentOtherBundleInstructionNoKeepingWarning(t *testing.T) {
	t.Parallel()
	const gone = ".claude/instructions/gone.instructions.md"
	oldHash := lockfile.HashBytes([]byte("OLD\n"))
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{
		"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- " + gone + "\n" +
			"local_deployed_file_hashes:\n  " + gone + ": " + oldHash + "\n",
	})
	out := b.run(t, "install", bundleArg)
	if strings.Contains(out, "keeping \""+gone+"\"") {
		t.Errorf("must not warn keeping an absent file:\n%s", out)
	}
	if slices.Contains(b.lock(t).LocalDeployedFiles, gone) {
		t.Errorf("lock still records absent %s", gone)
	}
}

func TestBundleInstall_CollidingInstructionsKeepSkippedOldFile(t *testing.T) {
	t.Parallel()
	const (
		brokenInst = "---\napplyTo: **/*.go\n---\nBAD\n"
		oldInst    = "OLD-INST\n"
		oldPlain   = "OLD-PLAIN\n"
	)
	tests := []struct {
		name     string
		target   string
		root     string
		files    map[string]string
		wantGone string
		wantKept string
		wantRule string
	}{
		{
			name:   "claude broken instructions.md kept while md retired",
			target: "claude",
			root:   ".claude",
			files: map[string]string{
				"instructions/a.instructions.md": brokenInst,
				"instructions/a.md":              "PLAIN\n",
			},
			wantGone: ".claude/instructions/a.md",
			wantKept: ".claude/instructions/a.instructions.md",
			wantRule: ".claude/rules/a.md",
		},
		{
			name:   "antigravity broken instructions.md kept while md retired",
			target: "antigravity",
			root:   ".agents",
			files: map[string]string{
				"instructions/a.instructions.md": brokenInst,
				"instructions/a.md":              "PLAIN\n",
			},
			wantGone: ".agents/instructions/a.md",
			wantKept: ".agents/instructions/a.instructions.md",
			wantRule: ".agents/rules/a.md",
		},
		{
			name:   "claude conflicting md kept while instructions.md retired",
			target: "claude",
			root:   ".claude",
			files: map[string]string{
				"instructions/a.instructions.md": "FIRST\n",
				"instructions/a.md":              "SECOND\n",
			},
			wantGone: ".claude/instructions/a.instructions.md",
			wantKept: ".claude/instructions/a.md",
			wantRule: ".claude/rules/a.md",
		},
		{
			name:   "antigravity conflicting md kept while instructions.md retired",
			target: "antigravity",
			root:   ".agents",
			files: map[string]string{
				"instructions/a.instructions.md": "FIRST\n",
				"instructions/a.md":              "SECOND\n",
			},
			wantGone: ".agents/instructions/a.instructions.md",
			wantKept: ".agents/instructions/a.md",
			wantRule: ".agents/rules/a.md",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oldInstPath := tt.root + "/instructions/a.instructions.md"
			oldPlainPath := tt.root + "/instructions/a.md"
			hashInst := lockfile.HashBytes([]byte(oldInst))
			hashPlain := lockfile.HashBytes([]byte(oldPlain))
			b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: ["+tt.target+"]\n", map[string]string{
				"proj/" + oldInstPath:  oldInst,
				"proj/" + oldPlainPath: oldPlain,
				"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n" +
					"- " + oldInstPath + "\n- " + oldPlainPath + "\n" +
					"local_deployed_file_hashes:\n" +
					"  " + oldInstPath + ": " + hashInst + "\n" +
					"  " + oldPlainPath + ": " + hashPlain + "\n",
			})
			pkg := b.repack(t, "collide", tt.files)
			out := b.run(t, "install", pkg)
			if !strings.Contains(out, " i Cleaned 1 stale instruction file of an earlier bundle install\n  - "+tt.wantGone+"\n") {
				t.Errorf("expected %s cleaned in:\n%s", tt.wantGone, out)
			}
			if strings.Contains(out, "may belong to another bundle") {
				t.Errorf("unexpected other-bundle warning in:\n%s", out)
			}
			if _, err := os.Stat(b.path(tt.wantGone)); !os.IsNotExist(err) {
				t.Errorf("%s should be removed: %v", tt.wantGone, err)
			}
			if _, err := os.Stat(b.path(tt.wantKept)); err != nil {
				t.Errorf("%s should remain on disk: %v", tt.wantKept, err)
			}
			if _, err := os.Stat(b.path(tt.wantRule)); err != nil {
				t.Errorf("%s missing: %v", tt.wantRule, err)
			}
			lock := b.lock(t)
			if slices.Contains(lock.LocalDeployedFiles, tt.wantGone) {
				t.Errorf("lock still records removed %s", tt.wantGone)
			}
			if !slices.Contains(lock.LocalDeployedFiles, tt.wantKept) {
				t.Errorf("lock dropped kept %s", tt.wantKept)
			}
			wantHash := hashInst
			if tt.wantKept == oldPlainPath {
				wantHash = hashPlain
			}
			if got := lock.LocalDeployedHashes[tt.wantKept]; got != wantHash {
				t.Errorf("lock hash for %s = %s, want %s", tt.wantKept, got, wantHash)
			}
		})
	}
}

func TestBundleInstall_UnreadableOrCorruptLockFailsClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, content, wantErr string
		unreadable             bool
		symlink                bool
		archive                bool
	}{
		{"corrupt yaml", "a: [b\n", " x parse bundle apm.lock.yaml: ", false, false, false},
		{"empty file", "", " x parse bundle apm.lock.yaml: ", false, false, false},
		{"sequence root", "- item\n", " x parse bundle apm.lock.yaml: ", false, false, false},
		{"pack not mapping", "lockfile_version: '1'\npack: []\n", " x parse bundle apm.lock.yaml: ", false, false, false},
		{"unreadable mode", "a: 1\n", " x read bundle apm.lock.yaml: ", true, false, false},
		{"symlink lock", "", " x read bundle apm.lock.yaml: ", false, true, false},
		{"archive corrupt lock", "a: [b\n", " x parse bundle apm.lock.yaml: ", false, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.unreadable && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("chmod 0000 permission test requires non-root POSIX user")
			}
			b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", nil)
			bdDir := filepath.Join(b.root, "pub", "build", "pub-1.0.0")
			if err := os.WriteFile(filepath.Join(bdDir, "skills", "sk", "SKILL.md"), []byte("TAMPERED\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(bdDir, "apm.lock.yaml")
			if tt.symlink {
				if err := os.Remove(lockPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(b.root, "missing.yaml"), lockPath); err != nil {
					t.Skipf("symlink: %v", err)
				}
			} else {
				if err := os.WriteFile(lockPath, []byte(tt.content), 0o644); err != nil {
					t.Fatal(err)
				}
				if tt.unreadable {
					if err := os.Chmod(lockPath, 0o000); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(lockPath, 0o644) })
				}
			}
			arg := bundleArg
			if tt.archive {
				zipPath := filepath.Join(b.root, "tampered.zip")
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				if err := filepath.WalkDir(bdDir, func(p string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					rel, rerr := filepath.Rel(bdDir, p)
					if rerr != nil {
						return rerr
					}
					w, cerr := zw.Create(filepath.ToSlash(rel))
					if cerr != nil {
						return cerr
					}
					data, rerr := os.ReadFile(p)
					if rerr != nil {
						return rerr
					}
					_, werr := w.Write(data)
					return werr
				}); err != nil {
					t.Fatal(err)
				}
				if err := zw.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				arg = zipPath
			}
			before := b.files(t)
			res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "install", arg, "--target", "claude")
			combined := res.stdout + res.stderr
			if res.code != 1 {
				t.Errorf("exit = %d, want 1\n%s", res.code, combined)
			}
			if strings.Contains(combined, "Bundle has no apm.lock.yaml") {
				t.Errorf("must not claim bundle has no apm.lock.yaml:\n%s", combined)
			}
			if !strings.Contains(combined, tt.wantErr) {
				t.Errorf("missing %q in:\n%s", tt.wantErr, combined)
			}
			if got := b.files(t); !slices.Equal(got, before) {
				t.Errorf("files changed: got %v, want %v", got, before)
			}
		})
	}
}

func TestBundleInstall_UserRuleNeedsForce(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{"proj/.claude/rules/ts.md": "MINE\n"})
	read := func() string {
		data, err := os.ReadFile(b.path(".claude/rules/ts.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	out := b.run(t, "install", bundleArg)
	if line := " ! keeping \".claude/rules/ts.md\": a file with other content is there; run again with --force to overwrite it\n"; !strings.Contains(out, line) || read() != "MINE\n" {
		t.Errorf("rule %q, output:\n%s", read(), out)
	}
	if slices.Contains(b.lock(t).LocalDeployedFiles, ".claude/rules/ts.md") {
		t.Error("the lock records the user's rule")
	}
	b.run(t, "install", bundleArg, "--force")
	if read() != bundleClaudeRule || !slices.Contains(b.lock(t).LocalDeployedFiles, ".claude/rules/ts.md") {
		t.Errorf("after --force: %q, lock %v", read(), b.lock(t).LocalDeployedFiles)
	}
}

func TestBundleInstall_StagedInstructionsReachAgentsMD(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\ndependencies:\n  apm:\n    - ../dep\n", map[string]string{
		"dep/apm.yml": "name: dep\nversion: 1.0.0\n", "dep/.apm/agents/d.agent.md": summaryAgentFile("d", "d"),
	})
	const hint = " ! 1 instruction for codex is not in AGENTS.md yet; run 'apm-go compile' to write AGENTS.md\n"
	if out := b.run(t, "install", bundleArg); !strings.HasSuffix(out, hint) || strings.Contains(out, staleAgentsMDLine) {
		t.Errorf("install of the bundle:\n%s", out)
	}
	b.run(t, "compile")
	compiled := b.agentsMD(t)
	if !strings.Contains(compiled, "## Files matching `src/**`\n\nTS-RULE\n") {
		t.Errorf("AGENTS.md:\n%s", compiled)
	}
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"audit"}, {"uninstall", "../dep"}} {
		if out := b.run(t, args...); strings.Contains(out, staleAgentsMDLine) {
			t.Errorf("%v calls AGENTS.md out of date:\n%s", args, out)
		}
		if got := b.lock(t).LocalStagedFiles; !slices.Equal(got, []string{bundleStagedRule}) {
			t.Errorf("after %v the lock has local_staged_files %v", args, got)
		}
		if _, err := os.Stat(b.path(bundleStagedRule)); err != nil {
			t.Errorf("after %v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"deps", "list"}, {"deps", "tree"}} {
		if out := b.run(t, args...); strings.Contains(out, "orphan") || strings.Contains(out, "pub") {
			t.Errorf("%v names the staging directory:\n%s", args, out)
		}
	}

	if err := os.RemoveAll(b.path("apm_modules")); err != nil {
		t.Fatal(err)
	}
	b.write(t, map[string]string{"proj/.apm/instructions/own.instructions.md": "OWN\n"})
	if out := b.run(t, "install"); strings.Contains(out, staleAgentsMDLine) {
		t.Errorf("install of a clone tells the user to compile the bundle's rule away:\n%s", out)
	}
	out := b.run(t, "compile")
	if want := " ! Skipping " + bundleStagedRule + ": apm.lock.yaml records it for an installed bundle, but it is missing; install the bundle again to have it in AGENTS.md\n"; !strings.Contains(out, want) {
		t.Errorf("compile of a clone: no %q in:\n%s", want, out)
	}
}

func TestBundleInstall_OnlyStagedInstructions(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", nil)
	only := b.repack(t, "only", map[string]string{"instructions/ts.instructions.md": bundleRuleSource})
	want := " + Installed 0 file(s) from local bundle " + only + "\n ! 1 instruction for codex is not in AGENTS.md yet; run 'apm-go compile' to write AGENTS.md\n"
	if out := b.run(t, "install", only); out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
}

func TestBundleInstall_OnlyMCPServersWritesNoLock(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{
		"only/.mcp.json": `{"mcpServers": {"srv": {"type": "stdio", "command": "echo"}}}`,
	})
	b.run(t, "install", b.repack(t, "only", nil))
	if got := b.files(t); !slices.Equal(got, []string{".mcp.json", "apm.yml"}) {
		t.Errorf("files %v", got)
	}
}

func TestBundleInstall_StagedPathLeavesDeployedFiles(t *testing.T) {
	t.Parallel()
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", nil)
	b.run(t, "install", bundleArg)
	sum := b.lock(t).LocalStagedHashes[bundleStagedRule]
	if sum == "" {
		t.Fatalf("no hash recorded for %s", bundleStagedRule)
	}
	b.write(t, map[string]string{"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- " + bundleStagedRule +
		"\nlocal_deployed_file_hashes:\n  " + bundleStagedRule + ": " + sum + "\n"})

	b.run(t, "install", bundleArg)
	lock := b.lock(t)
	if slices.Contains(lock.LocalDeployedFiles, bundleStagedRule) || lock.LocalDeployedHashes[bundleStagedRule] != "" {
		t.Errorf("the staged file is still recorded as deployed: %v %v", lock.LocalDeployedFiles, lock.LocalDeployedHashes)
	}
	if !slices.Equal(lock.LocalStagedFiles, []string{bundleStagedRule}) {
		t.Errorf("local_staged_files: %v", lock.LocalStagedFiles)
	}

	b.run(t, "install")
	if err := os.RemoveAll(b.path("apm_modules")); err != nil {
		t.Fatal(err)
	}
	if out := b.run(t, "install", "--frozen"); !strings.Contains(out, "Frozen install") {
		t.Errorf("frozen install of a clone:\n%s", out)
	}
}

func TestBundleInstall_CRLFScriptIsVerified(t *testing.T) {
	t.Parallel()
	const script = "echo one\r\necho two\r\n"
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", map[string]string{"pub/.apm/skills/sk/run.sh": script})
	b.run(t, "install", bundleArg)
	got, err := os.ReadFile(b.path(".claude/skills/sk/run.sh"))
	if err != nil || string(got) != script {
		t.Errorf("run.sh = %q, %v", got, err)
	}
	b.run(t, "install", "--frozen")
	b.run(t, "audit")
}
