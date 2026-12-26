package localbundle

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

var placedBundle = map[string]string{
	"agents/rev.agent.md":             "AGENT\n",
	"commands/do.md":                  "DO\n",
	"hooks.json":                      `{"version":1,"hooks":{"Stop":[{"type":"command","command":"echo end"}]}}`,
	"instructions/ts.instructions.md": "RULE\n",
	"skills/sk/SKILL.md":              "SK\n",
	"skills/sk/ref/a.md":              "REF\n",
}

const placedCopilotHook = `{
  "version": 1,
  "hooks": {
    "agentStop": [
      {
        "type": "command",
        "command": "echo end"
      }
    ]
  }
}
`

const placedCommand = "---\n{}\n---\n\nDO"

var placedFiles = map[string]map[string]string{
	"claude": {
		".claude/agents/rev.md": "AGENT\n", ".claude/commands/do.md": placedCommand,
		".claude/rules/ts.md": "RULE\n", ".claude/skills/sk/SKILL.md": "SK\n", ".claude/skills/sk/ref/a.md": "REF\n",
	},
	"copilot": {
		".github/agents/rev.agent.md": "AGENT\n", ".github/prompts/do.prompt.md": "DO\n", ".github/hooks/p-hooks.json": placedCopilotHook,
		".github/instructions/ts.instructions.md": "RULE\n", ".agents/skills/sk/SKILL.md": "SK\n", ".agents/skills/sk/ref/a.md": "REF\n",
	},
}

func keptOther(f string) string {
	return fmt.Sprintf("keeping %q: a file with other content is there; run again with --force to overwrite it", f)
}

func TestBundlePlace_UserFileOfEachKind(t *testing.T) {
	bundleDir := instructionBundle(t, placedBundle)
	for target, installed := range placedFiles {
		for f, content := range installed {
			old := "OLD\n"
			users := placeKeep
			if strings.Contains(f, "/skills/") {
				users = placeWrite
			}
			tests := []struct {
				name, there string
				opts        Options
				want        placement
			}{
				{"other content", "MINE\n", Options{}, users},
				{"CRLF of the same text", strings.ReplaceAll(content, "\n", "\r\n"), Options{}, users},
				{"other content, --force", "MINE\n", Options{Force: true}, placeWrite},
				{"other content of the project", "MINE\n", Options{Deployed: map[string]string{f: lockfile.HashBytes([]byte("MINE\n"))}}, placeKeep},
				{"other content of the project, edited", "MINE\n", Options{Deployed: map[string]string{f: lockfile.HashBytes([]byte(old))}}, placeKeep},
				{"other content of the project, no hash in the lock", "MINE\n", Options{Deployed: map[string]string{f: ""}}, placeKeep},
				{"same content", content, Options{}, placeAdopt},
				{"as the bundle left it", old, Options{Recorded: map[string]string{f: lockfile.HashBytes([]byte(old))}}, placeWrite},
				{"as the bundle left it, checked out with CRLF", "OLD\r\n", Options{Recorded: map[string]string{f: lockfile.HashBytes([]byte(old))}}, placeWrite},
				{"edited since the bundle", "EDITED\n", Options{Recorded: map[string]string{f: lockfile.HashBytes([]byte(old))}}, users},
			}
			for _, tt := range tests {
				t.Run(target+"/"+f+"/"+tt.name, func(t *testing.T) {
					project := t.TempDir()
					mustWriteFile(t, filepath.Join(project, filepath.FromSlash(f)), tt.there)
					result := integrate(t, bundleDir, project, tt.opts, target)

					want, recorded := maps.Clone(installed), maps.Clone(installed)
					var diags, kept []string
					if tt.want == placeKeep {
						want[f] = tt.there
						delete(recorded, f)
						diags, kept = []string{keptOther(f)}, []string{f}
					}
					if got := filesBelow(t, project); !maps.Equal(got, want) {
						t.Errorf("files = %q, want %q", got, want)
					}
					if got := slices.Sorted(maps.Keys(result.Hashes)); !slices.Equal(got, slices.Sorted(maps.Keys(recorded))) || !slices.Equal(result.Files, got) {
						t.Errorf("Files = %q, Hashes of %q", result.Files, got)
					}
					if !slices.Equal(result.Diags, diags) || !slices.Equal(result.Kept, kept) {
						t.Errorf("Diags = %q, Kept = %q; want %q, %q", result.Diags, result.Kept, diags, kept)
					}
				})
			}
		}
	}
}

func TestBundlePlace_SameTextOfAnEarlierInstallIsNotWrittenAgain(t *testing.T) {
	const f = ".claude/agents/rev.md"
	bundleDir := instructionBundle(t, placedBundle)
	project := t.TempDir()
	mustWriteFile(t, filepath.Join(project, filepath.FromSlash(f)), "AGENT\r\n")
	hash := lockfile.HashBytes([]byte("AGENT\n"))
	result := integrate(t, bundleDir, project, Options{Deployed: map[string]string{f: hash}}, "claude")
	if got := filesBelow(t, project)[f]; got != "AGENT\r\n" || result.Hashes[f] != hash || len(result.Kept) != 0 {
		t.Errorf("%s = %q, hash %s, Kept %q", f, got, result.Hashes[f], result.Kept)
	}
}

func TestBundlePlace_UserFileInSkillStays(t *testing.T) {
	project := t.TempDir()
	mustWriteFile(t, filepath.Join(project, ".claude", "skills", "sk", "mine.md"), "MINE\n")
	for _, force := range []bool{false, true} {
		result := integrate(t, instructionBundle(t, placedBundle), project, Options{Force: force}, "claude")
		want := maps.Clone(placedFiles["claude"])
		want[".claude/skills/sk/mine.md"] = "MINE\n"
		if got := filesBelow(t, project); !maps.Equal(got, want) || len(result.Kept) != 0 {
			t.Errorf("force %v: files %q, Kept %q", force, got, result.Kept)
		}
	}
}

func TestBundlePlace_SharedSkillDirectoryWarnsOnce(t *testing.T) {
	project := t.TempDir()
	mustWriteFile(t, filepath.Join(project, ".agents", "skills", "sk", "SKILL.md"), "MINE\n")
	result := integrate(t, instructionBundle(t, map[string]string{"skills/sk/SKILL.md": "SK\n"}), project, Options{Deployed: map[string]string{".agents/skills/sk/SKILL.md": ""}}, "copilot", "codex", "opencode")
	if want := []string{keptOther(".agents/skills/sk/SKILL.md")}; !slices.Equal(result.Diags, want) || len(result.Kept) != 1 || len(result.Files) != 0 {
		t.Errorf("Diags = %q, Kept = %q, Files = %q", result.Diags, result.Kept, result.Files)
	}
}

func TestBundlePlace_DirectoryOrFileInTheWay(t *testing.T) {
	tests := []struct{ name, there, kept, diag string }{
		{"a directory at an agent", ".claude/agents/rev.md/x", ".claude/agents/rev.md",
			`keeping ".claude/agents/rev.md": a directory is there; move it away and run again to install the bundle's file`},
		{"a directory at SKILL.md", ".claude/skills/sk/SKILL.md/x", ".claude/skills/sk/SKILL.md",
			`keeping ".claude/skills/sk/SKILL.md": a directory is there; move it away and run again to install the bundle's file`},
		{"a file at the commands directory", ".claude/commands", ".claude/commands/do.md",
			`keeping ".claude/commands": a file is there, so the bundle's files below it are not installed; move it away and run again`},
	}
	for _, tt := range tests {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force %v", tt.name, force), func(t *testing.T) {
				project := t.TempDir()
				mustWriteFile(t, filepath.Join(project, filepath.FromSlash(tt.there)), "MINE\n")
				result := integrate(t, instructionBundle(t, placedBundle), project, Options{Force: force}, "claude")
				want := maps.Clone(placedFiles["claude"])
				delete(want, tt.kept)
				want[tt.there] = "MINE\n"
				if got := filesBelow(t, project); !maps.Equal(got, want) {
					t.Errorf("files = %q, want %q", got, want)
				}
				if !slices.Equal(result.Kept, []string{tt.kept}) || !slices.Equal(result.Diags, []string{tt.diag}) || result.Hashes[tt.kept] != "" {
					t.Errorf("Kept = %q, Diags = %q, Files = %q", result.Kept, result.Diags, result.Files)
				}
			})
		}
	}
}

func TestBundlePlace_LinkedSkillDirectory(t *testing.T) {
	const skill = ".claude/skills/sk"
	for _, kind := range []string{"symlink", "junction"} {
		for _, to := range []string{".claude/shared", "outside"} {
			for _, force := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/force %v", kind, to, force), func(t *testing.T) {
					project := t.TempDir()
					mustWriteFile(t, filepath.Join(project, filepath.FromSlash(to), "SKILL.md"), "MINE\n")
					linkDir(t, kind, filepath.Join(project, filepath.FromSlash(skill)), filepath.Join(project, filepath.FromSlash(to)))
					result := integrate(t, instructionBundle(t, placedBundle), project, Options{Force: force}, "claude")
					want := maps.Clone(placedFiles["claude"])
					delete(want, skill+"/SKILL.md")
					delete(want, skill+"/ref/a.md")
					want[to+"/SKILL.md"] = "MINE\n"
					if got := filesBelow(t, project); !maps.Equal(got, want) {
						t.Errorf("files = %q, want %q", got, want)
					}
					if diag := `keeping "` + skill + `": it is a symlink, so the bundle's skill is not written there`; !slices.Equal(result.Diags, []string{diag}) || len(result.Kept) != 2 {
						t.Errorf("Diags = %q, Kept = %q", result.Diags, result.Kept)
					}
				})
			}
		}
	}
}

func TestBundlePlace_LinkInsideSkillDirectory(t *testing.T) {
	for _, kind := range []string{"symlink", "junction"} {
		t.Run(kind, func(t *testing.T) {
			project := t.TempDir()
			linkDir(t, kind, filepath.Join(project, ".claude", "skills", "sk", "ref"), filepath.Join(project, ".claude", "shared"))
			result := integrate(t, instructionBundle(t, placedBundle), project, Options{Force: true}, "claude")
			want := maps.Clone(placedFiles["claude"])
			delete(want, ".claude/skills/sk/ref/a.md")
			if got := filesBelow(t, project); !maps.Equal(got, want) || !slices.Equal(result.Kept, []string{".claude/skills/sk/ref/a.md"}) {
				t.Errorf("files = %q, Kept = %q, Diags = %q", got, result.Kept, result.Diags)
			}
		})
	}
}

func TestBundlePlace_LinkBelowTheCommandsDirectory(t *testing.T) {
	bundle := map[string]string{"commands/sub/do.md": "DO\n"}
	for _, tt := range []struct{ to, written string }{{".claude/shared", ".claude/shared/do.md"}, {"outside", ""}} {
		t.Run(tt.to, func(t *testing.T) {
			project := t.TempDir()
			linkDir(t, "symlink", filepath.Join(project, ".claude", "commands", "sub"), filepath.Join(project, filepath.FromSlash(tt.to)))
			result := integrate(t, instructionBundle(t, bundle), project, Options{}, "claude")
			want := map[string]string{}
			if tt.written != "" {
				want[tt.written] = placedCommand
			}
			if got := filesBelow(t, project); !maps.Equal(got, want) || (len(result.Kept) == 0) != (tt.written != "") {
				t.Errorf("files = %q, want %q; Kept = %q, Diags = %q", got, want, result.Kept, result.Diags)
			}
		})
	}
}

func TestBundlePlace_LinkToTheSameContentIsKept(t *testing.T) {
	const f = ".claude/commands/do.md"
	project := t.TempDir()
	mustWriteFile(t, filepath.Join(project, ".claude", "commands", "mine.md"), placedCommand)
	if err := os.Symlink("mine.md", filepath.Join(project, filepath.FromSlash(f))); err != nil {
		t.Skipf("symlink: %v", err)
	}
	result := integrate(t, instructionBundle(t, placedBundle), project, Options{}, "claude")
	if !slices.Equal(result.Kept, []string{f}) || !slices.Equal(result.Diags, []string{keptOther(f)}) || result.Hashes[f] != "" {
		t.Errorf("Kept = %q, Diags = %q, hash %q", result.Kept, result.Diags, result.Hashes[f])
	}
}

func TestBundlePlace_LinkedFileOfEachKind(t *testing.T) {
	for _, f := range []string{".claude/agents/rev.md", ".claude/commands/do.md", ".claude/skills/sk/SKILL.md"} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force %v", f, force), func(t *testing.T) {
				project := t.TempDir()
				mustWriteFile(t, filepath.Join(project, "outside.md"), "MINE\n")
				link := filepath.Join(project, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(project, "outside.md"), link); err != nil {
					t.Skipf("symlink: %v", err)
				}
				result := integrate(t, instructionBundle(t, placedBundle), project, Options{Force: force}, "claude")
				if got := filesBelow(t, project)["outside.md"]; got != "MINE\n" {
					t.Errorf("outside.md = %q", got)
				}
				if result.Hashes[f] != "" {
					t.Errorf("%s is recorded", f)
				}
				if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Errorf("the link is gone: %v, %v", info, err)
				}
			})
		}
	}
}

func TestBundlePlace_LinkedSkillFile(t *testing.T) {
	const f, unsafe = ".claude/skills/sk/SKILL.md", "skipped unsafe"
	tests := []struct {
		name, file      string
		chain           []string
		deployed, force bool
		diag            string
	}{
		{name: "in the skill", file: ".claude/skills/sk/mine.md"},
		{name: "in the skill, of the project", file: ".claude/skills/sk/mine.md", deployed: true, diag: keptOther(f)},
		{name: "in the skill, of the project, --force", file: ".claude/skills/sk/mine.md", deployed: true, force: true},
		{name: "in another skill", file: ".claude/skills/other/mine.md"},
		{name: "in the target root", file: ".claude/shared/mine.md"},
		{name: "in the target root, of the project", file: ".claude/shared/mine.md", deployed: true, diag: keptOther(f)},
		{name: "dangling in the target root", file: ".claude/shared/mine.md", chain: []string{".claude/shared/none.md"}},
		{name: "two links in the target root", file: ".claude/shared/mine.md", chain: []string{".claude/shared/link", ".claude/shared/mine.md"}},
		{name: "a directory in the target root", file: ".claude/shared/mine.md", chain: []string{".claude/shared"}},
		{name: "a directory, of the project", file: ".claude/shared/mine.md", chain: []string{".claude/shared"}, deployed: true, force: true, diag: "a directory is there"},
		{name: "out of the target root", file: "other/mine.md", diag: unsafe},
		{name: "out of the target root, --force", file: "other/mine.md", force: true, diag: unsafe},
		{name: "dangling out of the target root", file: "other/mine.md", chain: []string{"other/none.md"}, diag: unsafe},
		{name: "the second link leads out", file: "other/mine.md", chain: []string{".claude/link", "other/mine.md"}, diag: unsafe},
		{name: "a directory out of the target root", file: "other/mine.md", chain: []string{"other"}, diag: unsafe},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := t.TempDir()
			at := func(rel string) string { return filepath.Join(project, filepath.FromSlash(rel)) }
			mustWriteFile(t, at(tt.file), "MINE\n")
			mustWriteFile(t, at(".claude/skills/sk/ref/b.md"), "B\n")
			links := append([]string{f}, tt.chain...)
			if tt.chain == nil {
				links = append(links, tt.file)
			}
			for i := len(links) - 1; i > 0; i-- {
				if err := os.Symlink(at(links[i]), at(links[i-1])); err != nil {
					t.Skipf("symlink: %v", err)
				}
			}
			opts := Options{Force: tt.force}
			if tt.deployed {
				opts.Deployed = map[string]string{f: ""}
			}
			result := integrate(t, instructionBundle(t, placedBundle), project, opts, "claude")
			want := maps.Clone(placedFiles["claude"])
			want[tt.file], want[".claude/skills/sk/ref/b.md"] = "MINE\n", "B\n"
			var kept []string
			if tt.diag != "" {
				delete(want, f)
				kept = []string{f}
			}
			if got := filesBelow(t, project); !maps.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
			if !slices.Equal(result.Kept, kept) || (result.Hashes[f] != "") != (kept == nil) {
				t.Errorf("Kept = %q, hash %q", result.Kept, result.Hashes[f])
			}
			if len(result.Diags) != len(kept) || !strings.Contains(strings.Join(result.Diags, "\n"), tt.diag) {
				t.Errorf("Diags = %q, want %q", result.Diags, tt.diag)
			}
		})
	}
}

func TestBundlePlace_FilesThatOnlyLookLikeASkill(t *testing.T) {
	tests := []struct{ name, bundle, rel, target, record string }{
		{"a file in skills itself", "p", "skills/README.md", "claude", ".claude/skills/README.md"},
		{"a skills directory below commands", "p", "commands/skills/a/b.md", "claude", ".claude/commands/skills/a/b.md"},
		{"a bundle named skills", "skills", "instructions/all.instructions.md", "codex", "apm_modules/skills/.apm/instructions/all.instructions.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := instructionBundle(t, map[string]string{tt.rel: "BUNDLE\n", "plugin.json": `{"name": "` + tt.bundle + `", "version": "1.0.0"}`})
			project := t.TempDir()
			mustWriteFile(t, filepath.Join(project, filepath.FromSlash(tt.record)), "MINE\n")
			result := integrate(t, dir, project, Options{}, tt.target)
			if got := filesBelow(t, project); !maps.Equal(got, map[string]string{tt.record: "MINE\n"}) || !slices.Equal(result.Diags, []string{keptOther(tt.record)}) {
				t.Errorf("files = %q, Diags = %q", got, result.Diags)
			}
		})
	}
}

func TestBundlePlace_SkillsDirectoryInUpperCase(t *testing.T) {
	const f = ".claude/skills/sk/ref/a.md"
	for _, there := range []string{"a file", "a linked skill", "a linked skill where the bundle has a file", "a linked directory"} {
		t.Run(there, func(t *testing.T) {
			project := t.TempDir()
			mustWriteFile(t, filepath.Join(project, ".claude", "skills", "keep.md"), "KEEP\n")
			if _, err := os.Stat(filepath.Join(project, ".claude", "SKILLS")); err != nil {
				t.Skip("the file system tells SKILLS and skills apart")
			}
			want := map[string]string{".claude/skills/keep.md": "KEEP\n"}
			upper := map[string]string{"SKILLS/sk/ref/a.md": "REF\n"}
			var diags []string
			switch there {
			case "a file":
				mustWriteFile(t, filepath.Join(project, filepath.FromSlash(f)), "MINE\n")
				want[f] = "REF\n"
			case "a linked skill where the bundle has a file":
				upper = map[string]string{"SKILLS/sk": "REF\n"}
				fallthrough
			case "a linked skill":
				linkDir(t, "junction", filepath.Join(project, ".claude", "skills", "sk"), filepath.Join(project, ".claude", "shared"))
				diags = []string{`keeping ".claude/skills/sk": it is a symlink, so the bundle's skill is not written there`}
			case "a linked directory":
				linkDir(t, "junction", filepath.Join(project, ".claude", "skills", "sk", "ref"), filepath.Join(project, ".claude", "shared"))
			}
			result := integrate(t, instructionBundle(t, upper), project, Options{}, "claude")
			if got := filesBelow(t, project); !maps.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
			if (len(result.Kept) == 0) != (there == "a file") || diags != nil && !slices.Equal(result.Diags, diags) {
				t.Errorf("Kept = %q, Diags = %q", result.Kept, result.Diags)
			}
		})
	}
}
