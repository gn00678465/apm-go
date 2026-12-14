package deploy

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// link/win/out-links126.txt, Oracle 0.33.0 on Windows: "\" separates, the
// output is written with "/", a name is spelled as the disk spells it, a
// skill's UP.MD is rewritten, and a drive or a rooted path is kept.
func TestRun_LinksOnWindows(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "apm_modules", "_local", "dep")
	body := "[fwd](../../docs/d.md)\n[bs](..\\..\\docs\\d.md)\n[mix](..\\../docs/d.md)\n[case](../../DOCS/D.MD)\n[drive](C:/x.md)\n[rooted](\\docs\\d.md)\n[ctxbs](..\\context\\c.context.md)\n[ctxcase](../context/C.CONTEXT.MD)\n[q](..\\..\\docs\\d.md#s)\n"
	mkFile(t, mod, "apm.yml", "name: dep\nversion: 1.0.0\n")
	mkFile(t, mod, "docs/d.md", "# d\n")
	mkFile(t, mod, ".apm/context/c.context.md", "# c\n")
	mkFile(t, mod, ".apm/prompts/p.prompt.md", "---\ndescription: p\n---\n"+body)
	mkFile(t, mod, ".apm/skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\n[bs](..\\..\\..\\docs\\d.md)\n[in](ref\\r.md)\n")
	mkFile(t, mod, ".apm/skills/s/ref/r.md", "[up](..\\..\\..\\..\\docs\\d.md)\n")
	mkFile(t, mod, ".apm/skills/s/ref/UP.MD", "[up](../../../../docs/d.md)\n")
	m, resolved := depManifest("_local/dep")
	if _, err := Run([]string{"copilot", "claude"}, dir, m, resolved, nil, "", false, nil); err != nil {
		t.Fatal(err)
	}
	want := "[fwd](../../apm_modules/_local/dep/docs/d.md)\n[bs](../../apm_modules/_local/dep/docs/d.md)\n[mix](../../apm_modules/_local/dep/docs/d.md)\n[case](../../apm_modules/_local/dep/docs/d.md)\n[drive](C:/x.md)\n[rooted](\\docs\\d.md)\n[ctxbs](../../apm_modules/_local/dep/.apm/context/c.context.md)\n[ctxcase](../../apm_modules/_local/dep/.apm/context/c.context.md)\n[q](../../apm_modules/_local/dep/docs/d.md#s)\n"
	if got := readDeployed(t, dir, ".github/prompts/p.prompt.md"); !strings.HasSuffix(got, "---\n"+want) {
		t.Errorf("p.prompt.md:\n%s\nwant the links:\n%s", got, want)
	}
	for path, want := range map[string]string{
		".claude/skills/s/SKILL.md":  "---\nname: s\ndescription: s\n---\n[bs](../../../apm_modules/_local/dep/docs/d.md)\n[in](ref\\r.md)\n",
		".claude/skills/s/ref/r.md":  "[up](../../../../apm_modules/_local/dep/docs/d.md)\n",
		".claude/skills/s/ref/UP.MD": "[up](../../../../apm_modules/_local/dep/docs/d.md)\n",
	} {
		if got := readDeployed(t, dir, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
}

func TestRun_LinksOnWindows_TrailingDotDirectory(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "apm_modules", "_local", "dep")
	mkFile(t, mod, "apm.yml", "name: dep\nversion: 1.0.0\n")
	mkFile(t, mod, "Docs/D.md", "# d\n")
	mkFile(t, mod, "Docs/CC.context.md", "# c\n")
	mkFile(t, mod, ".apm/prompts/p.prompt.md", "---\ndescription: p\n---\n[dot](../../docs./d.md)\n[context](../../docs./cc.context.md)\n")
	m, resolved := depManifest("_local/dep")
	if _, err := Run([]string{"copilot"}, dir, m, resolved, nil, "", false, nil); err != nil {
		t.Fatal(err)
	}
	want := "---\ndescription: p\n---\n[dot](../../apm_modules/_local/dep/docs./D.md)\n[context](../../apm_modules/_local/dep/docs./CC.context.md)\n"
	if got := readDeployed(t, dir, ".github/prompts/p.prompt.md"); got != want {
		t.Errorf("p.prompt.md = %q, want %q", got, want)
	}
}

func TestRun_LinksOnWindows_UnreadableFile(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, "apm_modules", "_local", "dep")
	mkFile(t, mod, "apm.yml", "name: dep\nversion: 1.0.0\n")
	mkFile(t, mod, "Denied.md", "# d\n")
	mkFile(t, mod, ".apm/prompts/p.prompt.md", "---\ndescription: p\n---\n[acl](../../denied.md)\n")
	denied := filepath.Join(mod, "Denied.md")
	u, err := user.Current()
	if err != nil {
		t.Skipf("cannot determine the current user: %v", err)
	}
	if out, err := exec.Command("icacls", denied, "/deny", u.Username+":(R)").CombinedOutput(); err != nil {
		t.Skipf("icacls could not deny reading %s: %v: %s", denied, err, bytes.TrimSpace(out))
	}
	t.Cleanup(func() { exec.Command("icacls", denied, "/remove:d", u.Username).Run() })
	if _, err := os.ReadFile(denied); err == nil {
		t.Skip("the deny entry does not stop this process from reading the file")
	}
	m, resolved := depManifest("_local/dep")
	if _, err := Run([]string{"copilot"}, dir, m, resolved, nil, "", false, nil); err != nil {
		t.Fatal(err)
	}
	want := "---\ndescription: p\n---\n[acl](../../apm_modules/_local/dep/Denied.md)\n"
	if got := readDeployed(t, dir, ".github/prompts/p.prompt.md"); got != want {
		t.Errorf("p.prompt.md = %q, want %q", got, want)
	}
}

func TestDiskCase_NamesFromDisk(t *testing.T) {
	base := t.TempDir()
	mkFile(t, base, "Pkg/Docs/D.md", "# d\n")
	long := strings.Repeat(`Segment0123456789\`, 16)
	mkFile(t, base, filepath.ToSlash(long)+"L.md", "")
	for _, tc := range []struct{ in, want string }{
		{strings.ToLower(long) + "l.md", `\` + long + "L.md"},
		{`pkg\docs\d.md`, `\Pkg\Docs\D.md`},
		{`PKG\..\pkg\DOCS\d.MD`, `\Pkg\Docs\D.md`},
		{`pkg\missing\X.md`, `\Pkg\missing\X.md`},
		{`pkg\do*s\d.md`, `\Pkg\do*s\d.md`},
	} {
		got := diskCase(base + `\` + tc.in)
		if !strings.HasSuffix(got, tc.want) || !strings.EqualFold(got[:len(got)-len(tc.want)], base) {
			t.Errorf("diskCase(%s) = %s, want %s%s", tc.in, got, base, tc.want)
		}
	}
}

func TestDiskCase_LongPathTrailingDotDirectory(t *testing.T) {
	base := t.TempDir()
	long := strings.Repeat(`Segment0123456789\`, 16)
	mkFile(t, base, filepath.ToSlash(long)+"Docs/L.md", "")
	if _, err := os.Stat(base + `\` + long + `docs.\L.md`); err != nil {
		t.Skipf("this process does not open a path over MAX_PATH as written: %v", err)
	}
	want := `\` + long + `docs.\L.md`
	if got := diskCase(base + `\` + strings.ToLower(long) + `docs.\l.md`); !strings.HasSuffix(got, want) {
		t.Errorf("diskCase = %s, want %s%s", got, base, want)
	}
}

func TestDiskCase_CostDoesNotGrowWithSiblings(t *testing.T) {
	base := t.TempDir()
	mkFile(t, base, "sparse/leaf.md", "")
	mkFile(t, base, "sparse/child/leaf.md", "")
	mkFile(t, base, "crowded/leaf.md", "")
	mkFile(t, base, "crowded/child/leaf.md", "")
	for i := range 3000 {
		if err := os.Mkdir(filepath.Join(base, "crowded", fmt.Sprintf("d%04d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	through := func(dir string) string {
		return base + `\` + strings.Repeat(dir+`\child\..\..\`, 300) + dir + `\leaf.md`
	}
	timed := func(p string) time.Duration {
		start := time.Now()
		diskCase(p)
		return time.Since(start)
	}
	sparse, crowded := time.Duration(1<<63-1), time.Duration(1<<63-1)
	for range 5 {
		sparse = min(sparse, timed(through("sparse")))
		crowded = min(crowded, timed(through("crowded")))
	}
	if crowded > 2*sparse {
		t.Errorf("diskCase below a directory of 3000 entries took %v, below one of 1 entry %v", crowded, sparse)
	}
}

// portable_link_relpath refuses a path on another drive.
func TestPortableLinkRelpath_OtherDrive(t *testing.T) {
	if _, ok := portableLinkRelpath(`D:\pkg\docs\d.md`, `C:\proj\.github\prompts`); ok {
		t.Error("a path on another drive was made relative")
	}
	if got, ok := portableLinkRelpath(`C:\proj\apm_modules\x\d.md`, `C:\proj\.github\prompts`); !ok || got != "../../apm_modules/x/d.md" {
		t.Errorf("same drive = %q, %v", got, ok)
	}
}
