package marketplace

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func encodeTimes(marker string, k int) string {
	s := marker
	for i := 0; i < k; i++ {
		s = strings.ReplaceAll(s, "%", "%25")
		s = strings.ReplaceAll(s, ".", "%2e")
		s = strings.ReplaceAll(s, "~", "%7e")
	}
	return s
}

func TestSegmentTraversalRejectedAtAnyDepthProperty(t *testing.T) {
	markers := []string{".", "..", "~"}
	rng := rand.New(rand.NewPCG(3, 30))
	for i := 0; i < 400; i++ {
		k := rng.IntN(8)
		hostile := encodeTimes(markers[rng.IntN(len(markers))], k)
		if err := validateSourcePathSegment(hostile, "ctx"); err == nil {
			t.Fatalf("case %d: validateSourcePathSegment(%q) accepted traversal marker at depth %d", i, hostile, k)
		}
		benign := string([]byte{byte('a' + rng.IntN(26)), byte('0' + rng.IntN(10))})
		if err := validateSourcePathSegment(encodeTimes(benign, k), "ctx"); err != nil {
			t.Fatalf("case %d: validateSourcePathSegment(%q) rejected benign segment at depth %d: %v", i, benign, k, err)
		}
	}
}
