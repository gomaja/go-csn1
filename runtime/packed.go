package runtime

// packedUint reads 1..64 received bits after the caller has checked both
// the enclosing extent and the logical bit limit. An unaligned 64-bit
// field can touch nine octets, so trim the first octet before shifting.
func packedUint(data []byte, start, width int) uint64 {
	i, phase := start/8, start%8
	take := min(8-phase, width)
	value := uint64(data[i] << phase >> (8 - take))
	width -= take
	for width >= 8 {
		i++
		value = value<<8 | uint64(data[i])
		width -= 8
	}
	if width != 0 {
		value = value<<width | uint64(data[i+1]>>(8-width))
	}
	return value
}

// Stay on the scalar path for any crossover. It owns error precedence,
// partial progress, and the transitions through receiver-inferred spans.
func (w *Writer) canWritePhysical(width int) bool {
	position, ok := combinedBits(w.bits, w.virtual, w.limits.bits())
	if !ok || width > w.limits.bits()-position {
		return false
	}
	if w.bounded && (w.limit < w.bits || width > w.limit-w.bits) {
		return false
	}
	if w.wire.canonical && w.wire.targetSet && (w.wire.targetBits < w.bits || width > w.wire.targetBits-w.bits) {
		return false
	}
	return !w.wire.sealed || w.implicitSpan >= len(w.wire.ImplicitSpans)
}

func (w *Writer) writePackedUint(value uint64, width int) {
	phase := w.bits % 8
	w.bits += width
	if phase != 0 {
		n := min(8-phase, width)
		width -= n
		w.bytes[len(w.bytes)-1] |= byte(value>>width) << (8 - phase - n)
	}
	for width >= 8 {
		width -= 8
		w.bytes = append(w.bytes, byte(value>>width))
	}
	if width != 0 {
		w.bytes = append(w.bytes, byte(value<<(8-width)))
	}
}

func (w *Writer) writePackedBytes(src []byte, width int) {
	start, phase := w.bits/8, w.bits%8
	w.bits += width
	if phase == 0 {
		w.bytes = append(w.bytes, src...)
	} else {
		n := (w.bits+7)/8 - len(w.bytes)
		w.bytes = append(w.bytes, make([]byte, n)...)
		dst := w.bytes[start:]
		for i, b := range src {
			dst[i] |= b >> phase
			if i+1 < len(dst) {
				dst[i+1] = b << (8 - phase)
			}
		}
	}
	if rem := w.bits % 8; rem != 0 {
		w.bytes[len(w.bytes)-1] &= 0xff << (8 - rem)
	}
}
