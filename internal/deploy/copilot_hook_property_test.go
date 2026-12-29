package deploy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func randomHookNumber(rng *rand.Rand) string {
	switch rng.IntN(6) {
	case 0:
		digits := 15 + rng.IntN(15)
		var b strings.Builder
		if rng.IntN(2) == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(byte('1' + rng.IntN(9)))
		for i := 1; i < digits; i++ {
			b.WriteByte(byte('0' + rng.IntN(10)))
		}
		if rng.IntN(2) == 0 {
			b.WriteByte('.')
			b.WriteByte(byte('0' + rng.IntN(10)))
		}
		return b.String()
	case 1:
		var b strings.Builder
		if rng.IntN(2) == 0 {
			b.WriteByte('-')
		}
		b.WriteString(strconv.Itoa(rng.IntN(100)))
		b.WriteByte('.')
		for i := 0; i < 1+rng.IntN(24); i++ {
			b.WriteByte(byte('0' + rng.IntN(10)))
		}
		return b.String()
	case 2:
		sign := ""
		if rng.IntN(2) == 0 {
			sign = "-"
		}
		expSign := "+"
		if rng.IntN(2) == 0 {
			expSign = "-"
		}
		exp := rng.IntN(450)
		return fmt.Sprintf("%s%d.%de%s%d", sign, 1+rng.IntN(9), rng.IntN(1000), expSign, exp)
	case 3:
		return []string{"-0", "-0.0", "0", "0.0", "9007199254740993.0", "-9007199254740993.0", "1.0000000000000001", "1e400", "1e-400"}[rng.IntN(9)]
	case 4:
		return fmt.Sprintf("%d", rng.Int64())
	default:
		return fmt.Sprintf("%d.%d", rng.IntN(10000), rng.IntN(10000))
	}
}

func collectRatNumbers(t *testing.T, raw []byte) []*big.Rat {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out []*big.Rat
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("decode %q: %v", raw, err)
		}
		num, ok := tok.(json.Number)
		if !ok {
			continue
		}
		r, ok := new(big.Rat).SetString(string(num))
		if !ok {
			t.Fatalf("parse number %q in %q", num, raw)
		}
		out = append(out, r)
	}
}

func TestCopilotHook_EveryNumberKeepsItsExactValue(t *testing.T) {
	rng := rand.New(rand.NewPCG(163, 20261229))
	for i := 0; i < 300; i++ {
		nums := make([]string, 1+rng.IntN(10))
		for j := range nums {
			nums[j] = randomHookNumber(rng)
		}
		timeout := randomHookNumber(rng)
		src := fmt.Sprintf(`{"hooks":{"PreToolUse":[{"matcher":"m","hooks":[{"type":"command","command":"echo x","timeout":%s}]}]},"nums":[%s]}`, timeout, strings.Join(nums, ","))
		out, err := copilotHookBytes([]byte(src), newHookRewriter("copilot", Primitive{}))
		if err != nil {
			t.Fatalf("case %d (%s): %v", i, src, err)
		}
		if !json.Valid(out) {
			t.Fatalf("case %d: invalid JSON output %q", i, out)
		}
		want := collectRatNumbers(t, []byte(src))
		want = append(want, big.NewRat(1, 1))
		got := collectRatNumbers(t, out)
		if len(got) != len(want) {
			t.Fatalf("case %d: number count %d, want %d\nsrc: %s\nout: %s", i, len(got), len(want), src, out)
		}
		for k := range want {
			if got[k].Cmp(want[k]) != 0 {
				t.Fatalf("case %d number %d: got %s, want %s\nsrc: %s\nout: %s", i, k, got[k].RatString(), want[k].RatString(), src, out)
			}
		}
	}
}
