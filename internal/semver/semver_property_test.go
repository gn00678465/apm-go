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

func randomSemverString(rng *rand.Rand) string {
	major := rng.IntN(5)
	minor := rng.IntN(6)
	patch := rng.IntN(6)
	base := fmt.Sprintf("%d.%d.%d", major, minor, patch)
	switch rng.IntN(4) {
	case 1:
		base += fmt.Sprintf("-alpha.%d", rng.IntN(4))
	case 2:
		base += fmt.Sprintf("-beta.%d", rng.IntN(4))
	case 3:
		base += fmt.Sprintf("+build.%d", rng.IntN(4))
	}
	return base
}

func TestCompareVersionsTotalOrderProperty(t *testing.T) {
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
		ta := [3]int{rng.IntN(10), rng.IntN(10), rng.IntN(10)}
		tb := [3]int{rng.IntN(10), rng.IntN(10), rng.IntN(10)}
		sa := fmt.Sprintf("%d.%d.%d", ta[0], ta[1], ta[2])
		sb := fmt.Sprintf("%d.%d.%d", tb[0], tb[1], tb[2])
		want := compareTripleModel(ta, tb)
		got := signInt(CompareVersions(sa, sb))
		if got != want {
			t.Fatalf("tuple model mismatch for (%q, %q): got %d, want %d", sa, sb, got, want)
		}
	}
}

func TestMaxSatisfyingOrderInvarianceAndMaximalityProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(33, 44))
	for i := 0; i < 200; i++ {
		n := 1 + rng.IntN(15)
		tags := make([]TagInfo, n)
		for j := 0; j < n; j++ {
			prefix := "v"
			if rng.IntN(2) == 0 {
				prefix = ""
			}
			tags[j] = TagInfo{
				Name:   fmt.Sprintf("%s%d.%d.%d", prefix, rng.IntN(4), rng.IntN(5), rng.IntN(5)),
				Commit: fmt.Sprintf("%040x", j+1),
			}
		}

		var rangeExpr string
		switch rng.IntN(3) {
		case 0:
			rangeExpr = fmt.Sprintf("^%d.%d.0", rng.IntN(4), rng.IntN(4))
		case 1:
			rangeExpr = fmt.Sprintf("~%d.%d.0", rng.IntN(4), rng.IntN(4))
		default:
			rangeExpr = fmt.Sprintf(">=%d.0.0 <%d.0.0", rng.IntN(2), 2+rng.IntN(3))
		}

		best1, ok1, err1 := MaxSatisfying(tags, rangeExpr)
		if err1 != nil {
			t.Fatalf("MaxSatisfying(%q) error: %v", rangeExpr, err1)
		}

		shuffled := append([]TagInfo(nil), tags...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })

		best2, ok2, err2 := MaxSatisfying(shuffled, rangeExpr)
		if err2 != nil {
			t.Fatalf("MaxSatisfying(shuffled, %q) error: %v", rangeExpr, err2)
		}
		if ok1 != ok2 || (ok1 && best1.Name != best2.Name) {
			t.Fatalf("order invariance violated for range %q: (%v,%q) vs (%v,%q)", rangeExpr, ok1, best1.Name, ok2, best2.Name)
		}
		if !ok1 {
			continue
		}

		sat, err := Satisfies(StripVPrefix(best1.Name), rangeExpr)
		if err != nil || !sat {
			t.Fatalf("winner %q does not satisfy %q (err=%v)", best1.Name, rangeExpr, err)
		}
		for _, candidate := range tags {
			ok, err := Satisfies(StripVPrefix(candidate.Name), rangeExpr)
			if err != nil || !ok {
				continue
			}
			cmp := CompareVersions(StripVPrefix(candidate.Name), StripVPrefix(best1.Name))
			if cmp > 0 || (cmp == 0 && candidate.Name > best1.Name) {
				t.Fatalf("winner %q beaten by %q for range %q", best1.Name, candidate.Name, rangeExpr)
			}
		}
	}
}

func TestBareVersionNeverRangeProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(55, 66))
	for i := 0; i < 200; i++ {
		major, minor, patch := rng.IntN(10), rng.IntN(10), rng.IntN(10)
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
