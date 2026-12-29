package deploy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func oracleReadTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return out
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			target, rerr := os.Readlink(p)
			if rerr != nil {
				return rerr
			}
			out[slash] = "LINK:" + target
			return nil
		}
		if d.IsDir() {
			out[slash] = "DIR"
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		out[slash] = "FILE:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

func makeLargeSkill(t *testing.T, root, name string, count int) string {
	t.Helper()
	skillDir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(skillDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		f := filepath.Join(skillDir, "data", "f"+string(rune('a'+(i%26)))+string(rune('0'+(i/26)))+".txt")
		if err := os.WriteFile(f, []byte("payload-"+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return skillDir
}

func hasSkillStageEntry(t *testing.T, parentDir string) bool {
	t.Helper()
	entries, err := os.ReadDir(parentDir)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".apm-skill-") && strings.HasSuffix(e.Name(), ".tmp") {
			return true
		}
	}
	return false
}

func TestDeploySkillTo_Property_ArbitraryInterruptAlwaysAtomicAndRecovers(t *testing.T) {
	srcRoot := t.TempDir()
	skillSrc := makeLargeSkill(t, srcRoot, "big", 12)
	oracleProj := t.TempDir()
	p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
	oracleFiles, err := deploySkillTo(p, oracleProj, ".claude/skills")
	if err != nil {
		t.Fatalf("oracle deploy: %v", err)
	}
	oracleTree := oracleReadTree(t, filepath.Join(oracleProj, ".claude"))

	sentinel := errors.New("simulated kill")
	calls := 0
	for stopAt := 0; stopAt <= 15; stopAt++ {
		proj := t.TempDir()
		n := 0
		restore := SetBeforeWrite(func() error {
			n++
			if n > stopAt {
				return sentinel
			}
			return nil
		})
		_, stopErr := deploySkillTo(p, proj, ".claude/skills")
		restore()
		if n > calls {
			calls = n
		}
		destDir := filepath.Join(proj, ".claude", "skills", "big")
		gotAfterStop := oracleReadTree(t, destDir)
		if stopErr != nil && len(gotAfterStop) != 0 {
			t.Fatalf("stopAt=%d: destination must be absent after mid-stage stop, got %d entries", stopAt, len(gotAfterStop))
		}
		if stopErr == nil && !reflect.DeepEqual(oracleReadTree(t, filepath.Join(proj, ".claude")), oracleTree) {
			t.Fatalf("stopAt=%d: completed deploy differs from oracle", stopAt)
		}

		if stopErr != nil {
			staleRoot := filepath.Join(proj, ".claude", "skills", ".apm-skill-999999.tmp")
			stale := filepath.Join(staleRoot, "partial")
			if err := os.MkdirAll(stale, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(staleRoot, skillStageOwnerFile), []byte(skillStageOwnerText), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stale, "junk.txt"), []byte("junk"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		rerunFiles, err := deploySkillTo(p, proj, ".claude/skills")
		if err != nil {
			t.Fatalf("stopAt=%d rerun failed: %v", stopAt, err)
		}
		if !reflect.DeepEqual(rerunFiles, oracleFiles) {
			t.Fatalf("stopAt=%d rerun files = %v, want %v", stopAt, rerunFiles, oracleFiles)
		}
		gotAfterRerun := oracleReadTree(t, filepath.Join(proj, ".claude"))
		if !reflect.DeepEqual(gotAfterRerun, oracleTree) {
			t.Fatalf("stopAt=%d rerun tree differs from oracle", stopAt)
		}
		if hasSkillStageEntry(t, filepath.Join(proj, ".claude", "skills")) {
			t.Fatalf("stopAt=%d left stale staging dir after rerun", stopAt)
		}
	}
	if calls < 10 {
		t.Fatalf("expected >=10 BeforeWrite calls, got %d", calls)
	}
}

func TestDeploySkillTo_NeverOverwritesUserSkillAndKeepsNonStageDirs(t *testing.T) {
	srcRoot := t.TempDir()
	skillSrc := makeLargeSkill(t, srcRoot, "big", 4)
	proj := t.TempDir()

	userSkill := filepath.Join(proj, ".claude", "skills", "big")
	if err := os.MkdirAll(userSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkill, "SKILL.md"), []byte("user content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userCustomStageLookalike := filepath.Join(proj, ".claude", "skills", ".apm-skill-custom.tmp")
	if err := os.MkdirAll(userCustomStageLookalike, 0o755); err != nil {
		t.Fatal(err)
	}
	staleStage := filepath.Join(proj, ".claude", "skills", ".apm-skill-123456.tmp")
	if err := os.MkdirAll(staleStage, 0o755); err != nil {
		t.Fatal(err)
	}
	var linkLookalike string
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		linkLookalike = filepath.Join(proj, ".claude", "skills", ".apm-skill-777777.tmp")
		if err := os.Symlink(outside, linkLookalike); err != nil {
			t.Fatal(err)
		}
	}

	g := newUnmanagedGuard(&Managed{Root: proj, Paths: map[string]bool{}})
	prev := activeDeployMode.unmanaged
	activeDeployMode.unmanaged = g
	defer func() { activeDeployMode.unmanaged = prev }()

	p := Primitive{Name: "big", Type: TypeSkills, DepKey: "local:dep", SrcPath: skillSrc}
	files, err := deploySkillTo(p, proj, ".claude/skills")
	if err != nil {
		t.Fatalf("deploySkillTo: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("expected skip, got deployed=%v", files)
	}
	got, err := os.ReadFile(filepath.Join(userSkill, "SKILL.md"))
	if err != nil || string(got) != "user content\n" {
		t.Fatalf("user skill overwritten: got %q err=%v", got, err)
	}
	if _, err := os.Stat(staleStage); !os.IsNotExist(err) {
		t.Fatalf("expected stale stage removed, stat err=%v", err)
	}
	if _, err := os.Stat(userCustomStageLookalike); err != nil {
		t.Fatalf("user lookalike dir must survive: %v", err)
	}
	if linkLookalike != "" {
		if _, err := os.Lstat(linkLookalike); err != nil {
			t.Fatalf("symlink lookalike must survive: %v", err)
		}
	}
}

func TestDeploySkillTo_StagedModePreserves0755(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	srcRoot := t.TempDir()
	skillSrc := makeLargeSkill(t, srcRoot, "big", 2)
	proj := t.TempDir()
	p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
	if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(proj, ".claude", "skills", "big"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("dest dir mode = %o, want 755", info.Mode().Perm())
	}
}

func TestRemoveDeployedFiles_Property_MissingIntermediatePrunesOnlyRecordedAncestors(t *testing.T) {
	rel1 := ".agents/skills/a/SKILL.md"
	rel2 := ".agents/agents/a.md"

	oracleDir := t.TempDir()
	h1 := writeDeployedFile(t, oracleDir, rel1, "skill body\n")
	h2 := writeDeployedFile(t, oracleDir, rel2, "agent body\n")
	userEmpty := filepath.Join(oracleDir, ".claude")
	if err := os.MkdirAll(userEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	userSiblingEmpty := filepath.Join(oracleDir, ".github", "notes")
	if err := os.MkdirAll(userSiblingEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{rel1: h1, rel2: h2}
	RemoveDeployedFiles(oracleDir, []string{rel1, rel2}, hashes)
	oracleTree := oracleReadTree(t, oracleDir)
	if _, exists := oracleTree[".agents"]; exists {
		t.Fatalf("oracle still has .agents: %v", oracleTree)
	}
	if _, exists := oracleTree[".claude"]; !exists {
		t.Fatalf("oracle dropped user .claude: %v", oracleTree)
	}

	proj := t.TempDir()
	writeDeployedFile(t, proj, rel1, "skill body\n")
	writeDeployedFile(t, proj, rel2, "agent body\n")
	if err := os.MkdirAll(filepath.Join(proj, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, ".github", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(proj, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(proj, ".agents", "agents")); err != nil {
		t.Fatal(err)
	}

	RemoveDeployedFiles(proj, []string{rel1, rel2}, hashes)
	gotTree := oracleReadTree(t, proj)
	if !reflect.DeepEqual(gotTree, oracleTree) {
		t.Fatalf("got tree = %v, want %v", gotTree, oracleTree)
	}

	userAgents := t.TempDir()
	if err := os.MkdirAll(filepath.Join(userAgents, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	RemoveDeployedFiles(userAgents, []string{".claude/skills/x/SKILL.md"}, map[string]string{".claude/skills/x/SKILL.md": h1})
	if _, err := os.Stat(filepath.Join(userAgents, ".agents")); err != nil {
		t.Fatalf("user empty .agents must survive when lock has no .agents path: %v", err)
	}

	nonEmpty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(nonEmpty, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, ".agents", "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	RemoveDeployedFiles(nonEmpty, []string{rel1}, hashes)
	if _, err := os.Stat(filepath.Join(nonEmpty, ".agents", "keep.txt")); err != nil {
		t.Fatalf("user file in .agents must survive: %v", err)
	}
}

func TestDeploySkillTo_PreservesUserNonEmptyStageLookalikesAndCleansOwned(t *testing.T) {
	srcRoot := t.TempDir()
	skillSrc := makeLargeSkill(t, srcRoot, "big", 2)
	proj := t.TempDir()
	skillsDir := filepath.Join(proj, ".claude", "skills")

	userSkill := filepath.Join(skillsDir, ".apm-skill-123.tmp")
	if err := os.MkdirAll(userSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkill, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	wrongMarker := filepath.Join(skillsDir, ".apm-skill-124.tmp")
	if err := os.MkdirAll(wrongMarker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongMarker, skillStageOwnerFile), []byte("wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongMarker, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	var linkMarker string
	if runtime.GOOS != "windows" {
		outsideMarker := filepath.Join(t.TempDir(), skillStageOwnerFile)
		if err := os.WriteFile(outsideMarker, []byte(skillStageOwnerText), 0o600); err != nil {
			t.Fatal(err)
		}
		linkMarker = filepath.Join(skillsDir, ".apm-skill-125.tmp")
		if err := os.MkdirAll(linkMarker, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideMarker, filepath.Join(linkMarker, skillStageOwnerFile)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(linkMarker, "keep.txt"), []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ownedStage := filepath.Join(skillsDir, ".apm-skill-126.tmp")
	if err := os.MkdirAll(ownedStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedStage, skillStageOwnerFile), []byte(skillStageOwnerText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedStage, "partial.txt"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	emptyStage := filepath.Join(skillsDir, ".apm-skill-127.tmp")
	if err := os.MkdirAll(emptyStage, 0o755); err != nil {
		t.Fatal(err)
	}

	p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
	if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
		t.Fatalf("deploySkillTo: %v", err)
	}

	gotUser, err := os.ReadFile(filepath.Join(userSkill, "SKILL.md"))
	if err != nil || string(gotUser) != "mine" {
		t.Fatalf("user .apm-skill-123.tmp/SKILL.md = %q err=%v, want mine", gotUser, err)
	}
	if _, err := os.Stat(filepath.Join(wrongMarker, "keep.txt")); err != nil {
		t.Fatalf("wrong-marker dir must survive: %v", err)
	}
	if linkMarker != "" {
		if _, err := os.Stat(filepath.Join(linkMarker, "keep.txt")); err != nil {
			t.Fatalf("symlink-marker dir must survive: %v", err)
		}
	}
	if _, err := os.Stat(ownedStage); !os.IsNotExist(err) {
		t.Fatalf("owned stale stage must be removed, err=%v", err)
	}
	if _, err := os.Stat(emptyStage); !os.IsNotExist(err) {
		t.Fatalf("empty stale stage must be removed, err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(skillsDir, "big", skillStageOwnerFile)); !os.IsNotExist(err) {
		t.Fatalf("deployed skill must not contain owner marker, err=%v", err)
	}
}

func TestDeploySkillTo_SourceContainingStageOwnerFileAndDir(t *testing.T) {
	t.Run("root file and nested file", func(t *testing.T) {
		srcRoot := t.TempDir()
		skillSrc := makeLargeSkill(t, srcRoot, "big", 1)
		if err := os.WriteFile(filepath.Join(skillSrc, skillStageOwnerFile), []byte("user-owner-data\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(skillSrc, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillSrc, "sub", skillStageOwnerFile), []byte("nested-owner\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		proj := t.TempDir()
		p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
		if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
			t.Fatalf("deploySkillTo: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(proj, ".claude", "skills", "big", skillStageOwnerFile))
		if err != nil || string(got) != "user-owner-data\n" {
			t.Fatalf("root owner file = %q err=%v", got, err)
		}
		nested, err := os.ReadFile(filepath.Join(proj, ".claude", "skills", "big", "sub", skillStageOwnerFile))
		if err != nil || string(nested) != "nested-owner\n" {
			t.Fatalf("nested owner file = %q err=%v", nested, err)
		}
	})

	t.Run("root directory", func(t *testing.T) {
		srcRoot := t.TempDir()
		skillSrc := makeLargeSkill(t, srcRoot, "big", 1)
		ownerDir := filepath.Join(skillSrc, skillStageOwnerFile)
		if err := os.MkdirAll(ownerDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ownerDir, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		proj := t.TempDir()
		p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
		if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
			t.Fatalf("deploySkillTo: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(proj, ".claude", "skills", "big", skillStageOwnerFile, "inside.txt"))
		if err != nil || string(got) != "inside\n" {
			t.Fatalf("owner dir file = %q err=%v", got, err)
		}
	})

	t.Run("uppercase root file preserves name and content", func(t *testing.T) {
		const upperName = ".APM-STAGE-OWNER"
		srcRoot := t.TempDir()
		skillSrc := makeLargeSkill(t, srcRoot, "big", 1)
		if err := os.WriteFile(filepath.Join(skillSrc, upperName), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		proj := t.TempDir()
		p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
		if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
			t.Fatalf("deploySkillTo: %v", err)
		}
		dest := filepath.Join(proj, ".claude", "skills", "big")
		entries, err := os.ReadDir(dest)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if e.Name() == upperName {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected exact entry %s in %s, got %v", upperName, dest, entries)
		}
		got, err := os.ReadFile(filepath.Join(dest, upperName))
		if err != nil || string(got) != "mine\n" {
			t.Fatalf("owner file = %q err=%v, want mine\\n", got, err)
		}
	})

	t.Run("uppercase root directory preserves name and content", func(t *testing.T) {
		const upperName = ".APM-STAGE-OWNER"
		srcRoot := t.TempDir()
		skillSrc := makeLargeSkill(t, srcRoot, "big", 1)
		ownerDir := filepath.Join(skillSrc, upperName)
		if err := os.MkdirAll(ownerDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ownerDir, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		proj := t.TempDir()
		p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
		if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
			t.Fatalf("deploySkillTo: %v", err)
		}
		dest := filepath.Join(proj, ".claude", "skills", "big")
		entries, err := os.ReadDir(dest)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if e.Name() == upperName && e.IsDir() {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected exact directory %s in %s, got %v", upperName, dest, entries)
		}
		got, err := os.ReadFile(filepath.Join(dest, upperName, "inside.txt"))
		if err != nil || string(got) != "inside\n" {
			t.Fatalf("owner dir file = %q err=%v, want inside\\n", got, err)
		}
	})

	t.Run("mixed case root files on case-sensitive fs", func(t *testing.T) {
		const upperName = ".APM-STAGE-OWNER"
		srcRoot := t.TempDir()
		skillSrc := makeLargeSkill(t, srcRoot, "big", 1)
		if err := os.WriteFile(filepath.Join(skillSrc, skillStageOwnerFile), []byte("lower\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillSrc, upperName), []byte("upper\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		srcEntries, err := os.ReadDir(skillSrc)
		if err != nil {
			t.Fatal(err)
		}
		caseMatches := 0
		for _, e := range srcEntries {
			if strings.EqualFold(e.Name(), skillStageOwnerFile) {
				caseMatches++
			}
		}
		if caseMatches < 2 {
			t.Skip("filesystem is case-insensitive")
		}
		proj := t.TempDir()
		p := Primitive{Name: "big", Type: TypeSkills, SrcPath: skillSrc}
		if _, err := deploySkillTo(p, proj, ".claude/skills"); err != nil {
			t.Fatalf("deploySkillTo: %v", err)
		}
		dest := filepath.Join(proj, ".claude", "skills", "big")
		gotLower, err := os.ReadFile(filepath.Join(dest, skillStageOwnerFile))
		if err != nil || string(gotLower) != "lower\n" {
			t.Fatalf("lower = %q err=%v", gotLower, err)
		}
		gotUpper, err := os.ReadFile(filepath.Join(dest, upperName))
		if err != nil || string(gotUpper) != "upper\n" {
			t.Fatalf("upper = %q err=%v", gotUpper, err)
		}
	})
}
