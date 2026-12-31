package lockfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
	"go.yaml.in/yaml/v4"
)

func randomHex(rng *rand.Rand, n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[rng.IntN(len(digits))]
	}
	return string(b)
}

func randomLockfile(rng *rand.Rand) *Lockfile {
	nDeps := rng.IntN(5)
	deps := make([]LockedDep, 0, nDeps)
	used := map[string]bool{}
	for i := 0; i < nDeps; i++ {
		repo := fmt.Sprintf("org%d/pkg%d", rng.IntN(5), rng.IntN(20))
		vpath := ""
		if rng.IntN(3) == 0 {
			vpath = fmt.Sprintf("skills/s%d", rng.IntN(5))
		}
		key := repo
		if vpath != "" {
			key = repo + "/" + vpath
		}
		if used[key] {
			continue
		}
		used[key] = true

		sources := []string{"git", "registry", "local"}
		src := sources[rng.IntN(len(sources))]
		dep := LockedDep{
			RepoURL:        repo,
			VirtualPath:    vpath,
			IsVirtual:      vpath != "",
			Source:         src,
			Depth:          1 + rng.IntN(3),
			DeployedFiles:  []string{fmt.Sprintf(".github/instructions/p%d.instructions.md", i)},
			DeployedHashes: map[string]string{fmt.Sprintf(".github/instructions/p%d.instructions.md", i): "sha256:" + randomHex(rng, 64)},
		}
		switch src {
		case "git":
			dep.Host = "github.com"
			dep.ResolvedCommit = randomHex(rng, 40)
			dep.ResolvedRef = "main"
		case "registry":
			dep.Version = fmt.Sprintf("1.%d.%d", rng.IntN(5), rng.IntN(5))
			dep.ResolvedHash = "sha256:" + randomHex(rng, 64)
			dep.ContentHash = "sha256:" + randomHex(rng, 64)
			if vpath != "" && rng.IntN(2) == 0 {
				dep.DirectoryHash = dep.ContentHash
			}
		case "local":
			dep.LocalPath = fmt.Sprintf("./local/p%d", i)
		}
		deps = append(deps, dep)
	}

	var staged []string
	stagedHashes := map[string]string{}
	for _, n := range rng.Perm(5)[:rng.IntN(4)] {
		p := fmt.Sprintf("apm_modules/pub%d/.apm/instructions/r%d.instructions.md", rng.IntN(3), n)
		staged = append(staged, p)
		stagedHashes[p] = "sha256:" + randomHex(rng, 64)
	}
	slices.Sort(staged)

	deployed := []string{".github/instructions/local.instructions.md"}
	deployedHashes := map[string]string{deployed[0]: "sha256:" + randomHex(rng, 64)}
	bundled := map[string]bool{}
	for _, n := range rng.Perm(6)[:rng.IntN(5)] {
		p := fmt.Sprintf(".claude/skills/b%d/f%d.md", rng.IntN(3), n)
		if n%2 == 0 {
			p = fmt.Sprintf(".agents/skills/b%d/f%d.md", rng.IntN(3), n)
		}
		deployed = append(deployed, p)
		deployedHashes[p] = "sha256:" + randomHex(rng, 64)
		bundled[p] = true
	}
	slices.Sort(deployed)

	hooks := map[string]map[string]string{}
	for _, config := range []string{".agents/hooks.json", ".claude/settings.json", ".codex/hooks.json"}[:rng.IntN(4)] {
		hooks[config] = map[string]string{}
		for _, n := range rng.Perm(4)[:1+rng.IntN(4)] {
			hooks[config][[]string{"_local", "_local/my proj", "org1/pkg", "local-bundle::kit"}[n]] = "sha256:" + randomHex(rng, 64)
		}
	}

	return &Lockfile{
		HookConfigs:       hooks,
		LocalBundleFiles:  bundled,
		LocalStagedFiles:  staged,
		LocalStagedHashes: stagedHashes,

		Version:             "1",
		APMVersion:          "0.4.0",
		Dependencies:        deps,
		LocalDeployedFiles:  deployed,
		LocalDeployedHashes: deployedHashes,
		MCPServers:          []string{"srv-a", "srv-b"},
		MCPTargetServers: map[string][]string{
			"claude": {"srv-a", "srv-b"},
		},
	}
}

func TestWriteParseRoundTripSemanticEqualProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(71, 82))
	for i := 0; i < 100; i++ {
		lf := randomLockfile(rng)
		data1, err := WriteLockfile(lf, nil)
		if err != nil {
			t.Fatalf("case %d: WriteLockfile error: %v", i, err)
		}
		doc, err := yamlcore.SafeLoad(data1)
		if err != nil {
			t.Fatalf("case %d: SafeLoad error: %v", i, err)
		}
		parsed, err := ParseLockfile(doc)
		if err != nil {
			t.Fatalf("case %d: ParseLockfile error: %v", i, err)
		}
		if !IsSemanticEqual(lf, parsed) {
			t.Fatalf("case %d: round-trip lockfile not semantically equal", i)
		}

		if len(lf.LocalStagedFiles) > 0 {
			fewer, rehashed := *parsed, *parsed
			fewer.LocalStagedFiles = parsed.LocalStagedFiles[1:]
			rehashed.LocalStagedHashes = maps.Clone(parsed.LocalStagedHashes)
			rehashed.LocalStagedHashes[parsed.LocalStagedFiles[0]] = "sha256:" + randomHex(rng, 64)
			if IsSemanticEqual(lf, &fewer) || IsSemanticEqual(lf, &rehashed) {
				t.Fatalf("case %d: a change of the staged files is not a difference", i)
			}
		}

		if !maps.EqualFunc(lf.HookConfigs, parsed.HookConfigs, maps.Equal[map[string]string]) {
			t.Fatalf("case %d: hooks %v read back as %v", i, lf.HookConfigs, parsed.HookConfigs)
		}
		if bytes.Contains(data1, []byte("hook_configs")) != (len(lf.HookConfigs) > 0) {
			t.Fatalf("case %d: hooks %v written as\n%s", i, lf.HookConfigs, data1)
		}
		for config := range lf.HookConfigs {
			changed := *parsed
			changed.HookConfigs = maps.Clone(parsed.HookConfigs)
			delete(changed.HookConfigs, config)
			if IsSemanticEqual(lf, &changed) {
				t.Fatalf("case %d: the hooks of %s are gone and it is no difference", i, config)
			}
			changed.HookConfigs[config] = maps.Clone(parsed.HookConfigs[config])
			for source := range changed.HookConfigs[config] {
				changed.HookConfigs[config][source] = "sha256:" + randomHex(rng, 64)
				break
			}
			if IsSemanticEqual(lf, &changed) {
				t.Fatalf("case %d: another hash of a hook of %s is no difference", i, config)
			}
		}

		unknown := bytes.Replace(data1, []byte("dependencies:"), []byte("x-other: kept\ndependencies:"), 1)
		doc, err = yamlcore.SafeLoad(unknown)
		if err != nil {
			t.Fatal(err)
		}
		withUnknown, err := WriteLockfile(lf, doc)
		if err != nil {
			t.Fatal(err)
		}
		if doc, err = yamlcore.SafeLoad(withUnknown); err != nil {
			t.Fatal(err)
		}
		again, err := ParseLockfile(doc)
		if err != nil || !IsSemanticEqual(lf, again) {
			t.Fatalf("case %d: not equal beside an unknown key: %v", i, err)
		}
		if got, _ := findMapScalar(doc.Content[0], "x-other"); got != "kept" {
			t.Fatalf("case %d: the unknown key is gone:\n%s", i, withUnknown)
		}

		if !maps.Equal(lf.LocalBundleFiles, parsed.LocalBundleFiles) {
			t.Fatalf("case %d: bundle files %v read back as %v", i, lf.LocalBundleFiles, parsed.LocalBundleFiles)
		}
		if own := parsed.OwnDeployedFiles(); !slices.Equal(own, []string{".github/instructions/local.instructions.md"}) {
			t.Fatalf("case %d: own files %v", i, own)
		}
		if len(lf.LocalBundleFiles) > 0 {
			unowned := *parsed
			unowned.LocalBundleFiles = nil
			if IsSemanticEqual(lf, &unowned) {
				t.Fatalf("case %d: a change of the bundle's ownership is not a difference", i)
			}
		}

		data2, err := WriteLockfile(parsed, nil)
		if err != nil {
			t.Fatalf("case %d: second WriteLockfile error: %v", i, err)
		}
		if !bytes.Equal(data1, data2) {
			t.Fatalf("case %d: serialization not idempotent", i)
		}

		permuted := *lf
		permuted.Dependencies = append([]LockedDep(nil), lf.Dependencies...)
		rng.Shuffle(len(permuted.Dependencies), func(a, b int) {
			permuted.Dependencies[a], permuted.Dependencies[b] = permuted.Dependencies[b], permuted.Dependencies[a]
		})
		dataPerm, err := WriteLockfile(&permuted, nil)
		if err != nil {
			t.Fatalf("case %d: permuted WriteLockfile error: %v", i, err)
		}
		if !bytes.Equal(data1, dataPerm) {
			t.Fatalf("case %d: WriteLockfile depends on input dependency order", i)
		}
	}
}

func TestWritePreservesUnknownXFieldsProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(93, 104))
	for i := 0; i < 60; i++ {
		topKey := fmt.Sprintf("x-custom-top-%d", rng.IntN(100))
		topVal := fmt.Sprintf("val-%d", rng.IntN(1000))
		entryKey := fmt.Sprintf("x-custom-dep-%d", rng.IntN(100))
		entryVal := fmt.Sprintf("depval-%d", rng.IntN(1000))
		commit := randomHex(rng, 40)

		raw := fmt.Sprintf(
			"lockfile_version: '1'\n%s: %s\ndependencies:\n- repo_url: org/pkg\n  resolved_commit: %s\n  source: git\n  %s: %s\n",
			topKey, topVal, commit, entryKey, entryVal,
		)
		origDoc, err := yamlcore.SafeLoad([]byte(raw))
		if err != nil {
			t.Fatalf("case %d: SafeLoad original error: %v", i, err)
		}
		lf, err := ParseLockfile(origDoc)
		if err != nil {
			t.Fatalf("case %d: ParseLockfile error: %v", i, err)
		}
		out, err := WriteLockfile(lf, origDoc)
		if err != nil {
			t.Fatalf("case %d: WriteLockfile error: %v", i, err)
		}
		outDoc, err := yamlcore.SafeLoad(out)
		if err != nil {
			t.Fatalf("case %d: SafeLoad output error: %v", i, err)
		}
		if got, ok := findMapScalar(outDoc.Content[0], topKey); !ok || got != topVal {
			t.Fatalf("case %d: top-level unknown key %q lost: got (%q,%v), want %q", i, topKey, got, ok, topVal)
		}
		depsNode := findMapNode(outDoc.Content[0], "dependencies")
		if depsNode == nil || len(depsNode.Content) != 1 {
			t.Fatalf("case %d: missing dependencies sequence", i)
		}
		if got, ok := findMapScalar(depsNode.Content[0], entryKey); !ok || got != entryVal {
			t.Fatalf("case %d: entry unknown key %q lost: got (%q,%v), want %q", i, entryKey, got, ok, entryVal)
		}
	}
}

func findMapNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(m.Content)-1; i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func findMapScalar(m *yaml.Node, key string) (string, bool) {
	n := findMapNode(m, key)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", false
	}
	return n.Value, true
}

func TestHashEnvelopeAndVerifyConsistencyProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(115, 126))
	dir := t.TempDir()
	for i := 0; i < 100; i++ {
		n := 1 + rng.IntN(256)
		payload := make([]byte, n)
		for j := range payload {
			payload[j] = byte(rng.IntN(256))
		}
		wantSum := sha256.Sum256(payload)
		wantEnv := "sha256:" + hex.EncodeToString(wantSum[:])

		gotEnv := HashBytes(payload)
		if gotEnv != wantEnv {
			t.Fatalf("HashBytes mismatch: got %q, want %q", gotEnv, wantEnv)
		}
		algo, hexPart, err := ParseHashEnvelope(gotEnv)
		if err != nil || algo != "sha256" || hexPart != hex.EncodeToString(wantSum[:]) {
			t.Fatalf("ParseHashEnvelope(%q) = (%q, %q, %v)", gotEnv, algo, hexPart, err)
		}

		rel := fmt.Sprintf("f%d.bin", i)
		full := filepath.Join(dir, rel)
		if err := os.WriteFile(full, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		hashes, err := ComputeDeployedFileHashes([]string{rel}, dir)
		if err != nil {
			t.Fatalf("ComputeDeployedFileHashes error: %v", err)
		}
		if err := VerifyDeployedHashes(hashes, dir); err != nil {
			t.Fatalf("VerifyDeployedHashes failed on unmodified file: %v", err)
		}

		tampered := append([]byte(nil), payload...)
		tampered[0] ^= 0xff
		if err := os.WriteFile(full, tampered, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := VerifyDeployedHashes(hashes, dir); err == nil {
			t.Fatalf("VerifyDeployedHashes accepted 1-byte tampered file %q", rel)
		}
	}
}
