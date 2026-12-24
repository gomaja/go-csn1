package classmark

import (
	"bytes"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
)

// TS 24.008 §10.5.1.6 fixes Classmark 2 at three octets. Mutating
// the returned fourth octet must leave the replay copy intact.
func TestClassmark2TailOwnership(t *testing.T) {
	d, err := Lookup("Mobile Station Classmark 2 value part")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte{0x20, 0, 0, 0x2b}
	for name, decode := range map[string]func() (any, error){
		"Decode":     func() (any, error) { return d.Decode(raw) },
		"DecodeBits": func() (any, error) { return d.DecodeBits(raw, 32) },
		"DecodeFrom": func() (any, error) {
			r, err := runtime.NewReaderBits(raw, 32, nil)
			if err != nil {
				return nil, err
			}
			return d.DecodeFrom(r)
		},
		"DecodeWithCollector": func() (any, error) { return d.DecodeWithCollector(raw, &runtime.Collector{}) },
	} {
		t.Run(name, func(t *testing.T) {
			value, err := decode()
			if err != nil {
				t.Fatal(err)
			}
			got := value.(runtime.Decoded[Classmark2ValuePart])
			if got.BitsConsumed != 24 || got.Tail.BitLength != 8 || !bytes.Equal(got.Tail.Bytes, raw[3:]) {
				t.Fatalf("consumed %d bits, tail %+v", got.BitsConsumed, got.Tail)
			}
			got.Tail.Bytes[0] ^= 0xff
			out, err := d.Encode(got)
			if err != nil || !bytes.Equal(out, raw) || !bytes.Equal(got.Value.Wire.Tail.Bytes, []byte{0x2b}) {
				t.Fatalf("wire tail %+v, replay %x, %v", got.Value.Wire.Tail, out, err)
			}
		})
	}
}

func TestClassmark2SingleSnapshot(t *testing.T) {
	raw := []byte{0x20, 0, 0}
	got := testing.AllocsPerRun(100, func() {
		if _, err := DecodeClassmark2ValuePart(raw); err != nil {
			t.Fatal(err)
		}
	})
	// Match the four spare bits in TS 24.008 §10.5.1.6, figure 10.5.6,
	// and seal once so the bound follows the runtime's storage costs.
	bound := testing.AllocsPerRun(100, func() {
		r := runtime.NewReader(raw)
		for _, skip := range []int{0, 7, 8, 5} {
			if _, err := r.ReadUint(skip); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ReadSpare(); err != nil {
				t.Fatal(err)
			}
		}
		_ = r.Seal(raw, 24, runtime.BitString{})
	})
	t.Logf("allocations per decode %g, single snapshot bound %g", got, bound)
	if got > bound {
		t.Fatalf("Classmark 2 decode allocated %g times, want at most %g", got, bound)
	}
}
