package runtime

import (
	"bytes"
	"testing"
)

// TS 44.060 V19.0.0 §§11.1.2–11.1.3: error labels are applied by
// receivers to received bits. A sender cannot fabricate or edit such a region.
func TestErrorRegionProvenance(t *testing.T) {
	fabricated := ErrorRegion{Label: Ignore, Location: Location{Width: 2}, Bits: BitString{Bytes: []byte{0x80}, BitLength: 2}}
	if err := NewWriter().WriteErrorRegion((fabricated).Site(), fabricated); err == nil {
		t.Error("fabricated region accepted")
	}
	edits := []struct {
		name string
		edit func(*ErrorRegion)
	}{
		{"label", func(v *ErrorRegion) { v.Label = MessageEscape }},
		{"offset", func(v *ErrorRegion) { v.Location.BitOffset++ }},
		{"path", func(v *ErrorRegion) { v.Location.Path += "/changed" }},
		{"width", func(v *ErrorRegion) { v.Location.Width++ }},
		{"standard", func(v *ErrorRegion) { v.Location.Source.Standard += " changed" }},
		{"version", func(v *ErrorRegion) { v.Location.Source.Version += " changed" }},
		{"clause", func(v *ErrorRegion) { v.Location.Source.Clause += " changed" }},
		{"table", func(v *ErrorRegion) { v.Location.Source.Table += " changed" }},
		{"bits", func(v *ErrorRegion) { v.Bits.Bytes[0] ^= 0x80 }},
		{"length", func(v *ErrorRegion) { v.Bits.BitLength--; v.Location.Width-- }},
	}
	for _, tc := range edits {
		t.Run(tc.name, func(t *testing.T) {
			r := NewReader([]byte{0xa5})
			v, err := r.ReadErrorRegion(testSite(Ignore, fillSource), -1)
			if err != nil {
				t.Fatal(err)
			}
			w := NewWriter()
			if err = w.WriteErrorRegion((v).Site(), v); err != nil {
				t.Fatal(err)
			}
			out, err := w.Bytes()
			if err != nil || !bytes.Equal(out, []byte{0xa5}) {
				t.Fatalf("replay %v", err)
			}
			tc.edit(&v)
			if err := NewWriter().WriteErrorRegion((v).Site(), v); err == nil {
				t.Fatal("edited receiver region accepted")
			}
		})
	}
}

func TestErrorRegionEmptyReceiptAndCopies(t *testing.T) {
	r := NewReader(nil)
	v, err := r.ReadErrorRegion(testSite(Ignore, fillSource), 0)
	if err != nil {
		t.Fatal(err)
	}
	copy := v
	if err := NewWriter().WriteErrorRegion((copy).Site(), copy); err != nil {
		t.Fatal("received empty region", err)
	}
	fresh := ErrorRegion{Label: v.Label, Location: v.Location, Bits: v.Bits}
	if err := NewWriter().WriteErrorRegion((fresh).Site(), fresh); err == nil {
		t.Fatal("copied public fields fabricated provenance")
	}
	w := NewWriter()
	w.WithWire(WireInfo{canonical: true})
	if err := w.WriteErrorRegion((v).Site(), v); err == nil {
		t.Fatal("canonical sender retained region")
	}
}

func FuzzErrorRegionProvenance(f *testing.F) {
	f.Add([]byte{0x2b}, uint8(0))
	f.Add([]byte{}, uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, index uint8) {
		if len(data) > 4096 {
			return
		}
		r := NewReader(data)
		v, err := r.ReadErrorRegion(testSite(Ignore, Source{}), -1)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWriter()
		if err = w.WriteErrorRegion((v).Site(), v); err != nil {
			t.Fatal(err)
		}
		out, err := w.Bytes()
		if err != nil || !bytes.Equal(out, data) {
			t.Fatalf("received replay %v", err)
		}
		if len(v.Bits.Bytes) > 0 {
			v.Bits.Bytes[int(index)%len(v.Bits.Bytes)] ^= 1
			if err := NewWriter().WriteErrorRegion((v).Site(), v); err == nil {
				t.Fatal("mutated receiver bits accepted")
			}
		}
	})
}

var regionStorageSink ErrorRegion

// The immutable receipt owns only a linear amount of data. Keep the input
// outside the measured operation and include the reader and owned public bits.
func TestErrorRegionReceiptStorageGrowth(t *testing.T) {
	for _, size := range []int{32, 1024, 32768} {
		input := make([]byte, size)
		result := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				region, err := NewReader(input).ReadErrorRegion(testSite(Ignore, Source{}), -1)
				if err != nil {
					b.Fatal(err)
				}
				regionStorageSink = region
			}
		})
		if result.N == 0 {
			t.Fatal("receipt allocation probe did not run")
		}
		if got, limit := result.AllocedBytesPerOp(), int64(3*size+2048); got > limit {
			t.Fatalf("%d input octets: receipt capture used %d B/op, limit %d", size, got, limit)
		}
		t.Logf("%d input octets: %d B/op, %d allocs/op", size, result.AllocedBytesPerOp(), result.AllocsPerOp())
	}
}

func testSite(label ErrorLabel, source Source) ErrorRegionSite {
	if source == (Source{}) {
		source = fillSource
	}
	return ErrorRegionSite{Standard: source.Standard, Version: source.Version, Clause: source.Clause, Definition: "Message", Source: source, Components: []string{"Body", "Field"}, Label: label}
}
