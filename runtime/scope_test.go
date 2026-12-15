package runtime

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func zeroImage(n int) WireInfo {
	return WireInfo{sealed: true, ImplicitZeros: n, ImplicitSpans: []ImplicitSpan{{At: 0, Count: n}}}
}

func TestReceivedLogicalBudget(t *testing.T) {
	for _, nested := range []bool{false, true} {
		for _, extra := range []int{0, 1} {
			w := NewWriter()
			if err := w.WriteUint(5, 3); err != nil {
				t.Fatal(err)
			}
			start := maxBits - 10
			child := func() error {
				if err := w.WithWireValue(zeroImage(start), func() error { return w.WriteZeros(start) }); err != nil {
					return err
				}
				return w.WithWireValue(zeroImage(7+extra), func() error {
					if extra != 0 {
						t.Fatal("oversized child admitted")
					}
					return w.WriteZeros(7)
				})
			}
			var err error
			if nested {
				err = w.WithWireValue(zeroImage(maxBits-3), child)
			} else {
				err = child()
			}
			if (err == nil) != (extra == 0) || w.bounds != nil || w.bits != 3 || w.virtual > maxBits-3 {
				t.Fatalf("nested=%t extra=%d: %v at %d+%d", nested, extra, err, w.bits, w.virtual)
			}
			if extra == 0 && (w.virtual != maxBits-3 || w.WriteZeros(1) == nil) {
				t.Fatal("ceiling not enforced")
			}
		}
	}
	w := NewWriter()
	stop := errors.New("stop")
	if err := w.WithWireValue(zeroImage(2), func() error {
		if err := w.WriteZeros(1); err != nil {
			return err
		}
		return stop
	}); !errors.Is(err, stop) || w.virtual != 1 {
		t.Fatal(err)
	}
	for _, n := range []int{math.MinInt, math.MaxInt, maxBits} {
		if err := w.WithWireValue(zeroImage(n), func() error { t.Fatal("invalid image admitted"); return nil }); err == nil {
			t.Fatal(n)
		}
	}
	r := NewReader([]byte{0})
	if err := r.PushLimit(0); err != nil {
		t.Fatal(err)
	}
	r.SetZeroExtension(true)
	if err := r.ExpectZeros(maxBits - 7); err != nil {
		t.Fatal(err)
	}
	if err := r.PopLimit(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadPadding(); err == nil || r.Position() != 0 {
		t.Fatal("padding escaped logical limit")
	}
}

func TestRootAndNestedLimits(t *testing.T) {
	r, err := NewReaderBits([]byte{0x1f}, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.PushLimit(2); err != nil {
		t.Fatal(err)
	}
	a := r.Fork()
	if err = a.PushLimit(1); err != nil {
		t.Fatal(err)
	}
	b := a.Fork()
	a.Discard()
	if _, err = b.ReadUint(1); err != nil {
		t.Fatal(err)
	}
	if err = b.PopLimit(); err != nil {
		t.Fatal(err)
	}
	r.Commit(b)
	if _, err = r.ReadUint(1); err != nil {
		t.Fatal(err)
	}
	if err = r.PopLimit(); err != nil || r.BoundedRemaining() != 1 {
		t.Fatal(err)
	}
	if _, err = r.ReadUint(1); err != nil {
		t.Fatal(err)
	}
	if r.PopLimit() == nil || r.Remaining() != 0 {
		t.Fatal("root widened")
	}
	w := NewWriter()
	for range 128 {
		if err = w.PushLimit(0); err != nil {
			t.Fatal(err)
		}
	}
	if w.PushLimit(0) == nil {
		t.Fatal("unchecked depth")
	}
	if _, err = w.Bytes(); err == nil {
		t.Fatal("finalized open scope")
	}
	if _, err = w.FinishBits(BitString{}); err == nil {
		t.Fatal("finished open scope")
	}
	for range 128 {
		if err = w.PopLimit(); err != nil {
			t.Fatal(err)
		}
	}
	if w.PopLimit() == nil {
		t.Fatal("unmatched pop")
	}
}

func TestSnapshotAndTailContent(t *testing.T) {
	r := NewReader([]byte{0xff})
	r.RecordSpareCount("p", 1)
	r.BeginTruncation("p")
	b, err := r.ReadSpare()
	if err != nil {
		t.Fatal(err)
	}
	b.Bytes[0] = 0
	if _, err = r.ReadPadding(); err != nil {
		t.Fatal(err)
	}
	s := r.Wire()
	s.Spare[0].Bytes[0] = 0
	s.Padding[0].Bytes[0] = 0
	s.SpareCounts["p"][0] = 9
	s.TruncatedAt["p"][0] = 9
	if got := r.Wire(); got.Spare[0].Bytes[0] != 128 || got.Padding[0].Bytes[0] != 254 || got.SpareCounts["p"][0] != 1 || got.TruncatedAt["p"][0] != -1 {
		t.Fatal("wire aliases reader")
	}
	raw := BitString{[]byte{0}, 2}
	bad := BitString{[]byte{0x80}, 1}
	if _, err := SealBits(0, raw, 1, bad, WireInfo{}); err == nil {
		t.Fatal("wrong raw suffix")
	}
	tail := BitString{[]byte{0x7f}, 1}
	sealed, err := SealBits(0, raw, 1, tail, WireInfo{})
	if err != nil {
		t.Fatal(err)
	}
	w := NewWriter()
	w.WithWire(sealed)
	sealed.Tail.Bytes[0] = 0xff
	if err = w.WriteUint(0, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = w.FinishBits(bad); err == nil {
		t.Fatal("wrong replay suffix")
	}
	if _, err = w.FinishBits(tail); err != nil {
		t.Fatal(err)
	}
	w.WithWire(WireInfo{})
	w.WithWire(WireInfo{})
	if _, err = w.FinishBits(BitString{}); err == nil {
		t.Fatal("installation erased prior failure")
	}
}

func TestAbsoluteOriginsAndInference(t *testing.T) {
	for phase := range 8 {
		input := make([]byte, 10)
		input[9] = 0x80
		r, err := NewReaderBitsAt(input, 73, phase, nil)
		if err != nil {
			t.Fatal(err)
		}
		if &r.data[0] != &input[0] {
			t.Fatal("repositioned storage")
		}
		if err = r.PushLimit(72); err != nil {
			t.Fatal(err)
		}
		if err = r.ExpectZeros(72); err != nil {
			t.Fatal(err)
		}
		r.SetZeroExtension(true)
		want, _ := LHBit('L', phase+72)
		if v, e := r.LHBit('L'); e != nil || v != want {
			t.Fatal(phase, e)
		}
		if _, err = r.ReadUint(1); err != nil {
			t.Fatal(err)
		}
		if err = r.PopLimit(); err != nil {
			t.Fatal(err)
		}
		if !r.Matches("1") || r.AllRemainingZero() {
			t.Fatal("resumed position")
		}
		if v, e := r.ReadReceivedUint(1); e != nil || v != 1 || r.Position() != phase+73 {
			t.Fatal(phase, e)
		}
		if _, e := r.LHBit('L'); !errors.Is(e, ErrLHPositionUndefined) {
			t.Fatal("later inferred phase", e)
		}
	}
}

func TestDiagnosticBranchModel(t *testing.T) {
	var c Collector
	opts := DecodeOptions{Collector: &c, Limits: Limits{MaxBits: 8, MaxDepth: 2, MaxWork: 4}, Diagnostics: DiagnosticOptions{Receiver: true, MaxEvents: 2, MaxWork: 4, MaxPathBytes: 96}}
	r, err := NewReaderWithOptions([]byte{0xff}, 8, opts)
	if err != nil {
		t.Fatal(err)
	}
	a := r.Fork()
	if _, err = a.ReadUint(1); err != nil {
		t.Fatal(err)
	}
	if err = a.EnterIndex("items", 4); err != nil {
		t.Fatal(err)
	}
	emit := func(branch *Reader, n uint64) {
		t.Helper()
		if err := branch.Observe(0, 1, n, Source{}, "v"); err != nil {
			t.Fatal(err)
		}
	}
	emit(a, 1)
	b, sibling := a.Fork(), a.Fork()
	a.Discard()
	sibling.LeaveIndex()
	emit(sibling, 2)
	emit(b, 3)
	emit(b, 4)
	sibling.Discard()
	r.Commit(b)
	emit(r, 5)
	if _, err = r.ReadUint(8); err == nil {
		t.Fatal("expected truncated suffix")
	}
	rep := c.TakeReport()
	if rep.Complete() || rep.Dropped != 2 || len(rep.Observations) != 2 || rep.Observations[1].Value != 3 || rep.Observations[1].Location.Path != "items[4]/v" {
		t.Fatalf("%+v", rep)
	}
	if !c.TakeReport().Complete() {
		t.Fatal("collector was not reset")
	}
	if _, err = NewReaderWithOptions(nil, 0, DecodeOptions{Limits: Limits{MaxWork: -1}}); err == nil {
		t.Fatal("negative limits")
	}
	if _, err = NewWriterWithOptions(EncodeOptions{Limits: Limits{MaxDepth: 129}}); err == nil {
		t.Fatal("loosened depth")
	}
	w, err := NewWriterWithOptions(EncodeOptions{Limits: Limits{MaxBits: 7}})
	if err != nil || w.WriteZeros(7) != nil || w.WriteZeros(1) == nil {
		t.Fatal("writer ceiling", err)
	}
}

func TestRegionStructuralIdentity(t *testing.T) {
	site := testSite(Ignore, fillSource)
	r := NewReader([]byte{0xff})
	for _, part := range []string{"a/b", "Leaf"} {
		if err := r.Enter(part); err != nil {
			t.Fatal(err)
		}
	}
	region, err := r.ReadErrorRegion(site, 3)
	if err != nil {
		t.Fatal(err)
	}
	site.Components[0] = "changed"
	for _, mutate := range []func(*ErrorRegionSite){
		func(s *ErrorRegionSite) { s.Components[1] = "Other" },
		func(s *ErrorRegionSite) { s.Source.Table = "Other" },
		func(s *ErrorRegionSite) { s.Version = "2" },
		func(s *ErrorRegionSite) { s.Context = "context" },
		func(s *ErrorRegionSite) { s.Definition = "Other" },
		func(s *ErrorRegionSite) { s.Label = MessageEscape },
	} {
		other := testSite(Ignore, fillSource)
		mutate(&other)
		w := NewWriter()
		if err = w.Enter("a/b"); err != nil {
			t.Fatal(err)
		}
		if w.WriteErrorRegion(other, region) == nil {
			t.Fatalf("accepted foreign site %+v", other)
		}
	}
	w := NewWriter()
	if err = w.Enter("a"); err != nil {
		t.Fatal(err)
	}
	if err = w.Enter("b"); err != nil {
		t.Fatal(err)
	}
	if w.WriteErrorRegion(testSite(Ignore, fillSource), region) == nil {
		t.Fatal("slash collision")
	}
	if !reflect.DeepEqual(region.Site(), testSite(Ignore, fillSource)) {
		t.Fatal("site alias")
	}
}

func TestWidthAndSymbolErrors(t *testing.T) {
	r := NewReader(nil)
	for _, n := range []int{math.MinInt, -1, maxBits + 1, math.MaxInt} {
		_, a := r.ReadUint(n)
		_, b := r.ReadBitString(n)
		for _, err := range []error{a, b, r.PushLimit(n)} {
			var de *DecodeError
			if !errors.As(err, &de) || IsRegionSyntaxError(err) || n < 0 && de.Kind != InvalidSchema || n > 0 && de.Kind != Limit {
				t.Fatal(n, err)
			}
		}
	}
	w := NewWriter()
	if _, err := LHBit('L', -1); err == nil {
		t.Fatal("negative phase")
	}
	if w.WriteLiteral("01L?") == nil || w.Position() != 0 {
		t.Fatal("partial literal")
	}
	if IsReservedAlternative(r.Error(InvalidValue, "reserved CSN.1 alternative")) {
		t.Fatal("classified diagnostic text")
	}
	for _, n := range []int{0, 63, 64, 65} {
		err := w.WriteUint(0, n)
		if (err == nil) != (n <= 64) {
			t.Fatal(n, err)
		}
	}
}

func TestIndependentDiagnosticLimits(t *testing.T) {
	for _, tc := range []struct{ work, events, path, kept int }{{1, 8, 128, 1}, {8, 2, 128, 2}, {8, 8, 1, 0}} {
		var c Collector
		opts := DecodeOptions{Collector: &c, Diagnostics: DiagnosticOptions{Receiver: true, MaxWork: tc.work, MaxEvents: tc.events, MaxPathBytes: tc.path}}
		r, err := NewReaderWithOptions([]byte{0}, 8, opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = r.ReadUint(8); err != nil {
			t.Fatal(err)
		}
		r.SetZeroExtension(true)
		for i := range 4 {
			if err = r.Observe(i, 1, 0, Source{}, "x"); err != nil {
				t.Fatal(err)
			}
			if _, err = r.ReadUintWithFill(1, Source{}, "x"); err != nil {
				t.Fatal(err)
			}
		}
		a, b := c.TakeReport(), c.TakeReceiverReport()
		if len(a.Observations) != tc.kept || len(b.ZeroFill) != tc.kept || a.Dropped != uint64(4-tc.kept) || b.Dropped != a.Dropped || a.Complete() || b.Complete() {
			t.Fatal(tc, a, b)
		}
	}
}

func TestReceivedCompleteUnderCanonicalParent(t *testing.T) {
	child := Seal(0, []byte{0xff}, 8, BitString{}, WireInfo{Padding: []BitString{{Bytes: []byte{0xff}, BitLength: 8}}})
	for _, target := range []int{7, 8} {
		w := NewWriter()
		w.WithWire(WireInfo{canonical: true, targetSet: true, targetBits: target})
		err := w.WithCompleteWireValue(child, 8, func() error {
			if target < 8 || !w.Canonical() {
				t.Fatal("child escaped parent target")
			}
			return w.WritePadding()
		})
		if target < 8 {
			var bound *BoundError
			if !errors.As(err, &bound) || bound.Kind != CanonicalTarget {
				t.Fatal(err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := w.Bytes()
		if err != nil || len(got) != 1 || got[0] != 0x2b {
			t.Fatal(got, err)
		}
	}
}
