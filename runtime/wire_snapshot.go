package runtime

import (
	"bytes"
	"slices"
)

func (v BitString) valid() bool {
	return v.BitLength >= 0 && v.BitLength <= maxBits && len(v.Bytes) == (v.BitLength+7)/8
}

func (v BitString) clone() BitString {
	v.Bytes = slices.Clone(v.Bytes)
	return v
}

func sameBits(a, b BitString) bool {
	if !a.valid() || !b.valid() || a.BitLength != b.BitLength {
		return false
	}
	n := a.BitLength / 8
	if !bytes.Equal(a.Bytes[:n], b.Bytes[:n]) {
		return false
	}
	return a.BitLength%8 == 0 || (a.Bytes[n]^b.Bytes[n])>>(8-a.BitLength%8) == 0
}

func cloneRecords(records []BitString) []BitString {
	out := slices.Clone(records)
	for i := range out {
		out[i] = out[i].clone()
	}
	return out
}

func cloneCounts(counts map[string][]int) map[string][]int {
	if counts == nil {
		return nil
	}
	out := make(map[string][]int, len(counts))
	for k, v := range counts {
		out[k] = slices.Clone(v)
	}
	return out
}

func (wire WireInfo) snapshot() WireInfo {
	wire.Tail = wire.Tail.clone()
	wire.Spare = cloneRecords(wire.Spare)
	wire.Padding = cloneRecords(wire.Padding)
	wire.Terminal = cloneRecords(wire.Terminal)
	wire.ImplicitSpans = slices.Clone(wire.ImplicitSpans)
	wire.TruncatedAt = cloneCounts(wire.TruncatedAt)
	wire.SpareCounts = cloneCounts(wire.SpareCounts)
	return wire
}

func sealExtent(bits, consumed int, tail BitString, wire WireInfo) (WireInfo, error) {
	if bits < 0 || bits > maxBits || consumed < 0 || consumed > bits || !tail.valid() || tail.BitLength != bits-consumed || wire.ImplicitZeros < 0 || wire.ImplicitZeros > maxBits-bits {
		return WireInfo{}, &DecodeError{Kind: InvalidValue, Detail: "inconsistent received bit boundary or tail"}
	}
	wire.BitsConsumed, wire.TransmittedBits, wire.Tail, wire.sealed = consumed, bits, tail, true
	return wire, nil
}
