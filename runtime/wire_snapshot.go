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
	// Batch the tiny payloads of spare and terminal records. Cap each
	// view so appending to one public record cannot overwrite its neighbor.
	size := 0
	for _, v := range records {
		if len(v.Bytes) > maxBits-size {
			// A caller can supply arbitrary records. Avoid overflowing the
			// combined allocation even for inconsistent wire state.
			for i := range out {
				out[i] = out[i].clone()
			}
			return out
		}
		size += len(v.Bytes)
	}
	data := make([]byte, size)
	for i, v := range records {
		if v.Bytes != nil {
			n := copy(data, v.Bytes)
			out[i].Bytes = data[:n:n]
			data = data[n:]
		}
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

// Keep only the records needed during decoding. Each spare is one bit or
// absent, so it needs no byte slice until a caller requests an owned WireInfo.
type readerWire struct {
	Spare                    []spareBit
	Padding, Terminal        []BitString
	TruncatedAt, SpareCounts map[string][]int
	ImplicitSpans            []ImplicitSpan
}

type spareBit struct {
	value    byte
	received bool
}

func spareRecords(bits []spareBit) []BitString {
	if len(bits) == 0 {
		return nil
	}
	out := make([]BitString, len(bits))
	data := make([]byte, len(bits))
	for i, bit := range bits {
		if bit.received {
			data[i] = bit.value
			out[i] = BitString{Bytes: data[i : i+1 : i+1], BitLength: 1}
		}
	}
	return out
}

func (wire *readerWire) clipRecords() {
	wire.Spare = slices.Clip(wire.Spare)
	wire.Padding = slices.Clip(wire.Padding)
	wire.Terminal = slices.Clip(wire.Terminal)
	wire.ImplicitSpans = slices.Clip(wire.ImplicitSpans)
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
