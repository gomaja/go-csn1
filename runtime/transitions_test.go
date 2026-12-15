package runtime

import (
	"bytes"
	"slices"
	"testing"
)

func FuzzBoundTransitions(f *testing.F) {
	f.Add([]byte{0, 3, 4, 1, 1, 2, 0, 9, 1, 2, 5, 6})
	f.Add([]byte{0, 0, 0, 4, 5, 3, 2, 2, 2, 6})
	f.Fuzz(func(t *testing.T, ops []byte) {
		r, err := NewReaderBits(make([]byte, 4), 29, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWriter()
		ends := []int{29}
		pos, virtual := 0, 0
		for _, op := range ops[:min(len(ops), 256)] {
			end := ends[len(ends)-1]
			switch op % 7 {
			case 0:
				n := int(op / 7)
				ok := n <= end-pos && len(ends) <= 128
				if (r.PushLimit(n) == nil) != ok {
					t.Fatal("reader push", n)
				}
				if len(ends) > 1 || n <= end-pos {
					if (w.PushLimit(n) == nil) != ok {
						t.Fatal("writer push", n)
					}
				}
				if ok {
					ends = append(ends, pos+n)
				}
			case 1:
				ok := pos == end && len(ends) > 1
				if (r.PopLimit() == nil) != ok || (w.PopLimit() == nil) != ok {
					t.Fatal("pop", ends)
				}
				if ok {
					ends = ends[:len(ends)-1]
				}
			case 2, 3, 4, 5:
				a := r.Fork()
				a.SetZeroExtension(true)
				b := a.Fork()
				a.Discard()
				if _, err := b.ReadUint(1); err != nil {
					t.Fatal(err)
				}
				if op%7 == 3 {
					b.Discard()
					break
				}
				r.Commit(b)
				if pos == end {
					virtual++
				} else {
					pos++
					if err := w.WriteUint(0, 1); err != nil {
						t.Fatal(err)
					}
				}
			case 6:
				image, err := w.FinishBits(BitString{})
				if (err == nil) != (len(ends) == 1) || err == nil && image.BitLength != pos {
					t.Fatal("finish", image, err)
				}
			}
			remaining := ends[len(ends)-1] - pos
			if r.Position() != pos || r.VirtualBits() != virtual || r.BoundedRemaining() != remaining || w.Position() != pos || len(ends) > 1 && w.RemainingLimit() != remaining {
				t.Fatalf("position %d + %d, ends %v", pos, virtual, ends)
			}
		}
	})
}

func FuzzObservationHistory(f *testing.F) {
	f.Add([]byte{1, 0, 1, 0, 2, 0, 3, 4, 1, 1, 2, 0, 3, 4})
	f.Add(bytes.Repeat([]byte{0, 1, 0, 3, 0, 2}, 10))
	f.Fuzz(func(t *testing.T, ops []byte) {
		var c Collector
		r, err := NewReaderWithOptions([]byte{0xff}, 8, DecodeOptions{Collector: &c, Diagnostics: DiagnosticOptions{MaxWork: 7, MaxEvents: 4, MaxPathBytes: 10}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = r.ReadUint(1); err != nil {
			t.Fatal(err)
		}
		type branch struct {
			r       *Reader
			values  []uint64
			dropped uint64
		}
		states := []branch{{r: r}}
		work, path := 0, 0
		for i, op := range ops[:min(len(ops), 128)] {
			k := int(op/5) % len(states)
			b := &states[k]
			switch op % 5 {
			case 0, 4:
				if err := b.r.Observe(0, 1, uint64(i), Source{}, "x"); err != nil {
					t.Fatal(err)
				}
				work++
				if work > 7 || len(b.values) >= 4 || path+2 > 10 {
					b.dropped++
				} else {
					b.values = append(b.values, uint64(i))
					path += 2
				}
			case 1:
				states = append(states, branch{b.r.Fork(), slices.Clone(b.values), b.dropped})
			case 2:
				if k != 0 {
					b.r.Discard()
					states = slices.Delete(states, k, k+1)
				}
			case 3:
				r.Commit(b.r)
				states[0] = branch{r, slices.Clone(b.values), b.dropped}
			}
		}
		got := c.TakeReport()
		want := states[0]
		if got.Dropped != want.dropped || len(got.Observations) != len(want.values) {
			t.Fatalf("got %+v want %+v", got, want)
		}
		for i, v := range got.Observations {
			if v.Value != want.values[i] {
				t.Fatalf("observation %d: %v", i, v)
			}
		}
	})
}

func TestRepeatedCompleteLayout(t *testing.T) {
	raw := BitString{[]byte{0xba}, 8}
	r := NewReader(raw.Bytes)
	if err := r.PushLimit(5); err != nil {
		t.Fatal(err)
	}
	slot := r.BeginTruncation("record")
	r.RecordTruncation("record", slot, 2)
	r.RecordSpareCount("record", 1)
	if _, err := r.ReadSpare(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadPadding(); err != nil {
		t.Fatal(err)
	}
	if err := r.PopLimit(); err != nil {
		t.Fatal(err)
	}
	wire, err := SealBits(0, raw, 5, r.Tail(), r.Wire())
	if err != nil {
		t.Fatal(err)
	}
	w := NewWriter()
	if err = w.PushLimit(16); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		err = w.WithCompleteWireValue(wire, 8, func() error {
			if n, ok := w.Truncation("record"); !ok || n != 2 {
				t.Fatal("truncation")
			}
			if n, ok := w.SpareCount("record"); !ok || n != 1 {
				t.Fatal("spares")
			}
			if e := w.WriteSpare(); e != nil {
				return e
			}
			return w.WritePadding()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = w.PopLimit(); err != nil {
		t.Fatal(err)
	}
	if out, e := w.Bytes(); e != nil || !bytes.Equal(out, []byte{0xba, 0xba}) {
		t.Fatal(out, e)
	}
}
