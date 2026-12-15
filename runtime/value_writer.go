package runtime

import "fmt"

// WithWireValue encodes one received value in the caller's writer, including
// its retained tail, and restores the containing wire state afterwards. The
// callback writes semantic fields through that same writer. Fresh values use
// the containing state directly. No intermediate byte encoding is constructed.
// TS 24.007 V20.0.0 §11.4.2 defines value-local received extent and inferred
// zeros; their offsets are translated once to the containing writer origin.
func (w *Writer) WithWireValue(wire WireInfo, encode func() error) error {
	if w == nil || encode == nil {
		return invalidValueWriter()
	}
	if w.stateErr != nil {
		return w.stateErr
	}
	if !wire.sealed || w.Canonical() {
		return encode()
	}
	return w.withReceivedWireValue(wire, encode)
}
func invalidValueWriter() error {
	return &OperationError{Operation: "encode", Kind: InvalidValue, Location: Location{BitOffset: -1}, Detail: "nil writer or value encoder"}
}

// Both counters remain absolute throughout every scope, including failures.
// Only span coordinates and comparisons to a child's virtual count are local.
func (w *Writer) withReceivedWireValue(wire WireInfo, encode func() error) error {
	position, err := w.logicalPosition()
	if err != nil {
		return err
	}
	remaining := w.limits.bits() - position
	if wire.TransmittedBits < 0 || wire.TransmittedBits > remaining || wire.BitsConsumed < 0 || wire.BitsConsumed > wire.TransmittedBits || wire.ImplicitZeros < 0 || wire.ImplicitZeros > remaining-wire.TransmittedBits {
		return w.operationFailure(fmt.Errorf("received value outside writer bit limit"), 0, Limit)
	}
	size := wire.TransmittedBits
	wire = wire.snapshot()
	wire.TransmittedBits += w.bits
	wire.BitsConsumed += w.bits
	for i, span := range wire.ImplicitSpans {
		if span.At < 0 || span.At > remaining || span.Count <= 0 || span.Count > remaining-span.At {
			return w.operationFailure(fmt.Errorf("inferred value span outside writer bit limit"), 0, Limit)
		}
		wire.ImplicitSpans[i].At += position
	}
	return w.scopedValue(wire, size, func() error {
		if err := encode(); err != nil {
			return err
		}
		if err := w.validateValueSemantic(false); err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
		return w.WriteBitString(wire.Tail, wire.Tail.BitLength)
	})
}

// The callback may nest limits, but cannot pop its enclosing value frame.
func (w *Writer) scopedValue(wire WireInfo, bits int, encode func() error) (err error) {
	old := *w
	if err = w.PushLimit(bits); err != nil {
		return err
	}
	w.scopeFloor = w.bounds
	defer func() {
		w.wire, w.installed, w.virtualBase = old.wire, old.installed, old.virtualBase
		w.spare, w.padding, w.terminal = old.spare, old.padding, old.terminal
		w.spareCountIndex, w.truncationIndex = old.spareCountIndex, old.truncationIndex
		w.allowZero, w.canonicalEnd = old.allowZero, old.canonicalEnd
		w.limit, w.bounded, w.bounds, w.boundDepth, w.scopeFloor = old.limit, old.bounded, old.bounds, old.boundDepth, old.scopeFloor
		w.implicitSpan = old.implicitSpan
		position, check := w.logicalPosition()
		if check != nil {
			if err == nil {
				err = check
			}
			return
		}
		for w.implicitSpan < len(w.wire.ImplicitSpans) {
			_, end, spanErr := w.currentImplicitSpan()
			if spanErr != nil || end > position {
				break
			}
			w.implicitSpan++
		}
	}()
	w.installWire(wire)
	if !wire.sealed {
		w.allowZero = false
	}
	if err = encode(); err != nil {
		return err
	}
	if w.stateErr != nil {
		return w.stateErr
	}
	if w.bounds != w.scopeFloor {
		return w.operationFailure(fmt.Errorf("unclosed child limit"), 0, InvalidValue)
	}
	w.scopeFloor = old.scopeFloor
	return w.PopLimit()
}
