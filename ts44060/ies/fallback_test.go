package ies

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
)

// gprsCellOptionsWithIgnored builds, bit by bit, a GPRS Cell Options IE
// with zero fields, no PAN group and an Extension Length covering the
// given ignored bits (TS 44.060 V19.0.0 §12.24).
func gprsCellOptionsWithIgnored(ignored runtime.BitString) []byte {
	bits := make([]byte, 0, 25+ignored.BitLength)
	bits = append(bits, make([]byte, 17)...) // NMO through BS_CV_MAX
	bits = append(bits, 0, 1)                // no PAN group, extension present
	for i := 5; i >= 0; i-- {
		bits = append(bits, byte(ignored.BitLength-1)>>uint(i)&1)
	}
	for i := range ignored.BitLength {
		bits = append(bits, ignored.Bytes[i/8]>>uint(7-i%8)&1)
	}
	out := make([]byte, (len(bits)+7)/8)
	for i, b := range bits {
		out[i/8] |= b << uint(7-i%8)
	}
	return out
}

// TS 44.060 §12.24. The seven extension bits form a known value.
// Exhausting a reader limit must never select the Ignored arm.
func TestGPRSCellOptionsExtensionLimits(t *testing.T) {
	raw := gprsCellOptionsWithIgnored(runtime.BitString{Bytes: []byte{0}, BitLength: 7})
	check := func(limits runtime.Limits, exhausted bool) {
		t.Helper()
		r, err := runtime.NewReaderWithOptions(raw, 32, runtime.DecodeOptions{Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		v, err := DecodeGPRSCellOptionsIEFrom(r)
		g := v.ExtensionLengthGroup
		if exhausted {
			if !runtime.IsLimitError(err) || g != nil && g.Content.Ignored != nil {
				t.Errorf("%+v: want limit error, got %+v, %v", limits, g, err)
			}
		} else if err != nil || g == nil || g.Content.Known == nil || g.Content.Ignored != nil || r.Position() != 32 {
			t.Errorf("%+v: want known extension at 32 bits, got %+v at %d, %v", limits, g, r.Position(), err)
		}
	}
	for work := 1; work <= 21; work++ {
		check(runtime.Limits{MaxWork: work}, work < 21)
	}
	for depth := 1; depth <= 5; depth++ {
		check(runtime.Limits{MaxDepth: depth}, depth < 5)
	}
}

// The decoder keeps extension bits as ignored only when Extension
// Information fails on them. The encoders accept an ignored value exactly
// when its bytes decode back to it. Recognized reserved values retain their
// source-table error; other known values return FallbackError.
func TestIgnoredExtensionBitsThatDecodeAsKnownAreRejected(t *testing.T) {
	rng := rand.New(rand.NewSource(1224))
	outcomes := map[bool]int{}
	reservedInputs := 0
	for range 4000 {
		n := 1 + rng.Intn(64)
		raw := make([]byte, (n+7)/8)
		rng.Read(raw)
		if n%8 != 0 {
			raw[len(raw)-1] &= byte(0xff << uint(8-n%8))
		}
		ignored := runtime.BitString{Bytes: raw, BitLength: n}
		wire := gprsCellOptionsWithIgnored(ignored)
		decoded, err := DecodeGPRSCellOptionsIE(wire)
		keepsIgnored := err == nil && decoded.Value.ExtensionLengthGroup != nil && decoded.Value.ExtensionLengthGroup.Content.Ignored != nil
		var de *runtime.DecodeError
		reserved := errors.As(err, &de) && de.Kind == runtime.ReservedAlternative && de.Detail == "value reserved by source table"
		if reserved {
			reservedInputs++
		}
		outcomes[keepsIgnored]++

		value := GPRSCellOptionsIE{ExtensionLengthGroup: &GPRSCellOptionsIEExtensionLengthGroup{
			ExtensionLength: uint8(n - 1),
			Content: GPRSCellOptionsIEExtensionLengthGroupExtensionInformationExtensionInformationFallback{
				Alternative: GPRSCellOptionsIEExtensionLengthGroupExtensionInformationExtensionInformationFallbackAlternativeIgnored,
				Ignored:     &ignored,
			},
		}}
		plain, plainErr := EncodeGPRSCellOptionsIE(value)
		canonical, canonicalErr := EncodeGPRSCellOptionsIECanonicalAtLength(value, len(wire))
		for name, result := range map[string]struct {
			encoded []byte
			err     error
		}{"plain": {plain, plainErr}, "canonical": {canonical, canonicalErr}} {
			if reserved {
				requireDelegatedValueError(t, result.err, runtime.ReservedAlternative)
				continue
			}
			if keepsIgnored {
				if result.err != nil || !bytes.Equal(result.encoded, wire) {
					t.Fatalf("%s %x: %x, %v; want the input", name, wire, result.encoded, result.err)
				}
				continue
			}
			var fallback *runtime.FallbackError
			if !errors.As(result.err, &fallback) || !errors.Is(result.err, runtime.ErrFallbackKnown) || fallback.Position != 25 {
				t.Fatalf("%s %x: %v; want FallbackError at bit 25", name, wire, result.err)
			}
		}
	}
	// Every non-reserved bit string is a complete or cut known description
	// (TS 44.060 V19.0.0 §§11.1.4.4, 12.24). Reserved values retain their
	// source-table error; a cut must not manufacture a raw fallback value.
	if outcomes[true] != 0 {
		t.Fatalf("%d source-valid extensions degraded to raw bits", outcomes[true])
	}
	if reservedInputs == 0 || outcomes[false] == reservedInputs {
		t.Fatalf("outcomes %v with %d reserved inputs do not cover known and reserved values", outcomes, reservedInputs)
	}
	t.Logf("kept as ignored %d, decoded through the known arm %d, reserved %d", outcomes[true], outcomes[false]-reservedInputs, reservedInputs)
}
