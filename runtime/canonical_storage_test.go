package runtime

import (
	"errors"
	"math"
	"testing"
)

func TestCanonicalPartialStorage(t *testing.T) {
	type record struct {
		Wire   WireInfo
		Fields []BitString
	}
	for rem := 1; rem < 8; rem++ {
		mask := byte(0xff << (8 - rem))
		in := &record{Fields: []BitString{{[]byte{0xa5, 0xff}, 8 + rem}}}
		out := &record{Fields: []BitString{{[]byte{0xa5, mask}, 8 + rem}}}
		if !SemanticallyEqual(in, out) {
			t.Fatal(rem)
		}
		_, err := CanonicalEncodeAtLength(in, 2, 1, 2, func(c *record) ([]byte, error) {
			if c == in || c.Fields[0].Bytes[1] != mask || !c.Wire.targetSet || c.Wire.targetBits != 16 {
				t.Fatalf("target copy %+v", c)
			}
			return c.Fields[0].Bytes, nil
		}, func([]byte) (Decoded[*record], error) { return Decoded[*record]{Value: out}, nil }, nil)
		if err != nil || in.Fields[0].Bytes[1] != 255 || in.Wire.targetSet {
			t.Fatal(rem, err)
		}
		out.Fields[0].Bytes[1] ^= 128
		if SemanticallyEqual(in, out) {
			t.Fatal("ignored significant bit")
		}
		for _, n := range []int{1, 3} {
			b := BitString{make([]byte, n), 8 + rem}
			if SemanticallyEqual(b, b) || NewWriter().WriteBitString(b, b.BitLength) == nil {
				t.Fatal("invalid storage", rem, n)
			}
		}
	}
	s := make([]any, 1)
	m := map[string]any{"s": s}
	s[0] = m
	copyMap := Canonical(m)
	copyMap["s"].([]any)[0].(map[string]any)["a"] = true
	if copyMap["a"] != true || m["a"] != nil {
		t.Fatal("lost cycle or aliased input")
	}
}

func TestCanonicalExtentBeforeCallbacks(t *testing.T) {
	const limit = maxBits / 8
	for _, tc := range []struct {
		n, lo, hi int
		success   bool
	}{
		{math.MinInt, math.MinInt, 0, false}, {math.MaxInt, 0, 0, false}, {0, -1, 0, false}, {2, 2, 1, false}, {0, 0, 0, true},
		{limit, 0, limit, true}, {limit + 1, 0, 0, false}, {1, 0, limit + 1, false}, {0, 0, -1, false},
	} {
		calls := 0
		_, err := canonicalEncodeAtLength(tc.n, tc.lo, tc.hi, func(bits int) ([]byte, error) {
			calls++
			if !tc.success || bits != tc.n*8 {
				t.Fatalf("invalid extent reached callback %+v", tc)
			}
			return make([]byte, tc.n), nil
		}, func([]byte) error { calls++; return nil })
		var extent *ExtentError
		if tc.success && (err != nil || calls != 2) || !tc.success && (calls != 0 || !errors.As(err, &extent)) {
			t.Fatal(tc, calls, err)
		}
	}
}

func TestExpressionContextOwnsFunction(t *testing.T) {
	_, _, q := sourceFunctions(t)
	f, err := NewExpressionFunction("q", Source{Standard: "TS 44.018", Version: "19.0.0", Clause: "9.1.54", Table: "9.1.54.1b"}, "", [][]uint64{q})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := NewExpressionContext([]*ExpressionFunction{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	*f = ExpressionFunction{}
	q[1] = 0
	if got, e := NewReader(nil).EvalWithContext("q(1)", ctx); got != 9 || e != nil {
		t.Fatal(got, e)
	}
}
