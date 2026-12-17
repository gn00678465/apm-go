package semver

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func signInt(v int) int {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

func pickComponent(rng *rand.Rand) int {
	edge := []int{0, 1, 2, 9, 10, 11, 99, 100}
	if rng.IntN(2) == 0 {
		return edge[rng.IntN(len(edge))]
	}
	return rng.IntN(200)
}

func compareTripleModel(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

type preModel struct {
	triple [3]int
	stage  int
	num    int
}

func (p preModel) format() string {
	base := fmt.Sprintf("%d.%d.%d", p.triple[0], p.triple[1], p.triple[2])
	switch p.stage {
	case 0:
		return fmt.Sprintf("%s-alpha.%d", base, p.num)
	case 1:
		return fmt.Sprintf("%s-beta.%d", base, p.num)
	default:
		return base
	}
}

func comparePreModel(a, b preModel) int {
	if c := compareTripleModel(a.triple, b.triple); c != 0 {
		return c
	}
	if a.stage != b.stage {
		if a.stage < b.stage {
			return -1
		}
		return 1
	}
	if a.stage < 2 && a.num != b.num {
		if a.num < b.num {
			return -1
		}
		return 1
	}
	return 0
}

func randomSemverString(rng *rand.Rand) string {
	base := fmt.Sprintf("%d.%d.%d", pickComponent(rng), pickComponent(rng), pickComponent(rng))
	switch rng.IntN(4) {
	case 1:
		base += fmt.Sprintf("-alpha.%d", pickComponent(rng))
	case 2:
		base += fmt.Sprintf("-beta.%d", pickComponent(rng))
	case 3:
		base += fmt.Sprintf("+build.%d", pickComponent(rng))
	}
	return base
}

func TestCompareVersionsTotalOrderProperty(t *testing.T) {
	if CompareVersions("1.10.0", "1.9.0") <= 0 {
		t.Fatalf("CompareVersions(\"1.10.0\", \"1.9.0\") <= 0, want > 0")
	}
	if CompareVersions("1.0.0-alpha.10", "1.0.0-alpha.2") <= 0 {
		t.Fatalf("CompareVersions(\"1.0.0-alpha.10\", \"1.0.0-alpha.2\") <= 0, want > 0")
	}
	if CompareVersions("1.0.0-alpha.10", "1.0.0-beta.1") >= 0 {
		t.Fatalf("CompareVersions(\"1.0.0-alpha.10\", \"1.0.0-beta.1\") >= 0, want < 0")
	}
	if CompareVersions("1.0.0-beta.1", "1.0.0") >= 0 {
		t.Fatalf("CompareVersions(\"1.0.0-beta.1\", \"1.0.0\") >= 0, want < 0")
	}

	rng := rand.New(rand.NewPCG(11, 22))
	for i := 0; i < 400; i++ {
		a := randomSemverString(rng)
		b := randomSemverString(rng)
		c := randomSemverString(rng)

		if got := CompareVersions(a, a); got != 0 {
			t.Fatalf("reflexivity violated: CompareVersions(%q, %q) = %d, want 0", a, a, got)
		}

		ab := signInt(CompareVersions(a, b))
		ba := signInt(CompareVersions(b, a))
		if ab != -ba {
			t.Fatalf("antisymmetry violated for (%q, %q): ab=%d ba=%d", a, b, ab, ba)
		}

		bc := signInt(CompareVersions(b, c))
		ac := signInt(CompareVersions(a, c))
		if ab <= 0 && bc <= 0 && ac > 0 {
			t.Fatalf("transitivity violated for (%q, %q, %q): ab=%d bc=%d ac=%d", a, b, c, ab, bc, ac)
		}
	}

	for i := 0; i < 300; i++ {
		ta := [3]int{pickComponent(rng), pickComponent(rng), pickComponent(rng)}
		tb := [3]int{pickComponent(rng), pickComponent(rng), pickComponent(rng)}
		sa := fmt.Sprintf("%d.%d.%d", ta[0], ta[1], ta[2])
		sb := fmt.Sprintf("%d.%d.%d", tb[0], tb[1], tb[2])
		want := compareTripleModel(ta, tb)
		got := signInt(CompareVersions(sa, sb))
		if got != want {
			t.Fatalf("tuple model mismatch for (%q, %q): got %d, want %d", sa, sb, got, want)
		}
	}

	for i := 0; i < 300; i++ {
		pa := preModel{triple: [3]int{1, pickComponent(rng), 0}, stage: rng.IntN(3), num: pickComponent(rng)}
		pb := preModel{triple: [3]int{1, pickComponent(rng), 0}, stage: rng.IntN(3), num: pickComponent(rng)}
		want := comparePreModel(pa, pb)
		got := signInt(CompareVersions(pa.format(), pb.format()))
		if got != want {
			t.Fatalf("prerelease model mismatch for (%q, %q): got %d, want %d", pa.format(), pb.format(), got, want)
		}
	}
}

type rangeSpec struct {
	kind int
	a    int
	b    int
}

func (r rangeSpec) expr() string {
	switch r.kind {
	case 0:
		return fmt.Sprintf("^%d.%d.0", r.a, r.b)
	case 1:
		return fmt.Sprintf("~%d.%d.0", r.a, r.b)
	default:
		return fmt.Sprintf(">=%d.0.0 <%d.0.0", r.a, r.b)
	}
}

func (r rangeSpec) matches(v [3]int) bool {
	switch r.kind {
	case 0:
		if r.a > 0 {
			return v[0] == r.a && v[1] >= r.b
		}
		if r.b > 0 {
			return v[0] == 0 && v[1] == r.b
		}
		return v[0] == 0 && v[1] == 0 && v[2] == 0
	case 1:
		return v[0] == r.a && v[1] == r.b
	default:
		return v[0] >= r.a && v[0] < r.b
	}
}

func TestMaxSatisfyingOrderInvarianceAndMaximalityProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(33, 44))
	majors := []int{0, 1, 2, 9, 10}
	minors := []int{0, 1, 2, 9, 10, 11}
	patches := []int{0, 1, 9, 10, 12}

	for i := 0; i < 250; i++ {
		n := 1 + rng.IntN(15)
		tags := make([]TagInfo, n)
		triples := make([][3]int, n)
		for j := 0; j < n; j++ {
			prefix := "v"
			if rng.IntN(2) == 0 {
				prefix = ""
			}
			triples[j] = [3]int{
				majors[rng.IntN(len(majors))],
				minors[rng.IntN(len(minors))],
				patches[rng.IntN(len(patches))],
			}
			tags[j] = TagInfo{
				Name:   fmt.Sprintf("%s%d.%d.%d", prefix, triples[j][0], triples[j][1], triples[j][2]),
				Commit: fmt.Sprintf("%040x", j+1),
			}
		}

		var spec rangeSpec
		switch rng.IntN(3) {
		case 0:
			spec = rangeSpec{kind: 0, a: majors[rng.IntN(len(majors))], b: minors[rng.IntN(len(minors))]}
		case 1:
			spec = rangeSpec{kind: 1, a: majors[rng.IntN(len(majors))], b: minors[rng.IntN(len(minors))]}
		default:
			lo := majors[rng.IntN(len(majors)-1)]
			hi := lo + 1 + rng.IntN(10)
			spec = rangeSpec{kind: 2, a: lo, b: hi}
		}
		rangeExpr := spec.expr()

		wantOK := false
		var wantTriple [3]int
		wantName := ""
		for j, tr := range triples {
			if !spec.matches(tr) {
				continue
			}
			if !wantOK {
				wantOK = true
				wantTriple = tr
				wantName = tags[j].Name
				continue
			}
			cmp := compareTripleModel(tr, wantTriple)
			if cmp > 0 || (cmp == 0 && tags[j].Name > wantName) {
				wantTriple = tr
				wantName = tags[j].Name
			}
		}

		best1, ok1, err1 := MaxSatisfying(tags, rangeExpr)
		if err1 != nil {
			t.Fatalf("case %d: MaxSatisfying(%q) error: %v", i, rangeExpr, err1)
		}
		if ok1 != wantOK || (wantOK && best1.Name != wantName) {
			t.Fatalf("case %d: MaxSatisfying(%q) = (%v, %q), independent model wants (%v, %q)", i, rangeExpr, ok1, best1.Name, wantOK, wantName)
		}

		shuffled := append([]TagInfo(nil), tags...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })

		best2, ok2, err2 := MaxSatisfying(shuffled, rangeExpr)
		if err2 != nil {
			t.Fatalf("case %d: MaxSatisfying(shuffled, %q) error: %v", i, rangeExpr, err2)
		}
		if ok1 != ok2 || (ok1 && best1.Name != best2.Name) {
			t.Fatalf("case %d: order invariance violated for range %q: (%v,%q) vs (%v,%q)", i, rangeExpr, ok1, best1.Name, ok2, best2.Name)
		}
	}
}

func TestBareVersionNeverRangeProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(55, 66))
	for i := 0; i < 200; i++ {
		major, minor, patch := pickComponent(rng), pickComponent(rng), pickComponent(rng)
		bare := fmt.Sprintf("%d.%d.%d", major, minor, patch)
		if IsSemverRange(bare) {
			t.Fatalf("IsSemverRange(%q) = true, want false for bare version", bare)
		}
		if IsSemverRange("v" + bare) {
			t.Fatalf("IsSemverRange(%q) = true, want false for v-prefixed bare version", "v"+bare)
		}
		if !IsSemverRange("^" + bare) {
			t.Fatalf("IsSemverRange(%q) = false, want true for caret range", "^"+bare)
		}
		if !IsSemverRange("~" + bare) {
			t.Fatalf("IsSemverRange(%q) = false, want true for tilde range", "~"+bare)
		}
	}
}
