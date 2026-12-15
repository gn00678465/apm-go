package deploy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	agyNoFM   = " has no frontmatter; Antigravity CLI will not load this agent. Fix: start the file with frontmatter that sets 'name' and 'description'."
	agyNoName = " has no name in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'name' to the frontmatter."
	agyNoDesc = " has no description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'description' to the frontmatter."
	agyNoBoth = " has no name or description in its frontmatter; Antigravity CLI will not load this agent. Fix: add 'name' and 'description' to the frontmatter."
)

func TestAntigravityAgentNotes(t *testing.T) {
	for _, tc := range []struct {
		pkg, file, content string
		want               string
	}{
		{"_local", "full.agent.md", "---\nname: full\ndescription: d\n---\nbody\n", ""},
		{"_local", "noname.agent.md", "---\ndescription: d\n---\nbody\n", "Antigravity agent '_local/noname.agent.md'" + agyNoName},
		{"_local", "nodesc.agent.md", "---\nname: nodesc\n---\nbody\n", "Antigravity agent '_local/nodesc.agent.md'" + agyNoDesc},
		{"_local", "nofm.agent.md", "just body\n", "Antigravity agent '_local/nofm.agent.md'" + agyNoFM},
		{"depname", "full.agent.md", "---\nname: full\ndescription: d\n---\nbody\n", ""},
		{"depname", "noname.agent.md", "---\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/noname.agent.md'" + agyNoName},
		{"depname", "nodesc.agent.md", "---\nname: nodesc\n---\nbody\n", "Antigravity agent 'depname/nodesc.agent.md'" + agyNoDesc},
		{"depname", "nofm.agent.md", "just body\n", "Antigravity agent 'depname/nofm.agent.md'" + agyNoFM},
		{"depname", "onlyother.md", "---\nfoo: bar\n---\nbody\n", "Antigravity agent 'depname/onlyother.md'" + agyNoBoth},
		{"depname", "comment.md", "---\n# c\n---\nbody\n", "Antigravity agent 'depname/comment.md'" + agyNoBoth},
		{"depname", "emptyname.md", "---\nname: \"\"\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/emptyname.md'" + agyNoName},
		{"depname", "nullname.md", "---\nname:\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/nullname.md'" + agyNoName},
		{"depname", "tilde.md", "---\nname: ~\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/tilde.md'" + agyNoName},
		{"depname", "emptydesc.md", "---\nname: x\ndescription: ''\n---\nbody\n", "Antigravity agent 'depname/emptydesc.md'" + agyNoDesc},
		{"depname", "casekeys.md", "---\nName: x\nDescription: d\n---\nbody\n", "Antigravity agent 'depname/casekeys.md'" + agyNoBoth},
		{"depname", "emptyfm.md", "---\n---\nbody\n", "Antigravity agent 'depname/emptyfm.md'" + agyNoFM},
		{"depname", "blankfm.md", "---\n  \n---\nbody\n", "Antigravity agent 'depname/blankfm.md'" + agyNoFM},
		{"depname", "noclose.md", "---\nname: x\ndescription: d\nbody\n", "Antigravity agent 'depname/noclose.md'" + agyNoFM},
		{"depname", "leadtext.md", "hello\n---\nname: x\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/leadtext.md'" + agyNoFM},
		{"depname", "close4.md", "---\nname: x\ndescription: d\n----\nbody\n", "Antigravity agent 'depname/close4.md'" + agyNoFM},
		{"depname", "dots.md", "---\nname: x\ndescription: d\n...\nbody\n", "Antigravity agent 'depname/dots.md'" + agyNoFM},
		{"depname", "opentrail.md", "---x\nname: x\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/opentrail.md'" + agyNoFM},
		{"depname", "rulethenfm.md", "----\n---\nname: x\ndescription: d\n---\nbody\n", ""},
		{"depname", "rulefieldsfm.md", "----\nx: 1\n---\nname: x\ndescription: d\n---\n", ""},
		{"depname", "trailthenfm.md", "---x\nname: a\n---\nname: x\ndescription: d\n---\n", ""},
		{"depname", "titlethenfm.md", "--- x\n---\nname: x\ndescription: d\n---\n", ""},
		{"depname", "texthenfm.md", "---- title\nsome text\n---\nname: x\ndescription: d\n---\nbody\n", ""},
		{"depname", "longrule.md", "-----------\n# Title\n\n---\nname: x\ndescription: d\n---\n", ""},
		{"depname", "bomrule.md", "\ufeff  ----\n\t---\nname: x\ndescription: d\n  ---  \n", ""},
		{"depname", "rulenodesc.md", "----\n---\nname: x\n---\n", "Antigravity agent 'depname/rulenodesc.md'" + agyNoDesc},
		{"depname", "rulecomment.md", "----\n---\n# c\n---\nname: x\ndescription: d\n---\n", "Antigravity agent 'depname/rulecomment.md'" + agyNoBoth},
		{"depname", "ruleempty.md", "----\n---\n---\nname: x\ndescription: d\n---\n", "Antigravity agent 'depname/ruleempty.md'" + agyNoFM},
		{"depname", "ruleoneclose.md", "----\nname: x\ndescription: d\n---\nbody\n", "Antigravity agent 'depname/ruleoneclose.md'" + agyNoFM},
		{"depname", "rulescalar.md", "----\nname: x\n---\nbody\n---\n", ""},
		{"depname", "crlf.md", "---\r\nname: x\r\ndescription: d\r\n---\r\nbody\r\n", ""},
		{"depname", "crlfnoname.md", "---\r\ndescription: d\r\n---\r\nbody\r\n", "Antigravity agent 'depname/crlfnoname.md'" + agyNoName},
		{"depname", "bom.md", "\ufeff---\nname: x\ndescription: d\n---\nbody\n", ""},
		{"depname", "lead.md", "\n \t---  \nname: x\ndescription: d\n  ---\t\nbody\n", ""},
		{"depname", "eofclose.md", "---\nname: x\ndescription: d\n---", ""},
		{"depname", "intname.md", "---\nname: 123\ndescription: 5\n---\nbody\n", ""},
		{"depname", "boolname.md", "---\nname: yes\ndescription: d\n---\nbody\n", ""},
		{"depname", "spacename.md", "---\nname: \"   \"\ndescription: \"  \"\n---\nbody\n", ""},
		{"depname", "badyaml.md", "---\nname: x\ndescription: [unclosed\n---\nbody\n", ""},
		{"depname", "listdesc.md", "---\nname: x\ndescription: [a, b]\n---\nbody\n", ""},
		{"depname", "listfm.md", "---\n- a\n---\nbody\n", ""},
		{"depname", "anchor.md", "---\nname: &a x\ndescription: *a\n---\nbody\n", ""},
		{"depname", "keepblank.md", "---\nname: x\ndescription: |+\n  \n---\nbody\n", "Antigravity agent 'depname/keepblank.md'" + agyNoDesc},
		{"depname", "keepname.md", "---\ndescription: d\nname: |+\n  \n---\nbody\n", "Antigravity agent 'depname/keepname.md'" + agyNoName},
		{"depname", "foldblank.md", "---\nname: x\ndescription: >+\n   \n---\nbody\n", "Antigravity agent 'depname/foldblank.md'" + agyNoDesc},
		{"depname", "indentblank.md", "---\nname: x\ndescription: |2+\n  \n---\nbody\n", "Antigravity agent 'depname/indentblank.md'" + agyNoDesc},
		{"depname", "commentblank.md", "---\nname: x\ndescription: |+ # c\n  \n---\nbody\n", "Antigravity agent 'depname/commentblank.md'" + agyNoDesc},
		{"depname", "oneblank.md", "---\nname: x\ndescription: |+\n \n---\nbody\n", "Antigravity agent 'depname/oneblank.md'" + agyNoDesc},
		{"depname", "clipblank.md", "---\nname: x\ndescription: |\n  \n---\nbody\n", "Antigravity agent 'depname/clipblank.md'" + agyNoDesc},
		{"depname", "keeptext.md", "---\nname: x\ndescription: |+\n  hi\n---\nbody\n", ""},
		{"depname", "keepover.md", "---\nname: x\ndescription: |2+\n    \n---\nbody\n", ""},
		{"depname", "keepone.md", "---\nname: x\ndescription: |1+\n  \n---\nbody\n", ""},
		{"depname", "keepnotlast.md", "---\nname: x\ndescription: |+\n  \nfoo: 1\n---\nbody\n", ""},
		{"depname", "keepbreak.md", "---\nname: x\ndescription: |+\n\n  \n---\nbody\n", ""},
		{"depname", "keeptwo.md", "---\nname: x\ndescription: |+\n  \n  \n---\nbody\n", ""},
		{"depname", "keepcrlf.md", "---\r\nname: x\r\ndescription: |+\r\n  \r\n---\r\nbody\r\n", ""},
		{"depname", "keepcomment.md", "---\nname: x\ndescription: |+\n  \n# note\n  \n---\nbody\n", ""},
		{"depname", "keepcommentend.md", "---\nname: x\ndescription: |+\n  \n# note\n---\nbody\n", ""},
		{"depname", "foldcomment.md", "---\nname: x\ndescription: >+\n\n# note\n  \n---\nbody\n", ""},
		{"depname", "namecomment.md", "---\ndescription: d\nname: |+\n  \n# note\n  \n---\nbody\n", ""},
		{"depname", "namefoldcomment.md", "---\ndescription: d\nname: >+\n   \n # x\n \n---\nbody\n", ""},
		{"depname", "keepblanktail.md", "---\nname: x\ndescription: |+\n  \n  \n---\nbody\n", ""},
		{"depname", "keepcommentnone.md", "---\nname: x\n# note\ndescription: |+\n  \n---\nbody\n", "Antigravity agent 'depname/keepcommentnone.md'" + agyNoDesc},
		{"depname", "nullroot.md", "---\nnull\n---\nbody\n", "Antigravity agent 'depname/nullroot.md'" + agyNoBoth},
		{"depname", "tilderoot.md", "---\n~\n---\nbody\n", "Antigravity agent 'depname/tilderoot.md'" + agyNoBoth},
		{"depname", "dupname.md", "---\nname: a\nname: b\n---\nbody\n", ""},
		{"depname", "dupsame.md", "---\nname: a\nname: a\ndescription: d\n---\nbody\n", ""},
		{"depname", "dupother.md", "---\nname: x\nfoo: 1\nfoo: 2\n---\nbody\n", ""},
		{"depname", "dupnested.md", "---\nname: x\nfoo:\n  k: 1\n  k: 2\n---\nbody\n", "Antigravity agent 'depname/dupnested.md'" + agyNoDesc},
		{"depname", "dupcase.md", "---\nname: x\nName: x\n---\nbody\n", "Antigravity agent 'depname/dupcase.md'" + agyNoDesc},
		{"dép\tx", "äx.md", "body\n", "Antigravity agent 'd?p?x/?x.md'" + agyNoFM},
	} {
		t.Run(tc.pkg+"/"+tc.file, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "agent.md")
			if err := os.WriteFile(src, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range antigravityAgentNotes(src, tc.file, tc.pkg) {
				if n.Package != printableASCII(tc.pkg) || n.Info || n.phase != phaseAgents {
					t.Errorf("note %+v: want an agents-phase warning of package %q", n, printableASCII(tc.pkg))
				}
				got = append(got, n.Text)
			}
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			if !slices.Equal(got, want) {
				t.Errorf("notes:\n got %q\nwant %q", got, want)
			}
		})
	}
}
