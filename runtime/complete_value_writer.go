package runtime

import "fmt"

// WithCompleteWireValue encodes an independently complete value. A received
// value replays its own extent through WithWireValue. A fresh value must fill bits
// with transmitted bits using its own layout state, while retaining the caller's
// physical bound and canonical target. Its explicit CanonicalTo target, if
// present, must equal bits. Parent layout state is restored on success or error.
// Ordinary nested components continue to use WithWireValue and inherit layout.
// TS 44.006 V19.0.0 §§5.2, 6.4a, 8.8.3 require the complete SACCH Bter
// carrier to contain all N201 octets, independently of a received parent image.
func (w *Writer) WithCompleteWireValue(wire WireInfo, bits int, encode func() error) error {
	if w == nil || encode == nil {
		return invalidValueWriter()
	}
	if w.stateErr != nil {
		return w.stateErr
	}
	if bits < 0 || bits > w.limits.bits() || wire.targetSet && wire.targetBits != bits || wire.sealed && wire.TransmittedBits != bits {
		return w.operationFailure(fmt.Errorf("complete value requires extent %d bits", bits), 0, InvalidValue)
	}
	if w.wire.canonical && w.wire.targetSet && (w.bits > w.wire.targetBits || bits > w.wire.targetBits-w.bits) {
		return w.operationFailure(w.boundError(CanonicalTarget, w.wire.targetBits, "", "complete value exceeds the canonical target"), 0, InvalidValue)
	}
	if wire.sealed && !w.Canonical() {
		return w.withReceivedWireValue(wire, encode)
	}
	if w.Canonical() {
		wire = WireInfo{canonical: true, targetSet: true, targetBits: bits, rawErrors: w.wire.rawErrors}
	}
	if wire.targetSet {
		if bits > w.limits.bits()-w.bits {
			return w.operationFailure(fmt.Errorf("complete target exceeds bit limit"), 0, Limit)
		}
		wire.targetBits += w.bits
	}
	return w.scopedValue(wire.snapshot(), bits, func() error {
		if err := encode(); err != nil {
			return err
		}
		if w.virtual != w.virtualBase {
			return w.operationFailure(fmt.Errorf("complete value contains inferred rather than transmitted bits"), 0, InvalidValue)
		}
		return nil
	})
}
