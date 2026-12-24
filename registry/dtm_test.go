package registry

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
	"github.com/gomaja/go-csn1/ts24008/classmark"
	"github.com/gomaja/go-csn1/ts24008/msrac"
	"github.com/gomaja/go-csn1/ts36331/uecapability"
)

// TS 24.008 V20.2.0 §§10.5.1.7 and 10.5.5.12a use the same DTM class
// tables. TS 36.331 V19.5.0 UE-CapabilityRAT-ContainerList carries the
// Classmark 3 after a Classmark 2 TLV and the MS RA capability directly.
func TestDTMCanonicalAndReplay(t *testing.T) {
	for _, tc := range []struct{ name, cm, ra, refusal string }{
		{"high 32 with class 11", "000003c0800280", "05e0107800800500", ""},
		{"high 32 with class 9", "00000340800280", "05e0106800800500", "incompatible DTM GPRS multislot classes"},
		{"missing base", "000000080028", "05601000080050", "DTM multislot class requires a base class"},
		{"extended 10", "0000034140", "040010680280", ""},
		{"unused extension", "000003c140", "040010780280", "incompatible DTM GPRS multislot classes"},
		{"single slot absent", "0000030140", "040010600280", "extended DTM multislot class requires Single Slot DTM"},
		{"missing EGPRS base", "000003c0800298", "0640107800800560", "DTM EGPRS high multislot class requires a base class"},
		{"incompatible EGPRS", "000003f82000a600", "0680107f00200158", "incompatible DTM EGPRS multislot classes"},
		{"high and extended", "0001007e08c0014c", "0700107e008a001580", ""},
		// TS 24.008 §10.5.1.7 requires the struct even for downlink only.
		// §10.5.5.12a leaves the MS RAC uplink power capability optional.
		{"high and extended without 8-PSK", "000003f046000a60", "", "ECSD or DTM EGPRS requires the 8-PSK struct"},
		{"mismatched EGPRS extension", "000003f042000a60", "0700107e0082001580", "incompatible DTM EGPRS multislot classes"},

		// In Content, omission inherits the earlier Multislot capability.
		// An explicit group without a DTM base clears it for the next entry.
		{"inherited class 11", "", "0260107a294000040028", ""},
		{"inherited class 9", "", "0260106a294000040028", "incompatible DTM GPRS multislot classes"},
		{"reset before inheritance", "", "0260107a23c0204d280000800500", "DTM multislot class requires a base class"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.cm != "" {
				checkDTM(t, tc.cm, tc.refusal, classmark.DecodeClassmark3ValuePart, classmark.EncodeClassmark3ValuePart, classmark.EncodeClassmark3ValuePartCanonical, classmark.EncodeClassmark3ValuePartCanonicalAtLength)
				checkDTM(t, "3303200000"+tc.cm, tc.refusal, uecapability.DecodeGERANCS, uecapability.EncodeGERANCS, uecapability.EncodeGERANCSCanonical, uecapability.EncodeGERANCSCanonicalAtLength)
			}
			if tc.ra != "" {
				checkDTM(t, tc.ra, tc.refusal, msrac.DecodeMSRACapabilityValuePart, msrac.EncodeMSRACapabilityValuePart, msrac.EncodeMSRACapabilityValuePartCanonical, msrac.EncodeMSRACapabilityValuePartCanonicalAtLength)
				checkDTM(t, tc.ra, tc.refusal, uecapability.DecodeGERANPS, uecapability.EncodeGERANPS, uecapability.EncodeGERANPSCanonical, uecapability.EncodeGERANPSCanonicalAtLength)
			}
		})
	}
}

func checkDTM[T any](t *testing.T, wire, refusal string, decode func([]byte) (runtime.Decoded[T], error), replay, canonical func(T) ([]byte, error), atLength func(T, int) ([]byte, error)) {
	t.Helper()
	raw, err := hex.DecodeString(wire)
	if err != nil {
		t.Fatal(err)
	}
	d, err := decode(raw)
	if err != nil {
		t.Fatalf("%T decode: %v", d.Value, err)
	}
	for name, encode := range map[string]func(T) ([]byte, error){
		"canonical": canonical,
		"at length": func(v T) ([]byte, error) { return atLength(v, len(raw)) },
	} {
		out, err := encode(d.Value)
		if refusal == "" {
			if err != nil || !bytes.Equal(out, raw) {
				t.Errorf("%T %s: %x, %v, want %s", d.Value, name, out, err, wire)
			}
		} else if err == nil || !canonicalCapabilityReservation(err) || !strings.HasSuffix(err.Error(), refusal) {
			t.Errorf("%T %s: got %v, want %q", d.Value, name, err, refusal)
		}
	}
	if out, err := replay(d.Value); err != nil || !bytes.Equal(out, raw) {
		t.Errorf("%T replay: %x, %v, want %s", d.Value, out, err, wire)
	}
}
