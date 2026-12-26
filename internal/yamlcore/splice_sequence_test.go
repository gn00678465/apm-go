package yamlcore

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// packagesFixture is a hand-authored (not machine-generated), commented
// apm.yml-shaped document with a block-style marketplace.packages sequence,
// used across most tests in this file per the task's "fixture must contain
// comments and manual formatting" requirement (舊坑 1: a fixture generated
// fresh, with no hand formatting, would not have caught the real
// PatchMappingPath byte-corruption bug from the earlier --mcp task).
const packagesFixture = `name: demo-marketplace
description: Example marketplace for splice tests

marketplace:
  owner:
    name: acme-org
    url: https://github.com/acme-org
  build:
    tagPattern: "v{version}"
  outputs:
    claude: {}
  packages:
    # foo is our flagship plugin
    - name: foo
      description: Flagship tool
      source: ./packages/foo
      tags: [cli, flagship]
    - name: bar # legacy compatibility shim
      description: Legacy shim
      source: ./packages/bar
      version: "^1.0.0"
    - name: baz
      description: Experimental package
      source: ./packages/baz
      ref: v0.1.0-experimental
version: 1.0.0
`

func mustLoadFixture(t *testing.T, src string) (*yaml.Node, *yaml.Node) {
	t.Helper()
	doc, err := SafeLoad([]byte(src))
	if err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	return doc, doc
}

func newPackageNode(pairs ...string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(pairs); i += 2 {
		n.Content = append(n.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: pairs[i], Tag: "!!str"},
			&yaml.Node{Kind: yaml.ScalarNode, Value: pairs[i+1], Tag: "!!str"},
		)
	}
	return n
}

// TestSpliceSequenceElement_Add_AppendsAtTail_PreservesRestByteExact covers
// the `add` op: a new element is inserted at the end of the sequence's
// span (right before the top-level "version:" key that follows the
// marketplace: block), and every other byte of the document -- including
// the three existing packages' own comments and hand formatting -- must
// survive untouched.
func TestSpliceSequenceElement_Add_AppendsAtTail_PreservesRestByteExact(t *testing.T) {
	src := []byte(packagesFixture)
	doc, _ := mustLoadFixture(t, packagesFixture)

	newNode := newPackageNode("name", "qux", "description", "New package", "source", "./packages/qux")

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqAdd, -1, newNode)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for a block-style sequence")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	const untouchedHead = `name: demo-marketplace
description: Example marketplace for splice tests

marketplace:
  owner:
    name: acme-org
    url: https://github.com/acme-org
  build:
    tagPattern: "v{version}"
  outputs:
    claude: {}
  packages:
    # foo is our flagship plugin
    - name: foo
      description: Flagship tool
      source: ./packages/foo
      tags: [cli, flagship]
    - name: bar # legacy compatibility shim
      description: Legacy shim
      source: ./packages/bar
      version: "^1.0.0"
    - name: baz
      description: Experimental package
      source: ./packages/baz
      ref: v0.1.0-experimental
`
	if !strings.HasPrefix(outStr, untouchedHead) {
		t.Errorf("bytes before the insertion point were altered; want prefix:\n%s\ngot:\n%s", untouchedHead, outStr)
	}
	if !strings.Contains(outStr, "name: qux") || !strings.Contains(outStr, "source: ./packages/qux") {
		t.Errorf("new package entry not found in output:\n%s", outStr)
	}
	const wantTail = `    - name: qux
      description: New package
      source: ./packages/qux
version: 1.0.0
`
	if !strings.HasSuffix(outStr, wantTail) {
		t.Errorf("new element was not inserted right before the sibling 'version:' key, or that key's bytes were altered; want suffix:\n%s\ngot:\n%s", wantTail, outStr)
	}

	reparsed, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	root := reparsed.Content[0]
	mkt := findMappingChildForTest(t, root, "marketplace")
	pkgs := findMappingChildForTest(t, mkt, "packages")
	if len(pkgs.Content) != 4 {
		t.Errorf("expected 4 packages after add, got %d", len(pkgs.Content))
	}
}

func TestSpliceSequenceElement_Remove_FirstElement_TakesItsLeadingComment(t *testing.T) {
	src := []byte(packagesFixture)
	doc, _ := mustLoadFixture(t, packagesFixture)

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for a block-style sequence")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "# foo is our flagship plugin") {
		t.Errorf("the comment above the removed element stayed:\n%s", outStr)
	}
	if strings.Contains(outStr, "name: foo") {
		t.Errorf("removed element 'foo' is still present:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: bar # legacy compatibility shim") {
		t.Errorf("untouched element 'bar' (and its inline comment) was altered:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: baz") {
		t.Errorf("untouched element 'baz' was altered:\n%s", outStr)
	}

	reparsed, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	root := reparsed.Content[0]
	mkt := findMappingChildForTest(t, root, "marketplace")
	pkgs := findMappingChildForTest(t, mkt, "packages")
	if len(pkgs.Content) != 2 {
		t.Errorf("expected 2 packages after removing the first, got %d", len(pkgs.Content))
	}
}

const standaloneCommentBetweenElementsFixture = `marketplace:
  packages:
    - name: foo
      source: ./foo
    # baz is still experimental, keep pinned
    - name: baz
      source: ./baz
  build:
    tagPattern: "v{version}"
`

func TestSpliceSequenceElement_Remove_KeepsTheCommentOfTheNextElement(t *testing.T) {
	src := []byte(standaloneCommentBetweenElementsFixture)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for a block-style sequence")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "name: foo") {
		t.Errorf("removed element 'foo' is still present:\n%s", outStr)
	}
	if !strings.Contains(outStr, "    # baz is still experimental, keep pinned\n    - name: baz\n") {
		t.Errorf("the comment of the next element is gone:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: baz") {
		t.Errorf("element 'baz' must survive:\n%s", outStr)
	}
	if !strings.Contains(outStr, "tagPattern:") {
		t.Errorf("sibling 'build:' key after packages was altered:\n%s", outStr)
	}

	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

// TestSpliceSequenceElement_Set_ReplacesOnlyTargetElement_LeavesOthersByteExact
// covers the `set` op: only the target element's byte span is replaced by
// the freshly rendered node; every other element (including its own
// comments) is untouched. It targets index 0 (foo) specifically to also
// confirm the same "belongs to the sequence, not the element" rule Remove
// exercises: foo's leading comment survives the replacement.
func TestSpliceSequenceElement_Set_ReplacesOnlyTargetElement_LeavesOthersByteExact(t *testing.T) {
	src := []byte(packagesFixture)
	doc, _ := mustLoadFixture(t, packagesFixture)

	newNode := newPackageNode("name", "quux", "description", "Replacement for foo", "source", "./packages/quux")

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqSet, 0, newNode)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true for a block-style sequence")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "name: foo") || strings.Contains(outStr, "Flagship tool") {
		t.Errorf("old element 'foo' should have been replaced, got:\n%s", outStr)
	}
	if !strings.Contains(outStr, "# foo is our flagship plugin") {
		t.Errorf("leading comment for the replaced element should be preserved (belongs to the sequence, not the element), got:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: quux") || !strings.Contains(outStr, "source: ./packages/quux") {
		t.Errorf("new element 'quux' not found in output:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: bar # legacy compatibility shim") {
		t.Errorf("untouched element 'bar' (and its inline comment) was altered:\n%s", outStr)
	}
	if !strings.Contains(outStr, "name: baz") {
		t.Errorf("untouched element 'baz' was altered:\n%s", outStr)
	}

	reparsed, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	root := reparsed.Content[0]
	mkt := findMappingChildForTest(t, root, "marketplace")
	pkgs := findMappingChildForTest(t, mkt, "packages")
	if len(pkgs.Content) != 3 {
		t.Errorf("expected 3 packages after set, got %d", len(pkgs.Content))
	}
}

// TestSpliceSequenceElement_CRLFFixture_KeepsCRLFThroughout guards against
// the same class of bug PatchMappingPath's own CRLF test guards against: the
// yaml dumper always emits bare "\n", so a rendered fragment spliced
// verbatim into a CRLF-authored document must be normalized to "\r\n" or the
// result is a mixed-line-ending file.
func TestSpliceSequenceElement_CRLFFixture_KeepsCRLFThroughout(t *testing.T) {
	src := []byte("marketplace:\r\n" +
		"  packages:\r\n" +
		"    - name: foo\r\n" +
		"      source: ./foo\r\n" +
		"    - name: bar\r\n" +
		"      source: ./bar\r\n")
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	newNode := newPackageNode("name", "baz", "source", "./baz")
	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqAdd, -1, newNode)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}

	if strings.Contains(strings.ReplaceAll(string(out), "\r\n", ""), "\n") {
		t.Errorf("output has a bare LF not paired with CR (mixed line endings):\n%q", out)
	}
	if !strings.HasPrefix(string(out), "marketplace:\r\n  packages:\r\n    - name: foo\r\n") {
		t.Errorf("untouched CRLF prefix was altered, got:\n%q", out)
	}
	if !strings.Contains(string(out), "name: baz") {
		t.Errorf("new element not found in output:\n%q", out)
	}
	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

// TestSpliceSequenceElement_Remove_LastElement_PreservesFollowingSiblingComment
// guards F1 (HIGH, data loss): removing the *last* element of a sequence
// must stop at the end of that element's own content -- it must NOT extend
// to the next sibling key's own line (spanEndOffset's rule, correct for a
// whole-value PatchMappingPath replace but wrong here), which would also
// sweep away any comment or blank line that leads that sibling key as if it
// were "trailing" bytes of the removed element.
func TestSpliceSequenceElement_Remove_LastElement_PreservesFollowingSiblingComment(t *testing.T) {
	src := []byte(`marketplace:
  packages:
    - name: only
      source: ./only
  # build settings
  build:
    tagPattern: "v{version}"
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "name: only") {
		t.Errorf("removed element 'only' is still present:\n%s", outStr)
	}
	if !strings.Contains(outStr, "# build settings") {
		t.Errorf("sibling key's leading comment was incorrectly swept into the removed element's span:\n%s", outStr)
	}
	if !strings.Contains(outStr, "build:") || !strings.Contains(outStr, "tagPattern:") {
		t.Errorf("sibling 'build:' key was altered:\n%s", outStr)
	}

	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

// TestSpliceSequenceElement_Remove_LastElement_DashOnOwnLine_NoOrphanDash
// guards F2 (MEDIUM): when an element's leading "-" marker is written on
// its own line (rather than sharing the line with the first key), the
// element node's parsed Line points at the first *key* line, not the
// dash's own line. Removing the last such element must also remove its
// dash line -- otherwise an orphaned "-" is left immediately before the
// next sibling key, which yaml parses as a phantom trailing null sequence
// item instead of leaving a clean, one-shorter sequence.
func TestSpliceSequenceElement_Remove_LastElement_DashOnOwnLine_NoOrphanDash(t *testing.T) {
	src := []byte(`marketplace:
  packages:
    - name: foo
      source: ./foo
    -
      name: bar
      source: ./bar
  build:
    tagPattern: "v{version}"
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 1, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "name: bar") {
		t.Errorf("removed element 'bar' is still present:\n%s", outStr)
	}

	reparsed, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	root := reparsed.Content[0]
	mkt := findMappingChildForTest(t, root, "marketplace")
	pkgs := findMappingChildForTest(t, mkt, "packages")
	if len(pkgs.Content) != 1 {
		t.Fatalf("expected 1 package left, got %d (an orphan '-' produces a phantom null entry): %#v", len(pkgs.Content), pkgs.Content)
	}
	if pkgs.Content[0].Kind != yaml.MappingNode {
		t.Errorf("remaining package should still be a mapping, got Kind=%v (an orphan '-' parses as a null scalar)", pkgs.Content[0].Kind)
	}
}

// TestSpliceSequenceElement_Remove_FirstElement_DashOnOwnLineNextElement
// covers the non-last case of the same dash-line fix: removing an element
// that precedes one whose dash is written on its own line must stop the
// removed span exactly at that next element's dash line, not one line
// later (which would strand the next element's own content without its
// dash, corrupting it instead of the one actually being removed).
func TestSpliceSequenceElement_Remove_FirstElement_DashOnOwnLineNextElement(t *testing.T) {
	src := []byte(`marketplace:
  packages:
    - name: foo
      source: ./foo
    -
      name: bar
      source: ./bar
    - name: baz
      source: ./baz
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	if strings.Contains(outStr, "name: foo") {
		t.Errorf("removed element 'foo' is still present:\n%s", outStr)
	}

	reparsed, err := SafeLoad(out)
	if err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
	root := reparsed.Content[0]
	mkt := findMappingChildForTest(t, root, "marketplace")
	pkgs := findMappingChildForTest(t, mkt, "packages")
	if len(pkgs.Content) != 2 {
		t.Fatalf("expected 2 packages left, got %d: %#v", len(pkgs.Content), pkgs.Content)
	}
	for i, want := range []string{"bar", "baz"} {
		nameNode := findMappingChildForTest(t, pkgs.Content[i], "name")
		if nameNode.Value != want {
			t.Errorf("pkgs.Content[%d].name = %q, want %q", i, nameNode.Value, want)
		}
	}
}

// TestSpliceSequenceElement_Add_InsertsBeforeSiblingLeadingComment guards
// the `add` path against the same sibling-comment boundary bug F1 fixes for
// remove/set: a new element must be spliced in right after the last
// existing element's own content -- not after a comment that leads the
// next sibling key, which would leave the new element sandwiched between
// that comment and the key it actually describes.
func TestSpliceSequenceElement_Add_InsertsBeforeSiblingLeadingComment(t *testing.T) {
	src := []byte(`marketplace:
  packages:
    - name: only
      source: ./only
  # build settings
  build:
    tagPattern: "v{version}"
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	newNode := newPackageNode("name", "second", "source", "./second")
	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqAdd, -1, newNode)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	outStr := string(out)
	t.Logf("output:\n%s", outStr)

	const wantOrder = "source: ./only\n    - name: second\n      source: ./second\n  # build settings\n  build:\n"
	if !strings.Contains(outStr, wantOrder) {
		t.Errorf("new element was not inserted right after the last existing element and before the sibling's leading comment; got:\n%s", outStr)
	}

	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

// TestSpliceSequenceElement_Remove_CRLFFixture_KeepsCRLFThroughout covers
// the `remove` op's own CRLF-normalization contract (until now only the
// `add` op had a CRLF fixture test), guarding the same class of bug: a
// splice must never leave a document with mixed line endings.
func TestSpliceSequenceElement_Remove_CRLFFixture_KeepsCRLFThroughout(t *testing.T) {
	src := []byte("marketplace:\r\n" +
		"  packages:\r\n" +
		"    - name: foo\r\n" +
		"      source: ./foo\r\n" +
		"    - name: bar\r\n" +
		"      source: ./bar\r\n")
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}

	if strings.Contains(strings.ReplaceAll(string(out), "\r\n", ""), "\n") {
		t.Errorf("output has a bare LF not paired with CR (mixed line endings):\n%q", out)
	}
	const want = "marketplace:\r\n  packages:\r\n    - name: bar\r\n      source: ./bar\r\n"
	if string(out) != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

// TestSpliceSequenceElement_Set_CRLFFixture_KeepsCRLFThroughout covers the
// `set` op's own CRLF-normalization contract, same rationale as the
// `remove` CRLF test above.
func TestSpliceSequenceElement_Set_CRLFFixture_KeepsCRLFThroughout(t *testing.T) {
	src := []byte("marketplace:\r\n" +
		"  packages:\r\n" +
		"    - name: foo\r\n" +
		"      source: ./foo\r\n" +
		"    - name: bar\r\n" +
		"      source: ./bar\r\n")
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	newNode := newPackageNode("name", "baz", "source", "./baz")
	out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqSet, 1, newNode)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}

	if strings.Contains(strings.ReplaceAll(string(out), "\r\n", ""), "\n") {
		t.Errorf("output has a bare LF not paired with CR (mixed line endings):\n%q", out)
	}
	if !strings.HasPrefix(string(out), "marketplace:\r\n  packages:\r\n    - name: foo\r\n      source: ./foo\r\n") {
		t.Errorf("untouched CRLF prefix was altered, got:\n%q", out)
	}
	if strings.Contains(string(out), "name: bar") {
		t.Errorf("replaced element 'bar' is still present:\n%q", out)
	}
	if !strings.Contains(string(out), "name: baz") {
		t.Errorf("replacement element not found in output:\n%q", out)
	}
	if _, err := SafeLoad(out); err != nil {
		t.Fatalf("output does not parse: %v", err)
	}
}

func TestSpliceSequenceElement_FlowStyleSequence_ReturnsOkFalse(t *testing.T) {
	src := []byte(`marketplace:
  packages: [ { name: foo }, { name: bar } ]
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}
	newNode := newPackageNode("name", "baz")

	for _, tc := range []struct {
		name string
		op   SeqOp
		idx  int
		node *yaml.Node
	}{
		{"add", SeqAdd, -1, newNode},
		{"set", SeqSet, 0, newNode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, ok, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, tc.op, tc.idx, tc.node)
			if err != nil {
				t.Fatalf("expected no error for a flow-style fallback, got: %v", err)
			}
			if ok {
				t.Fatal("expected ok=false for a flow-style sequence")
			}
			if out != nil {
				t.Errorf("expected nil output when ok=false, got: %q", out)
			}
		})
	}
}

// TestSpliceSequenceElement_MissingPath_ReturnsOkFalse covers the general
// "path does not resolve the way SpliceSequenceElement requires" contract
// (missing key, non-mapping intermediate, or non-sequence final value) --
// mirroring PatchMappingPath's own ok=false-on-mismatch contract.
func TestSpliceSequenceElement_MissingPath_ReturnsOkFalse(t *testing.T) {
	src := []byte(`marketplace:
  owner:
    name: acme
`)
	doc, err := SafeLoad(src)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path []string
	}{
		{"missing key", []string{"marketplace", "packages"}},
		{"final value is a mapping, not a sequence", []string{"marketplace", "owner"}},
		{"intermediate value is not a mapping", []string{"marketplace", "owner", "name", "packages"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, ok, err := SpliceSequenceElement(src, doc, tc.path, SeqRemove, 0, nil)
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if ok {
				t.Fatal("expected ok=false")
			}
			if out != nil {
				t.Errorf("expected nil output when ok=false, got: %q", out)
			}
		})
	}
}

// TestSpliceSequenceElement_RemoveIndexOutOfRange_ReturnsError covers
// caller misuse (as opposed to a structural fallback case): an out-of-range
// idx for remove/set is a programming error and must surface as a non-nil
// error, not a silent ok=false fallback.
func TestSpliceSequenceElement_RemoveIndexOutOfRange_ReturnsError(t *testing.T) {
	src := []byte(packagesFixture)
	doc, _ := mustLoadFixture(t, packagesFixture)

	if _, _, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqRemove, 99, nil); err == nil {
		t.Fatal("expected an error for an out-of-range remove index")
	}
	if _, _, err := SpliceSequenceElement(src, doc, []string{"marketplace", "packages"}, SeqSet, -1, newPackageNode("name", "x")); err == nil {
		t.Fatal("expected an error for a negative set index")
	}
}
