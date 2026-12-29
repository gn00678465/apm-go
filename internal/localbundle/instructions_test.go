package localbundle

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	tsSource  = "---\napplyTo: \"src/**/*.ts,web/**\"\ndescription: ts\n---\n\n# TS\nTS-RULE\n"
	allSource = "ALL-RULE\n"
	badSource = "---\napplyTo: **/*.go\n---\nBAD\n"
)

func instructionBundle(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "p-1.0.0")
	mustWriteFile(t, filepath.Join(dir, "plugin.json"), `{"name": "p", "version": "1.0.0"}`)
	for rel, content := range files {
		mustWriteFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
	}
	return dir
}

func filesBelow(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		got[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func integrate(t *testing.T, bundleDir, project string, opts Options, targets ...string) *IntegrateResult {
	t.Helper()
	result, err := IntegrateLocalBundle(bundleDir, nil, targets, project, opts)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestBundleInstructions_PlacePerTarget(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{
		"instructions/ts.instructions.md":    tsSource,
		"instructions/all.instructions.md":   allSource,
		"instructions/crlf.instructions.md":  "CR\r\nLF\r\n",
		"instructions/sub/n.instructions.md": "NESTED\n",
		"instructions/plain.md":              "PLAIN\n",
		"instructions/a.txt":                 "A\n",
	})
	claudeTS := "---\npaths:\n  - \"src/**/*.ts\"\n  - \"web/**\"\n---\n\n# TS\nTS-RULE\n"
	staged := map[string]string{
		"apm_modules/p/.apm/instructions/ts.instructions.md":    tsSource,
		"apm_modules/p/.apm/instructions/all.instructions.md":   allSource,
		"apm_modules/p/.apm/instructions/crlf.instructions.md":  "CR\nLF\n",
		"apm_modules/p/.apm/instructions/sub/n.instructions.md": "NESTED\n",
		"apm_modules/p/.apm/instructions/plain.md":              "PLAIN\n",
		"apm_modules/p/.apm/instructions/a.txt":                 "A\n",
	}
	tests := map[string]struct {
		files, staged map[string]string
	}{
		"claude": {files: map[string]string{
			".claude/rules/ts.md": claudeTS, ".claude/rules/all.md": allSource, ".claude/rules/crlf.md": "CR\nLF\n",
			".claude/rules/sub/n.md": "NESTED\n", ".claude/rules/plain.md": "PLAIN\n", ".claude/rules/a.txt.md": "A\n",
		}},
		"antigravity": {files: map[string]string{
			".agents/rules/ts.md":  "---\ntrigger: glob\nglobs:\n  - \"src/**/*.ts\"\n  - \"web/**\"\n---\n\n# TS\nTS-RULE\n",
			".agents/rules/all.md": allSource, ".agents/rules/crlf.md": "CR\nLF\n",
			".agents/rules/sub/n.md": "NESTED\n", ".agents/rules/plain.md": "PLAIN\n", ".agents/rules/a.txt.md": "A\n",
		}},
		"copilot": {files: map[string]string{
			".github/instructions/ts.instructions.md": tsSource, ".github/instructions/all.instructions.md": allSource,
			".github/instructions/crlf.instructions.md": "CR\nLF\n", ".github/instructions/sub/n.instructions.md": "NESTED\n",
			".github/instructions/plain.instructions.md": "PLAIN\n", ".github/instructions/a.txt.instructions.md": "A\n",
		}},
		"codex":        {staged: staged},
		"opencode":     {staged: staged},
		"agent-skills": {},
	}
	for target, tt := range tests {
		t.Run(target, func(t *testing.T) {
			project := t.TempDir()
			result := integrate(t, bundleDir, project, Options{}, target)

			want := maps.Clone(tt.files)
			if want == nil {
				want = map[string]string{}
			}
			maps.Copy(want, tt.staged)
			if got := filesBelow(t, project); !maps.Equal(got, want) {
				t.Errorf("files = %q\nwant    %q", got, want)
			}
			if want := slices.Sorted(maps.Keys(tt.files)); !slices.Equal(result.Files, want) {
				t.Errorf("Files = %v, want %v", result.Files, want)
			}
			if want := slices.Sorted(maps.Keys(tt.staged)); !slices.Equal(result.Staged, want) {
				t.Errorf("Staged = %v, want %v", result.Staged, want)
			}
			if got, want := slices.Sorted(maps.Keys(result.StagedHashes)), result.Staged; !slices.Equal(got, want) {
				t.Errorf("StagedHashes of %v, want %v", got, want)
			}
		})
	}
}

func TestBundleInstructions_BrokenFrontmatterSkipsThatFile(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{
		"instructions/bad.instructions.md": badSource, "instructions/all.instructions.md": allSource,
	})
	project := t.TempDir()
	result := integrate(t, bundleDir, project, Options{}, "claude")
	if got, want := filesBelow(t, project), map[string]string{".claude/rules/all.md": allSource}; !maps.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	if len(result.Diags) != 1 || !strings.HasPrefix(result.Diags[0], `skipped bundle file instructions/bad.instructions.md for target "claude": frontmatter: `) {
		t.Errorf("Diags = %q", result.Diags)
	}
}

func TestBundleInstructions_TwoFilesOfOneName(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{
		"instructions/x.instructions.md": "FIRST\n", "instructions/x.md": "SECOND\n",
	})
	project := t.TempDir()
	result := integrate(t, bundleDir, project, Options{}, "claude")
	if got, want := filesBelow(t, project), map[string]string{".claude/rules/x.md": "FIRST\n"}; !maps.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
	want := []string{`skipped bundle file instructions/x.md for target "claude": another file of the bundle is already at .claude/rules/x.md`}
	if !slices.Equal(result.Diags, want) {
		t.Errorf("Diags = %q, want %q", result.Diags, want)
	}
}

func TestBundleInstructions_FileAlreadyThere(t *testing.T) {
	const (
		rule     = ".claude/rules/all.md"
		oldHash  = "sha256:144b85c70a192b8c9e428e83cf57eae38bb98495b59a7c6e2108fd0f18b908a1"
		kept     = false
		replaced = true
	)
	tests := []struct {
		name, target, record, there string
		opts                        Options
		want                        bool
	}{
		{"other content", "claude", rule, "MINE\n", Options{}, kept},
		{"other content, copilot", "copilot", ".github/instructions/all.instructions.md", "MINE\n", Options{}, kept},
		{"other content, staged", "codex", "apm_modules/p/.apm/instructions/all.instructions.md", "MINE\n", Options{}, kept},
		{"other content, --force", "claude", rule, "MINE\n", Options{Force: true}, replaced},
		{"same content", "claude", rule, allSource, Options{}, replaced},
		{"as an earlier install left it", "claude", rule, "OLD\n", Options{Recorded: map[string]string{rule: oldHash}}, replaced},
		{"edited since an earlier install", "claude", rule, "EDITED\n", Options{Recorded: map[string]string{rule: oldHash}}, kept},
	}
	bundleDir := instructionBundle(t, map[string]string{"instructions/all.instructions.md": allSource})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := t.TempDir()
			mustWriteFile(t, filepath.Join(project, filepath.FromSlash(tt.record)), tt.there)

			result := integrate(t, bundleDir, project, tt.opts, tt.target)

			content, diags, recorded := tt.there, []string{`keeping "` + tt.record + `": a file with other content is there; run again with --force to overwrite it`}, []string(nil)
			if tt.want == replaced {
				content, diags, recorded = allSource, nil, []string{tt.record}
			}
			if got := filesBelow(t, project)[tt.record]; got != content {
				t.Errorf("%s = %q, want %q", tt.record, got, content)
			}
			if !slices.Equal(result.Diags, diags) {
				t.Errorf("Diags = %q, want %q", result.Diags, diags)
			}
			if got := slices.Concat(result.Files, result.Staged); !slices.Equal(got, recorded) {
				t.Errorf("recorded %q, want %q", got, recorded)
			}
		})
	}
}

func linkDir(t *testing.T, kind, link, target string) {
	t.Helper()
	for _, dir := range []string{filepath.Dir(link), target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if kind == "junction" {
		if runtime.GOOS != "windows" {
			t.Skip("NTFS junctions are windows-specific")
		}
		createJunction(t, link, target)
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
}

func TestBundleInstructions_LinkedDirectory(t *testing.T) {
	tests := []struct{ name, target, link, to, written string }{
		{"rules inside .claude", "claude", ".claude/rules", ".claude/shared", ".claude/shared/all.md"},
		{"rules outside .claude", "claude", ".claude/rules", "outside", ""},
		{"rules in another target root", "claude", ".claude/rules", ".github", ""},
		{"staging directory outside apm_modules", "codex", "apm_modules/p", "outside", ""},
	}
	bundleDir := instructionBundle(t, map[string]string{"instructions/all.instructions.md": allSource})
	for _, kind := range []string{"symlink", "junction"} {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				project := t.TempDir()
				linkDir(t, kind, filepath.Join(project, filepath.FromSlash(tt.link)), filepath.Join(project, filepath.FromSlash(tt.to)))

				result := integrate(t, bundleDir, project, Options{Force: true}, tt.target)

				want := map[string]string{}
				recorded := 0
				if tt.written != "" {
					want[tt.written], recorded = allSource, 1
				}
				if got := filesBelow(t, project); !maps.Equal(got, want) {
					t.Errorf("files = %q, want %q", got, want)
				}
				if got := len(result.Files) + len(result.Staged); got != recorded {
					t.Errorf("recorded %v and %v, want %d file(s)", result.Files, result.Staged, recorded)
				}
			})
		}
	}
}

func TestBundleInstructions_LinkedFile(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{"instructions/all.instructions.md": allSource})
	for _, force := range []bool{false, true} {
		project := t.TempDir()
		mustWriteFile(t, filepath.Join(project, ".claude", "rules", "mine.md"), "MINE\n")
		if err := os.Symlink("mine.md", filepath.Join(project, ".claude", "rules", "all.md")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		result := integrate(t, bundleDir, project, Options{Force: force}, "claude")
		want := map[string]string{".claude/rules/mine.md": "MINE\n"}
		if force {
			want[".claude/rules/all.md"] = allSource
		}
		if got := filesBelow(t, project); !maps.Equal(got, want) {
			t.Errorf("force %v: files = %q, want %q", force, got, want)
		}
		if got := len(result.Files) == 1; got != force {
			t.Errorf("force %v: Files = %v", force, result.Files)
		}
	}
}

func TestBundleInstructions_StagingDirectoryName(t *testing.T) {
	tests := []struct{ manifest, want string }{
		{`{"name": "p"}`, "p"},
		{`{"name": "p", "id": "other.id"}`, "other.id"},
		{`{}`, "p-1.0.0"},
		{`{"name": "  "}`, "p-1.0.0"},
		{`{"name": 5}`, "p-1.0.0"},
		{`["p"]`, "p-1.0.0"},
		{`{"name": "p"`, "p-1.0.0"},
		{`{"name": "../x"}`, ""},
		{`{"name": "a/b"}`, ""},
		{`{"name": ".."}`, ""},
		{`{"name": ".apm"}`, ""},
	}
	for _, tt := range tests {
		bundleDir := instructionBundle(t, map[string]string{"plugin.json": tt.manifest, "instructions/all.instructions.md": allSource})
		project := t.TempDir()
		result := integrate(t, bundleDir, project, Options{}, "codex")
		want := map[string]string{}
		if tt.want != "" {
			want["apm_modules/"+tt.want+"/.apm/instructions/all.instructions.md"] = allSource
		}
		if got := filesBelow(t, project); !maps.Equal(got, want) {
			t.Errorf("%s: files = %q, want %q", tt.manifest, got, want)
		}
		if (len(result.Diags) == 1) != (tt.want == "") {
			t.Errorf("%s: Diags = %q", tt.manifest, result.Diags)
		}
	}
}

func TestRetiredInstructionFiles(t *testing.T) {
	bundleDir := instructionBundle(t, map[string]string{
		"instructions/a.instructions.md":    allSource,
		"instructions/sub/b.md":             "SUB\n",
		"instructions/kept.instructions.md": allSource,
	})
	recorded := []string{
		".agents/instructions/a.instructions.md",
		".agents/instructions/other.instructions.md",
		".claude/agents/x.md",
		".claude/instructions/a.instructions.md",
		".claude/instructions/kept.instructions.md",
		".claude/instructions/other.instructions.md",
		".claude/instructions/sub/b.md",
		".claude/instructions-mine/c.md",
		".github/instructions/a.instructions.md",
	}
	res := &IntegrateResult{
		Hashes: map[string]string{
			".claude/rules/a.md":     "sha256:1",
			".claude/rules/sub/b.md": "sha256:2",
			".agents/rules/a.md":     "sha256:3",
		},
		installedSources: map[installedSource]bool{
			{target: "claude", rel: "instructions/a.instructions.md"}:      true,
			{target: "claude", rel: "instructions/sub/b.md"}:               true,
			{target: "antigravity", rel: "instructions/a.instructions.md"}: true,
		},
	}
	tests := []struct {
		targets, wantRetired, wantOther []string
	}{
		{
			[]string{"claude"},
			[]string{".claude/instructions/a.instructions.md", ".claude/instructions/sub/b.md"},
			[]string{".claude/instructions/other.instructions.md"},
		},
		{
			[]string{"antigravity"},
			[]string{".agents/instructions/a.instructions.md"},
			[]string{".agents/instructions/other.instructions.md"},
		},
		{
			[]string{"claude", "antigravity"},
			[]string{".agents/instructions/a.instructions.md", ".claude/instructions/a.instructions.md", ".claude/instructions/sub/b.md"},
			[]string{".agents/instructions/other.instructions.md", ".claude/instructions/other.instructions.md"},
		},
		{[]string{"copilot", "codex", "opencode", "agent-skills"}, nil, nil},
	}
	for _, tt := range tests {
		gotRetired, gotOther := res.RetiredInstructionFiles(bundleDir, nil, tt.targets, recorded)
		if !slices.Equal(gotRetired, tt.wantRetired) {
			t.Errorf("%v retired: %v, want %v", tt.targets, gotRetired, tt.wantRetired)
		}
		if !slices.Equal(gotOther, tt.wantOther) {
			t.Errorf("%v other: %v, want %v", tt.targets, gotOther, tt.wantOther)
		}
	}
}

func TestRetiredInstructionFiles_CollidingSources(t *testing.T) {
	tests := []struct {
		name        string
		target      string
		root        string
		files       map[string]string
		wantRetired []string
		wantOther   []string
	}{
		{
			name:   "claude broken instructions.md skipped while md written",
			target: "claude",
			root:   ".claude",
			files: map[string]string{
				"instructions/a.instructions.md": badSource,
				"instructions/a.md":              "PLAIN\n",
			},
			wantRetired: []string{".claude/instructions/a.md"},
		},
		{
			name:   "antigravity broken instructions.md skipped while md written",
			target: "antigravity",
			root:   ".agents",
			files: map[string]string{
				"instructions/a.instructions.md": badSource,
				"instructions/a.md":              "PLAIN\n",
			},
			wantRetired: []string{".agents/instructions/a.md"},
		},
		{
			name:   "claude valid instructions.md written while conflicting md skipped",
			target: "claude",
			root:   ".claude",
			files: map[string]string{
				"instructions/a.instructions.md": "FIRST\n",
				"instructions/a.md":              "SECOND\n",
			},
			wantRetired: []string{".claude/instructions/a.instructions.md"},
		},
		{
			name:   "antigravity valid instructions.md written while conflicting md skipped",
			target: "antigravity",
			root:   ".agents",
			files: map[string]string{
				"instructions/a.instructions.md": "FIRST\n",
				"instructions/a.md":              "SECOND\n",
			},
			wantRetired: []string{".agents/instructions/a.instructions.md"},
		},
		{
			name:   "claude identical colliding sources both retired",
			target: "claude",
			root:   ".claude",
			files: map[string]string{
				"instructions/a.instructions.md": "SAME\n",
				"instructions/a.md":              "SAME\n",
			},
			wantRetired: []string{".claude/instructions/a.instructions.md", ".claude/instructions/a.md"},
		},
		{
			name:   "antigravity identical colliding sources both retired",
			target: "antigravity",
			root:   ".agents",
			files: map[string]string{
				"instructions/a.instructions.md": "SAME\n",
				"instructions/a.md":              "SAME\n",
			},
			wantRetired: []string{".agents/instructions/a.instructions.md", ".agents/instructions/a.md"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bundleDir := instructionBundle(t, tt.files)
			project := t.TempDir()
			res := integrate(t, bundleDir, project, Options{}, tt.target)
			recorded := []string{
				tt.root + "/instructions/a.instructions.md",
				tt.root + "/instructions/a.md",
			}
			gotRetired, gotOther := res.RetiredInstructionFiles(bundleDir, nil, []string{tt.target}, recorded)
			if !slices.Equal(gotRetired, tt.wantRetired) {
				t.Errorf("retired = %v, want %v (diags=%v)", gotRetired, tt.wantRetired, res.Diags)
			}
			if !slices.Equal(gotOther, tt.wantOther) {
				t.Errorf("other = %v, want %v", gotOther, tt.wantOther)
			}
		})
	}
}
