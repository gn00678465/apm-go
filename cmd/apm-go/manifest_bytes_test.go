package main

import (
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

type manifestBytesCase struct {
	name     string
	src      string
	packages []string
	subsets  map[string][]string
	dev      bool
	want     string
}

const manifestHead = "# my project\nname:   p   # the name\nversion: '1.0.0'\n\n# where to deploy\ntargets: [ claude ]\n\n"

const manifestTail = "\n# commands\nscripts:\n    build:  \"go build\"   # odd layout\n\n# the end\n"

const annotatedList = `dependencies:   # what we use
  # packages
  apm:   # the list
    # about one
    - acme/one#v1   # pinned

    # about two
    - git: acme/two   # the second
      # its ref
      ref: "v1"

      alias: deux
    # about three
    -   acme/three
    # after the list

  # servers
  mcp: []
`

func manifestBytesCases() []manifestBytesCase {
	annotated := func(old, new string) string {
		if strings.Count(annotatedList, old) != 1 {
			panic(old)
		}
		return manifestHead + strings.Replace(annotatedList, old, new, 1) + manifestTail
	}
	list := manifestHead + annotatedList + manifestTail
	return []manifestBytesCase{
		{name: "a new package goes after the last one", src: list, packages: []string{"acme/new"},
			want: annotated("    -   acme/three\n", "    -   acme/three\n    - acme/new\n")},
		{name: "two new packages keep their order", src: list, packages: []string{"acme/new", "acme/newer"},
			want: annotated("    -   acme/three\n", "    -   acme/three\n    - acme/new\n    - acme/newer\n")},
		{name: "a new package with skills", src: list, packages: []string{"acme/new"}, subsets: map[string][]string{"acme/new": {"a", "b"}},
			want: annotated("    -   acme/three\n", "    -   acme/three\n    - git: acme/new\n      skills:\n        - a\n        - b\n")},
		{name: "a new ref in a string", src: list, packages: []string{"acme/one#v2"},
			want: annotated("acme/one#v1", "acme/one#v2")},
		{name: "a ref taken out of a string", src: list, packages: []string{"acme/one"},
			want: annotated("acme/one#v1", "acme/one")},
		{name: "a new ref in an object", src: list, packages: []string{"acme/two#v2"},
			want: annotated(`ref: "v1"`, `ref: "v2"`)},
		{name: "a ref taken out of an object", src: list, packages: []string{"acme/two"},
			want: annotated("    - git: acme/two   # the second\n      # its ref\n      ref: \"v1\"\n\n", "    - git: acme/two # the second\n      # its ref\n")},
		{name: "a new ref and a new package", src: list, packages: []string{"acme/three#v9", "acme/new"},
			want: annotated("    -   acme/three\n", "    -   acme/three#v9\n    - acme/new\n")},
		{name: "skills for a string", src: list, packages: []string{"acme/one#v1"}, subsets: map[string][]string{"acme/one": {"a"}},
			want: annotated("    - acme/one#v1   # pinned\n", "    - git: acme/one#v1 # pinned\n      skills:\n        - a\n")},
		{name: "skills for an object", src: list, packages: []string{"acme/two#v1"}, subsets: map[string][]string{"acme/two": {"a"}},
			want: annotated("    - git: acme/two   # the second\n      # its ref\n      ref: \"v1\"\n\n      alias: deux\n", "    - git: acme/two # the second\n      # its ref\n      ref: \"v1\"\n      alias: deux\n      skills:\n        - a\n")},
		{name: "a package moved to a new dev section", src: list, packages: []string{"acme/one#v1"}, dev: true,
			want: manifestHead + strings.Replace(annotatedList, "    # about one\n    - acme/one#v1   # pinned\n", "", 1) +
				manifestTail + "devDependencies:\n  apm:\n    # about one\n    - acme/one#v1 # pinned\n"},
		{name: "other skills", src: "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - git: acme/one # it\n    skills: # these\n    - a # first\n    - b\n    ref: v1 # pin\n\n  - acme/two\n",
			packages: []string{"acme/one#v1"}, subsets: map[string][]string{"acme/one": {"a", "c"}},
			want: "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - git: acme/one # it\n    skills: # these\n    - a # first\n    - c\n    ref: v1 # pin\n\n  - acme/two\n"},
		{name: "skills taken out of an object that keeps a ref", src: "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - git: acme/one # it\n    skills: # these\n    - a # first\n    - b\n    ref: v1 # pin\n\n  - acme/two\n",
			packages: []string{"acme/one#v1"},
			want:     "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - git: acme/one # it\n    ref: v1 # pin\n\n  - acme/two\n"},
		{name: "skills taken out of an object with nothing else", src: "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - git: 'acme/one' # it\n    skills: [a]\n\n  - acme/two\n",
			packages: []string{"acme/one"},
			want:     "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n  # mine\n  - 'acme/one' # it\n\n  - acme/two\n"},
		{name: "an empty list with a comment", src: manifestHead + "dependencies:\n  apm: []   # none yet\n  # servers\n  mcp: []\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:\n  apm:   # none yet\n    - acme/new\n  # servers\n  mcp: []\n" + manifestTail},
		{name: "a list with no value", src: manifestHead + "dependencies:\n  apm:   # none yet\n  mcp: []\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:\n  apm:   # none yet\n    - acme/new\n  mcp: []\n" + manifestTail},
		{name: "dependencies with no value", src: manifestHead + "dependencies:   # none yet\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:   # none yet\n  apm:\n    - acme/new\n" + manifestTail},
		{name: "a list on one line", src: manifestHead + "dependencies:\n  apm: [ acme/one, 'acme/two' ]   # both\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:\n  apm: # both\n    - acme/one\n    - 'acme/two'\n    - acme/new\n" + manifestTail},
		{name: "an object on one line", src: manifestHead + "dependencies:\n  apm:\n    - {git: acme/one, ref: v1}   # it\n" + manifestTail, packages: []string{"acme/one#v2"},
			want: manifestHead + "dependencies:\n  apm:\n    - {git: acme/one, ref: v2} # it\n" + manifestTail},
		{name: "no dependencies", src: manifestHead + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + manifestTail + "dependencies:\n  apm:\n    - acme/new\n"},
		{name: "no apm list", src: manifestHead + "dependencies:\n  # servers\n  mcp: []   # none\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:\n  # servers\n  mcp: []   # none\n  apm:\n    - acme/new\n" + manifestTail},
		{name: "a new dev section goes after includes", src: manifestHead + "includes: auto   # all\n" + manifestTail, packages: []string{"acme/new"}, dev: true,
			want: manifestHead + "includes: auto   # all\ndevDependencies:\n  apm:\n    - acme/new\n" + manifestTail},
		{name: "a dev package beside others", src: manifestHead + "devDependencies:\n  apm:\n      -   acme/one   # it\n" + manifestTail, packages: []string{"acme/new"}, dev: true,
			want: manifestHead + "devDependencies:\n  apm:\n      -   acme/one   # it\n      - acme/new\n" + manifestTail},
		{name: "a move to dev at another indent", src: manifestHead + "dependencies:\n  apm:\n    # about one\n    - git: acme/one   # it\n      # its ref\n      ref: v1\n    - acme/two\ndevDependencies:\n  apm:\n  - acme/dev   # first\n" + manifestTail,
			packages: []string{"acme/one#v2"}, dev: true,
			want: manifestHead + "dependencies:\n  apm:\n    - acme/two\ndevDependencies:\n  apm:\n  - acme/dev   # first\n  # about one\n  - git: acme/one # it\n    # its ref\n    ref: v2\n" + manifestTail},
		{name: "a move that empties its list", src: manifestHead + "dependencies:\n  apm:   # ours\n  - acme/dev   # first\ndevDependencies:\n  apm:   # theirs\n    - acme/one   # it\n" + manifestTail,
			packages: []string{"acme/one"},
			want:     manifestHead + "dependencies:\n  apm:   # ours\n  - acme/dev   # first\n  - acme/one # it\ndevDependencies:\n  apm: []   # theirs\n" + manifestTail},
		{name: "a move out of a list in brackets", src: manifestHead + "dependencies:\n  apm: [\n    # about one\n    acme/one, # first\n    # about two\n    acme/two # second\n  ] # closed\ndevDependencies:\n  apm:\n    - acme/dev\n" + manifestTail,
			packages: []string{"acme/one"}, dev: true,
			want: manifestHead + "dependencies:\n  apm: [\n    # about two\n    acme/two # second\n  ] # closed\ndevDependencies:\n  apm:\n    - acme/dev\n    # about one\n    - acme/one # first\n" + manifestTail},
		{name: "a move leaves the comment inside the entry above", src: manifestHead + "dependencies:\n  apm:\n    - git: acme/two\n      # inside two\n    - acme/one\ndevDependencies:\n  apm:\n    - acme/dev\n" + manifestTail,
			packages: []string{"acme/one"}, dev: true,
			want: manifestHead + "dependencies:\n  apm:\n    - git: acme/two\n      # inside two\ndevDependencies:\n  apm:\n    - acme/dev\n    - acme/one\n" + manifestTail},
		{name: "a move leaves the note below a text that keeps its blank lines", src: manifestHead + "dependencies:\n  apm:\n    # about one\n    - git: acme/one\n      skills:\n        - |+\n          a\n\n      # a note\n\n    - acme/two\ndevDependencies:\n  apm:\n    - acme/dev\n" + manifestTail,
			packages: []string{"acme/one"}, dev: true, subsets: map[string][]string{"acme/one": {"b"}},
			want: manifestHead + "dependencies:\n  apm:\n\n      # a note\n\n    - acme/two\ndevDependencies:\n  apm:\n    - acme/dev\n    # about one\n    - git: acme/one\n      skills:\n        - b\n" + manifestTail},
		{name: "a new package below a text that keeps its blank lines", src: manifestHead + "dependencies:\n  apm:\n    - git: acme/one\n      skills:\n        - |+\n          a\n\n      # a note\n" + manifestTail, packages: []string{"acme/new"},
			want: manifestHead + "dependencies:\n  apm:\n    - git: acme/one\n      skills:\n        - |+\n          a\n\n    - acme/new\n\n      # a note\n" + manifestTail},
		{name: "a package in both sections stays in one", src: manifestHead + "dependencies:\n  apm:\n    - acme/one   # it\ndevDependencies:\n  apm:\n    - acme/one   # again\n    - acme/two\n" + manifestTail,
			packages: []string{"acme/one"},
			want:     manifestHead + "dependencies:\n  apm:\n    - acme/one   # it\ndevDependencies:\n  apm:\n    - acme/two\n" + manifestTail},
	}
}

func manifestBytesAfter(t *testing.T, c manifestBytesCase) string {
	t.Helper()
	doc, err := yamlcore.SafeLoad([]byte(c.src))
	if err != nil {
		t.Fatal(err)
	}
	out, err := installOutcome{node: doc, packages: packageTexts(c.packages...), effectiveSubsets: c.subsets, dev: c.dev}.manifestToWrite([]byte(c.src))
	if err != nil {
		t.Fatal(err)
	}
	if out == nil {
		return c.src
	}
	return string(out)
}

func TestManifestToWrite_ChangesOnlyTheEntry(t *testing.T) {
	for _, c := range manifestBytesCases() {
		t.Run(c.name, func(t *testing.T) {
			if got := manifestBytesAfter(t, c); got != c.want {
				t.Errorf("LF:\n%s\nwant\n%s", got, c.want)
			}
			crlf := c
			crlf.src, crlf.want = strings.ReplaceAll(c.src, "\n", "\r\n"), strings.ReplaceAll(c.want, "\n", "\r\n")
			if got := manifestBytesAfter(t, crlf); got != crlf.want {
				t.Errorf("CRLF:\n%q\nwant\n%q", got, crlf.want)
			}
			bare := c
			bare.src = strings.TrimRight(c.src, "\n")
			if !strings.HasPrefix(c.want, c.src) {
				bare.want = strings.TrimRight(c.want, "\n")
			}
			if strings.HasPrefix(c.want, c.src) {
				bare.want = bare.src + "\n" + strings.TrimPrefix(c.want, c.src)
			}
			if got := manifestBytesAfter(t, bare); strings.TrimRight(got, "\n") != strings.TrimRight(bare.want, "\n") {
				t.Errorf("no newline at the end:\n%q\nwant\n%q", got, bare.want)
			}
		})
	}
}

func TestManifestToWrite_AMoveIntoBracesKeepsTheComments(t *testing.T) {
	c := manifestBytesCase{src: manifestHead + "dependencies:\n  apm:\n    # about one\n    - acme/one # it\n    - acme/two\ndevDependencies: {apm: [acme/dev], mcp: []}\n" + manifestTail, packages: []string{"acme/one"}, dev: true}
	got := manifestBytesAfter(t, c)
	for _, want := range []string{"# about one\n", "# it\n", "# where to deploy\n", "# the end\n"} {
		if strings.Count(got, want) != 1 {
			t.Errorf("%q is not there once:\n%s", want, got)
		}
	}
	doc, err := yamlcore.SafeLoad([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	if dev := findApmSeq(doc.Content[0], "devDependencies"); len(dev.Content) != 2 || dev.Content[1].Value != "acme/one" {
		t.Errorf("devDependencies:\n%s", got)
	}
}

func TestManifestToWrite_MixedLineEndingsStay(t *testing.T) {
	c := manifestBytesCase{src: "name:   p\r\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/one   # it\r\n    - acme/two\nz:   1\n", packages: []string{"acme/two#v2"}}
	if got, want := manifestBytesAfter(t, c), strings.ReplaceAll(c.src, "acme/two", "acme/two#v2"); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	c = manifestBytesCase{src: "name: p", packages: []string{"acme/one"}}
	if got, want := manifestBytesAfter(t, c), "name: p\ndependencies:\n  apm:\n    - acme/one\n"; got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestManifestToWrite_WholeFileWhenTheEditsDoNotGiveTheTree(t *testing.T) {
	for _, src := range []string{
		"name:   p\ndependencies:\n  apm:\n  - {git: acme/one,\nref: v1, alias: x}\n  - acme/two\n",
		"{name:   p, dependencies: {apm: [{git: acme/one, ref: v1, alias: x}, acme/two]}}\n",
	} {
		c := manifestBytesCase{src: src, packages: []string{"acme/one"}}
		got, err := yamlcore.SafeLoad([]byte(manifestBytesAfter(t, c)))
		if err != nil {
			t.Fatal(err)
		}
		want, err := yamlcore.SafeLoad([]byte("name: p\ndependencies:\n  apm:\n  - git: acme/one\n    alias: x\n  - acme/two\n"))
		if err != nil {
			t.Fatal(err)
		}
		if !yamlcore.SameValue(got, want) {
			t.Errorf("%s\nbecame\n%s", src, manifestBytesAfter(t, c))
		}
	}
}

func TestSameYAML(t *testing.T) {
	load := func(s string) *yamllib.Node {
		n, err := yamlcore.SafeLoad([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"a: [1, x]", "a:\n- 1 # c\n- \"x\"", true},
		{"a: 1", "a: '1'", false},
		{"a: 1", "a: 2", false},
		{"a: []", "a: {}", false},
		{"a: [1]", "a: [2]", false},
		{"a: [1]", "a: [1, 2]", false},
	} {
		if got := yamlcore.SameValue(load(c.a), load(c.b)); got != c.want {
			t.Errorf("%q and %q: %v", c.a, c.b, got)
		}
	}
}

func TestInstall_KeepsTheLayoutOfTheManifest(t *testing.T) {
	const src = "# mine\r\nname:   p # the name\r\nversion: 1.0.0\r\n\r\ntargets: [ claude ]\r\n\r\ndependencies:\r\n  apm: # list\r\n  # first\r\n  - ./one   # it\r\n\r\n# the end\r\nscripts: {}\r\n"
	chdirTemp(t)
	for _, name := range []string{"one", "two", "three"} {
		writeTestFile(t, name+"/apm.yml", "name: "+name+"\nversion: 1.0.0\n")
		writeTestFile(t, name+"/.apm/skills/s/SKILL.md", "---\nname: s\ndescription: s\n---\n")
	}
	writeTestFile(t, "apm.yml", src)
	step := func(want string, args ...string) {
		t.Helper()
		mustRunCLI(t, args...)
		if got := readFileT(t, "apm.yml"); got != strings.ReplaceAll(want, "\n", "\r\n") {
			t.Errorf("%v wrote\n%q\nwant\n%q", args, got, strings.ReplaceAll(want, "\n", "\r\n"))
		}
	}
	const head = "# mine\nname:   p # the name\nversion: 1.0.0\n\ntargets: [ claude ]\n\ndependencies:\n  apm: # list\n"
	const tail = "\n# the end\nscripts: {}\n"
	step(head+"  # first\n  - ./one   # it\n"+tail, "install", "./one")
	step(head+"  # first\n  - ./one   # it\n  - ./two\n"+tail, "install", "./two")
	step(head+"  # first\n  - path: ./one # it\n    skills:\n      - s\n  - ./two\n"+tail, "install", "./one", "--skill", "s")
	step(head+"  # first\n  - ./one # it\n  - ./two\n"+tail, "install", "./one", "--skill", "*")
	step(head+"  - ./two\n"+tail+"devDependencies:\n  apm:\n    # first\n    - ./one # it\n", "install", "./one", "--dev")
	step(head+"  - ./two\n  # first\n  - ./one # it\n"+tail+"devDependencies:\n  apm: []\n", "install", "./one")
}

func TestMatchingEntry(t *testing.T) {
	seq, err := yamlcore.SafeLoad([]byte("- one\n- not a repo\n- Acme/Two\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pkg, identity string
		want          int
	}{{"not a repo", "", 1}, {"absent", "", -1}, {"acme/two#v1", "acme/two", 2}} {
		if got := matchingEntry(seq.Content[0], c.pkg, c.identity); got != c.want {
			t.Errorf("matchingEntry(%q, %q) = %d, want %d", c.pkg, c.identity, got, c.want)
		}
	}
}
