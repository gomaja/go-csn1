package runtime

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// WireInfo retains non-semantic received bits and the actual truncation point.
// TS 24.008 V20.1.0 §§10.5.1.7, 10.5.5.12a permit spare bits and
// implicit zero extension; TS 24.007 V20.0.0 Annex B §B.1.2.2 and
// TS 44.060 V19.0.0 §11 define the octet-aligned 0x2b L/H pattern.
type WireInfo struct {
	BitsConsumed    int
	TransmittedBits int
	Tail            BitString
	Spare           []BitString
	Padding         []BitString
	Terminal        []BitString
	// TruncatedAt lists, per truncated concatenation (TS 44.060 V19.0.0
	// §11.1.4.4) and in decode order of its instances, the number of
	// components each instance received, or -1 when it was complete. One
	// entry per instance keeps recursive and repeated instances apart.
	TruncatedAt   map[string][]int
	SpareCounts   map[string][]int
	ImplicitZeros int
	ImplicitSpans []ImplicitSpan
	sealed        bool
	canonical     bool
	targetSet     bool
	rawErrors     bool
	targetBits    int
}

// ImplicitSpan records a receiver-inferred zero run in logical bit order.
// TS 24.008 V20.1.0 §§10.5.1.7, 10.5.5.12a allow zero extension without
// transmission, including within a bounded capability before later bits.
type ImplicitSpan struct{ At, Count int }

// IsZero reports whether a field omitted by a transmitted truncation remains
// semantically unedited, ignoring nested wire state. TS 44.018 V19.0.0 §8.9
// permits omission only as an ordered prefix.
func IsZero[T any](value T) bool { var zero T; return SemanticallyEqual(value, zero) }

// Seal records the transmitted boundary separately from inferred zero bits.
// TS 24.008 V20.1.0 §§10.5.1.7, 10.5.5.12a permit receiver-side zero
// extension; the received bytes themselves are never retained for replay.
func Seal[T any](_ T, raw []byte, consumed int, tail BitString, wire WireInfo) WireInfo {
	wire.Tail = tail
	return wire.snapshot().sealBytes(raw, consumed)
}

func (wire WireInfo) sealBytes(raw []byte, consumed int) WireInfo {
	wire.BitsConsumed = consumed
	wire.TransmittedBits = maxBits + 8
	if len(raw) <= maxBits/8 {
		wire.TransmittedBits = len(raw) * 8
	}
	wire.sealed = true
	return wire
}

// Reader is an MSB-first, bounded CSN.1 bit reader. A fork shares the work
// budget but isolates position and expression bindings for choice resolution.
// A reader borrowed from ChoiceErrors must not be copied by value; use Fork.
// It is valid only until ChoiceErrors.Release. State after Release is undefined;
// Set, ChoiceErrors.ForkScoped and Commit refuse a released trial until reuse.
type Reader struct {
	data                                        []byte
	pos, end, virtual                           int
	lh                                          lhPositionState
	boundDepth                                  int
	vars                                        map[string]uint64
	steps                                       *budgetCounter
	path                                        []string
	depth                                       int
	wire                                        readerWire
	collector                                   *Collector
	trial                                       *choiceTrial
	origin, rootEnd                             int
	bounds                                      *limitFrame
	limits                                      *Limits
	fieldWidthLo                                uint16
	fieldWidthHi                                uint8
	allowZero, varsShared, pathShared           bool
	rootBounded, truncShared, spareCountsShared bool
	// Completed spans in wire are immutable. Forks extend the active run
	// independently, even across many discarded or committed trials.
	inferred ImplicitSpan
}

// readerStorage keeps the shared work counter and initial path in the same
// allocation as the reader. Forks retain pointers into this storage.
type readerStorage struct {
	reader Reader
	steps  budgetCounter
	path   [16]string
}

// NewReader constructs a reader whose state can remain on the caller's stack.
// Unused bindings and truncation maps are initialized on first use.
func NewReader(data []byte) *Reader {
	end := 0
	if len(data) <= maxBits/8 {
		end = len(data) * 8
	}
	var steps budgetCounter
	return &Reader{data: data, rootEnd: end, end: end, path: make([]string, 0, 16), steps: &steps}
}

// NewChoiceReader co-locates state retained by generated speculative choices.
// Such choices retain the reader beyond a leaf call; sharing one allocation
// avoids separate escaped work-counter and path allocations.
// TS 24.007 V20.0.0 Annex B §B.1.1.4 defines the alternatives.
func NewChoiceReader(data []byte, collector *Collector) *Reader {
	storage := new(readerStorage)
	r := &storage.reader
	end := 0
	if len(data) <= maxBits/8 {
		end = len(data) * 8
	}
	*r = Reader{data: data, rootEnd: end, end: end, path: storage.path[:0], steps: &storage.steps}
	r.attachCollector(collector)
	return r
}

func CheckInput(data []byte) error {
	if len(data) > maxBits/8 {
		return &DecodeError{Kind: Limit, Offset: 0, Detail: "input exceeds maximum bit length"}
	}
	return nil
}

// InputBits is the bounded input length for DecodeError offsets.
func InputBits(data []byte) int {
	if len(data) > maxBits/8 {
		return maxBits
	}
	return len(data) * 8
}

// Check validates the current reader state.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Check() error {
	if r == nil {
		return &DecodeError{Kind: InvalidValue, Offset: -1, Detail: "nil reader"}
	}
	if err := CheckInput(r.data); err != nil {
		return err
	}
	if r.pos < r.origin || r.pos > r.limits.bits() {
		return r.fail(InvalidValue, "invalid reader position")
	}
	if r.steps == nil || r.steps.Load() < 0 || r.pos < 0 || r.end < r.pos || r.end > r.rootEnd || r.end-r.origin > len(r.data)*8 || r.virtual < 0 || r.virtual > r.limits.bits()-r.pos || r.boundDepth < 0 || r.boundDepth > 128 || r.depth < 0 || r.depth > 128 {
		return r.fail(InvalidValue, "invalid reader state")
	}
	return nil
}

// Position reports the current bit position.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Position() int {
	if r == nil {
		return -1
	}
	return r.pos
}

// Remaining reports the remaining received bits, or -1 for invalid state.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Remaining() int {
	if r.Check() != nil {
		return -1
	}
	return r.end - r.pos
}

// BoundedRemaining reports remaining bits in a containing limit, or -1 without one.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) BoundedRemaining() int {
	if r.boundDepth == 0 && !r.rootBounded {
		return -1
	}
	return r.Remaining()
}

// VirtualBits reports the number of inferred zero bits.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) VirtualBits() int { return r.virtual }

// Wire returns the retained wire information.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Wire() WireInfo {
	wire := WireInfo{
		Spare:         spareRecords(r.wire.Spare),
		Padding:       cloneRecords(r.wire.Padding),
		Terminal:      cloneRecords(r.wire.Terminal),
		TruncatedAt:   cloneCounts(r.wire.TruncatedAt),
		SpareCounts:   cloneCounts(r.wire.SpareCounts),
		ImplicitZeros: r.virtual,
	}
	if r.inferred.Count == 0 {
		wire.ImplicitSpans = slices.Clone(r.wire.ImplicitSpans)
	} else {
		n := len(r.wire.ImplicitSpans)
		wire.ImplicitSpans = make([]ImplicitSpan, n+1)
		copy(wire.ImplicitSpans, r.wire.ImplicitSpans)
		wire.ImplicitSpans[n] = r.inferred
	}
	if wire.TruncatedAt == nil {
		wire.TruncatedAt = make(map[string][]int)
	}
	return wire
}

// Seal captures the reader's wire records and the supplied byte boundary
// in one independent snapshot. It is equivalent to Seal(v, raw, consumed,
// tail, r.Wire()) without the intermediate copy of mutable public records.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Seal(raw []byte, consumed int, tail BitString) WireInfo {
	wire := r.Wire()
	wire.Tail = tail.clone()
	return wire.sealBytes(raw, consumed)
}

// Tail returns the remaining received bits.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Tail() BitString {
	if r.Check() != nil {
		return BitString{}
	}
	return bitsAt(r.data, r.pos-r.origin, r.end-r.pos)
}
func (r *Reader) SetZeroExtension(enabled bool) { r.allowZero = enabled }

// ZeroExtension reports whether zero extension is enabled.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) ZeroExtension() bool { return r.allowZero }
func (r *Reader) Set(name string, value uint64) {
	r.checkTrialIdentity()
	if r.trial != nil {
		r.trial.values[key(name)] = value
		return
	}
	if r.varsShared {
		r.vars = cloneVars(r.vars)
		r.varsShared = false
	}
	if r.vars == nil {
		r.vars = make(map[string]uint64)
	}
	r.vars[key(name)] = value
}
func (r *Reader) Eval(expression string) (int, error) {
	v, err := evalReader(expression, r)
	if err != nil {
		return 0, r.fail(InvalidSchema, err.Error())
	}
	return v, nil
}
func (r *Reader) fail(kind ErrorKind, detail string) error {
	return r.failAt(kind, r.pos, detail)
}
func (r *Reader) failAt(kind ErrorKind, offset int, detail string) error {
	if r.trial != nil {
		return r.deferredFailure(kind, offset, detail)
	}
	path := strings.Join(r.path, "/")
	width := int(r.fieldWidthHi)<<16 | int(r.fieldWidthLo)
	if width != 0 {
		return &fieldDecodeError{DecodeError: DecodeError{Kind: kind, Offset: offset, Path: path, Detail: detail}, width: width - 1}
	}
	return &DecodeError{Kind: kind, Offset: offset, Path: path, Detail: detail}
}
func (r *Reader) Error(kind ErrorKind, detail string) error { return r.fail(kind, detail) }
func (r *Reader) Enter(name string) error {
	if err := r.Check(); err != nil {
		return err
	}
	if r.depth >= r.limits.depth() || !r.steps.take(1, r.limits.work()) {
		return r.fail(Limit, "decoder work or nesting limit")
	}
	r.depth++
	if r.pathShared {
		r.ownPath()
	}
	r.path = append(r.path, name)
	return nil
}
func (r *Reader) Leave() {
	// A trial may shorten its view of the inherited prefix, but must detach
	// before a subsequent Enter can replace any of that borrowed prefix.
	// TS 24.007 V20.0.0 Annex B §B.1.1.3 preserves concatenation order.
	if r.trial != nil && len(r.path) <= r.trial.pathFloor {
		r.pathShared = true
	}
	if r.depth > 0 {
		r.depth--
	}
	if len(r.path) > 0 {
		r.path = r.path[:len(r.path)-1]
	}
}

// Fork returns an independent snapshot. After forking, siblings may run
// concurrently on immutable input. Serialize access to each individual
// reader, including Fork and Commit, and join before taking reports.
func (r *Reader) Fork() *Reader {
	var fork Reader
	r.forkInto(&fork)
	return &fork
}

// Keep the public snapshot wrapper small enough for caller inlining. The
// copied reader may stay on the caller's stack; trial snapshots still detach
// pooled bindings and borrowed paths before escaping their choice scope.
// TS 24.007 V20.0.0 Annex B §§B.1.1.3–B.1.1.5.
func (r *Reader) forkInto(fork *Reader) {
	priorVars, priorPath := r.varsShared, r.pathShared
	r.varsShared, r.pathShared, r.truncShared, r.spareCountsShared = true, true, true, true
	*fork = *r
	if r.trial != nil {
		fork.freezeChoiceSnapshot()
		r.varsShared, r.pathShared = priorVars, priorPath
	}
	fork.collector = r.collector.fork()
	fork.wire.clipRecords()
}

// Commit adopts a successful trial's position and records. Subsequent
// mutations of either public reader are independent of the other.
func (r *Reader) Commit(other *Reader) {
	if r == nil || other == nil || r == other || (r.steps != other.steps && (r.rootBounded || r.rootEnd != other.rootEnd || r.limits != other.limits || r.collector != nil)) {
		return
	}
	if r.collector != nil && (other.collector == nil || r.collector.budget != other.collector.budget) {
		return
	}
	if r.trial != nil || other.trial != nil {
		r.checkTrialIdentity()
		other.checkTrialIdentity()
		r.commitChoice(other)
		return
	}
	r.commitState(other)
}

// Keep the collector supplied by the caller. Wire records are append-only,
// so one clipped view suffices. Maps can be updated in place
// and must detach on the first write by either owner.
func (r *Reader) commitState(other *Reader) {
	c := r.collector
	if c != nil {
		c.commit(other.collector)
	} else if other.collector != nil {
		// The continuing reader keeps the caller's collector.
		c, other.collector = other.collector, other.collector.fork()
	}
	other.truncShared, other.spareCountsShared = true, true
	if other.trial == nil {
		other.varsShared, other.pathShared = true, true
	}
	*r = *other
	r.collector = c
	r.wire.clipRecords()
	// A serial scoped trial lends its stack back to the parent.
	other.pathShared = true
}

func (r *Reader) bit() (uint8, bool, error) {
	if err := r.Check(); err != nil {
		return 0, false, err
	}
	if r.pos < 0 || r.virtual < 0 || r.pos > maxBits || r.virtual >= r.limits.bits()-r.pos {
		return 0, false, r.fail(Limit, "decoder bit limit exceeded")
	}
	if r.pos < r.end {
		index := r.pos - r.origin
		b := (r.data[index/8] >> (7 - uint(index%8))) & 1
		r.pos++
		return b, true, nil
	}
	if r.allowZero {
		at := r.pos + r.virtual
		last := r.inferred
		if last.Count != 0 {
			if last.Count < 0 || last.Count >= maxBits || last.At < 0 || last.At > maxBits-last.Count {
				return 0, false, r.fail(InvalidValue, "invalid receiver-inferred span")
			}
			if last.At+last.Count != at {
				r.wire.ImplicitSpans = append(r.wire.ImplicitSpans, last)
				r.inferred = ImplicitSpan{At: at}
			}
		} else {
			r.inferred.At = at
		}
		r.inferred.Count++
		r.virtual++
		r.lh.infer(r.pos, 1)
		return 0, false, nil
	}
	return 0, false, r.fail(Truncated, "required bit absent")
}

// ReadReceivedUint never infers missing framing bits.
func (r *Reader) ReadReceivedUint(width int) (uint64, error) {
	previous := r.allowZero
	r.allowZero = false
	defer func() { r.allowZero = previous }()
	return r.ReadUint(width)
}

func widthKind(width, maximum int) ErrorKind {
	if width < 0 {
		return InvalidSchema
	}
	if width > maximum {
		return Limit
	}
	return ""
}
func validLiteral(pattern string) bool {
	for _, s := range pattern {
		if literalBit(s, 0) > 1 {
			return false
		}
	}
	return true
}

// ReadUint reads an unsigned MSB-first field. Invalid widths consume nothing.
// On truncation or a bit limit it returns zero and retains the prefix already
// consumed, including any inferred zeros. Use Fork for transactional reads.
func (r *Reader) ReadUint(width int) (uint64, error) {
	if kind := widthKind(width, 64); kind != "" {
		return 0, r.fail(kind, "numeric width outside 0..64")
	}
	if width == 0 {
		return 0, nil
	}
	priorHi, priorLo := r.fieldWidthHi, r.fieldWidthLo
	r.fieldWidthHi = 0
	r.fieldWidthLo = uint16(width + 1)
	if err := r.Check(); err != nil {
		r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
		return 0, err
	}
	if width <= r.end-r.pos && width <= r.limits.bits()-r.pos-r.virtual {
		r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
		start := r.pos - r.origin
		r.pos += width
		return packedUint(r.data, start, width), nil
	}
	var value uint64
	for i := 0; i < width; i++ {
		b, _, err := r.bit()
		if err != nil {
			r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
			return 0, err
		}
		value = (value << 1) | uint64(b)
	}
	r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
	return value, nil
}

// ReadBitString returns an owned MSB-first field. Invalid widths and short
// input without zero extension leave the position unchanged. A limit hit
// during the read retains the physical and inferred prefix already consumed.
func (r *Reader) ReadBitString(width int) (BitString, error) {
	if kind := widthKind(width, r.limits.bits()); kind != "" {
		return BitString{}, r.fail(kind, "invalid bit string width")
	}
	remaining := r.Remaining()
	if width > 0 && width <= remaining && width <= r.limits.bits()-r.pos-r.virtual {
		value := bitsAt(r.data, r.pos-r.origin, width)
		r.pos += width
		return value, nil
	}
	if width > remaining && !r.allowZero {
		priorHi, priorLo := r.fieldWidthHi, r.fieldWidthLo
		encoded := 1
		if width >= 0 && width <= maxBits {
			encoded = width + 1
		}
		r.fieldWidthHi = uint8(encoded >> 16)
		r.fieldWidthLo = uint16(encoded & 65535)
		err := r.failAt(Truncated, r.end, "bit string exceeds input")
		r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
		return BitString{}, err
	}
	priorHi, priorLo := r.fieldWidthHi, r.fieldWidthLo
	encoded := width + 1
	r.fieldWidthHi = uint8(encoded >> 16)
	r.fieldWidthLo = uint16(encoded & 65535)
	out := BitString{Bytes: make([]byte, (width+7)/8), BitLength: width}
	for i := 0; i < width; i++ {
		b, _, err := r.bit()
		if err != nil {
			r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
			return BitString{}, err
		}
		out.Bytes[i/8] |= b << (7 - uint(i%8))
	}
	r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
	return out, nil
}
func (r *Reader) Expect(pattern string) error {
	if !validLiteral(pattern) {
		return r.fail(InvalidSchema, "invalid literal symbol")
	}
	if err := r.Check(); err != nil {
		return err
	}
	priorHi, priorLo := r.fieldWidthHi, r.fieldWidthLo
	encoded := min(len(pattern), maxBits) + 1
	r.fieldWidthHi = uint8(encoded >> 16)
	r.fieldWidthLo = uint16(encoded & 65535)
	start := r.pos
	for _, symbol := range pattern {
		expected := literalBit(symbol, r.pos)
		if (symbol == 'L' || symbol == 'H') && r.pos >= r.end && r.allowZero {
			value, err := r.LHBit(symbol)
			if err != nil {
				r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
				return err
			}
			expected = value
		}
		bit, _, err := r.bit()
		if err != nil {
			r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
			return err
		}
		if bit != expected {
			detail := ""
			if r.trial == nil {
				detail = fmt.Sprintf("literal %c differs", symbol)
			}
			err := r.failAt(InvalidValue, start, detail)
			if f, ok := err.(*deferredFailure); ok {
				f.cause.Detail = literalDifference(symbol)
			}
			r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
			return err
		}
	}
	r.fieldWidthHi, r.fieldWidthLo = priorHi, priorLo
	return nil
}

// Matches reports whether pattern matches the next received bits without
// consuming them. It returns false where LookaheadLiteral returns an error,
// which is only the reader's existing failure; use LookaheadLiteral to see it.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) Matches(pattern string) bool {
	matched, err := r.LookaheadLiteral(pattern)
	return err == nil && matched
}

// LookaheadLiteral looks ahead within the received input, whose L/H positions are always defined,
// without consuming bits. Past the received end it returns false even with zero extension.
// State after ChoiceErrors.Release is undefined for a borrowed trial.
func (r *Reader) LookaheadLiteral(pattern string) (bool, error) {
	if err := r.Check(); err != nil {
		return false, err
	}
	if !validLiteral(pattern) {
		return false, r.fail(InvalidSchema, "invalid literal symbol")
	}
	if len(pattern) > r.end-r.pos {
		return false, nil
	}
	for i, symbol := range pattern {
		pos := r.pos + i
		index := pos - r.origin
		b := (r.data[index/8] >> (7 - uint(index%8))) & 1
		if b != literalBit(symbol, pos) {
			return false, nil
		}
	}
	return true, nil
}
func (r *Reader) ReadSpare() (BitString, error) {
	value, err := r.ReadLayoutBit()
	if err != nil {
		return BitString{}, err
	}
	var record spareBit
	if value.BitLength != 0 {
		record = spareBit{value: value.Bytes[0], received: true}
	}
	r.wire.Spare = append(r.wire.Spare, record)
	return value, nil
}

// ReadLayoutBit reads a bit retained by the current generated value's Wire.
// It leaves the root spare stream untouched, so repeated capability entries
// retain their own legacy indications (TS 24.008 V20.1.0 §10.5.5.12a).
func (r *Reader) ReadLayoutBit() (BitString, error) {
	start := r.pos
	_, present, err := r.bit()
	if err != nil {
		return BitString{}, err
	}
	var value BitString
	if present {
		value = bitsAt(r.data, start-r.origin, 1)
	}
	return value, nil
}
func (r *Reader) ReadPadding() (BitString, error) {
	if err := r.Check(); err != nil {
		return BitString{}, err
	}
	if r.end > r.limits.bits()-r.virtual {
		return BitString{}, r.fail(Limit, "padding exceeds decoder bit limit")
	}
	value := r.Tail()
	r.pos = r.end
	r.wire.Padding = append(r.wire.Padding, value.clone())
	return value, nil
}

// ReadIgnored retains a nonsemantic "no string" extension arm, or the rest of
// a component that a description bound cuts, which TS 44.060 V19.0.0
// §11.1.4.4 ignores. TS 44.018 V19.0.0 §9.1.55 and TS 44.060 V19.0.0 §12.24
// print the extension arm; pycrate_csn1/csnobj.py consumes the remaining bits
// in its bounded scope.
func (r *Reader) ReadIgnored() (BitString, error) { return r.ReadPadding() }

// ReadIgnoredFixed retains the exact nonsemantic bit in wire state while
// leaving later fields available. TS 44.018 V19.0.0 §10.5.2.33b uses a
// one-bit "no string" release field; pycrate consumes one bit here.
func (r *Reader) ReadIgnoredFixed(width int) (BitString, error) {
	value, err := r.ReadBitString(width)
	if err != nil {
		return BitString{}, err
	}
	r.wire.Padding = append(r.wire.Padding, value.clone())
	return value, nil
}
func (r *Reader) PushLimit(width int) error {
	if err := r.Check(); err != nil {
		return err
	}
	if kind := widthKind(width, r.limits.bits()); kind != "" {
		return r.fail(kind, "invalid length")
	}
	if r.boundDepth >= r.limits.depth() {
		return r.fail(Limit, "fixed-value nesting limit")
	}
	if width > r.end-r.pos {
		return r.failAt(Truncated, r.end, "length exceeds enclosing input")
	}
	if width > r.limits.bits()-r.pos-r.virtual {
		return r.fail(Limit, "length exceeds decoder bit limit")
	}
	r.bounds = &limitFrame{parent: r.bounds, end: r.end}
	r.end = r.pos + width
	r.boundDepth++
	return nil
}
func (r *Reader) PopLimit() error {
	if err := r.Check(); err != nil {
		return err
	}
	if r.bounds == nil {
		return r.fail(InvalidValue, "no enclosing length limit")
	}
	if r.pos != r.end {
		return r.fail(InvalidValue, "length-delimited content leaves unparsed bits")
	}
	r.end, r.bounds = r.bounds.end, r.bounds.parent
	r.boundDepth--
	return nil
}

// BeginTruncation reserves the truncation entry of a truncated
// concatenation instance on entry, so instances are listed in the order an
// encoder meets them, outer before nested. The entry stays -1 unless
// RecordTruncation marks where the instance ended.
func (r *Reader) BeginTruncation(path string) int {
	r.ownTruncations()
	slot := len(r.wire.TruncatedAt[path])
	r.wire.TruncatedAt[path] = append(r.wire.TruncatedAt[path], -1)
	return slot
}

// RecordTruncation records that the instance in slot received child
// components before its input ended.
func (r *Reader) RecordTruncation(path string, slot, child int) {
	r.ownTruncations()
	if points := r.wire.TruncatedAt[path]; slot >= 0 && slot < len(points) {
		points[slot] = child
	}
}

// ownTruncations copies entries shared with a fork before they change.
func (r *Reader) ownTruncations() {
	if r.truncShared || r.wire.TruncatedAt == nil {
		copy := make(map[string][]int, len(r.wire.TruncatedAt))
		for k, v := range r.wire.TruncatedAt {
			copy[k] = append([]int(nil), v...)
		}
		r.wire.TruncatedAt = copy
		r.truncShared = false
	}
}

// RecordTerminal preserves the nonsemantic zero-length stop record printed
// in TS 44.018 V19.0.0 §10.5.2.37h table 10.5.2.37h.1.
func (r *Reader) RecordTerminal(start int) error {
	if err := r.Check(); err != nil {
		return err
	}
	if start < r.origin || start > r.pos || r.pos > r.end {
		return r.fail(InvalidValue, "terminal start outside input")
	}
	r.wire.Terminal = append(r.wire.Terminal, bitsAt(r.data, start-r.origin, r.pos-start))
	return nil
}
func (r *Reader) RecordSpareCount(path string, count int) {
	if r.spareCountsShared {
		copy := make(map[string][]int, len(r.wire.SpareCounts))
		for k, v := range r.wire.SpareCounts {
			copy[k] = append([]int(nil), v...)
		}
		r.wire.SpareCounts = copy
		r.spareCountsShared = false
	}
	if r.wire.SpareCounts == nil {
		r.wire.SpareCounts = make(map[string][]int)
	}
	r.wire.SpareCounts[path] = append(r.wire.SpareCounts[path], count)
}

// Writer uses the same MSB-first bit order and expression rules as Reader.
type Writer struct {
	limits                   *Limits
	bounds, scopeFloor       *limitFrame
	boundDepth, virtualBase  int
	steps                    *budgetCounter
	installed                bool
	components               []string
	bytes                    []byte
	bits, virtual            int
	lh                       lhPositionState
	limit                    int
	bounded                  bool
	vars                     map[string]uint64
	depth                    int
	spare, padding, terminal int
	spareCountIndex          map[string]int
	truncationIndex          map[string]int
	wire                     WireInfo
	implicitSpan             int
	stateErr                 error
	stateErrPath             string
	allowZero, canonicalEnd  bool
}

func NewWriter() *Writer { return &Writer{vars: make(map[string]uint64)} }

// WithWire installs a snapshot once on a fresh writer. A failed installation
// remains visible through finalization, even if a later call succeeds.
func (w *Writer) WithWire(wire WireInfo) {
	if w.stateErr != nil {
		return
	}
	if w.installed || w.bits != 0 || w.virtual != 0 || w.bounded || w.depth != 0 || w.spare != 0 || w.padding != 0 || w.terminal != 0 || w.steps != nil && w.steps.Load() != 0 {
		w.stateErr = errors.New("wire installation requires a fresh writer")
		w.stateErrPath = w.path()
		return
	}
	w.installWire(wire.snapshot())
}

func (w *Writer) installWire(wire WireInfo) {
	w.installed = true
	w.wire = wire
	w.spareCountIndex, w.truncationIndex = nil, nil
	if len(wire.SpareCounts) != 0 {
		w.spareCountIndex = make(map[string]int)
	}
	if len(wire.TruncatedAt) != 0 {
		w.truncationIndex = make(map[string]int)
	}
	w.implicitSpan, w.spare, w.padding, w.terminal = 0, 0, 0, 0
	w.virtualBase = w.virtual
}

// SetZeroExtension mirrors a printed TS 24.008 V20.1.0 §10.5.5.12a
// capability reference: missing trailing bits are receiver-inferred zeros.
func (w *Writer) SetZeroExtension(allow bool) (previous bool) {
	previous, w.allowZero = w.allowZero, allow
	return previous
}

// CanonicalTargetReached marks a complete component boundary for a
// TS 44.018 V19.0.0 §8.9 truncated concatenation.
func (w *Writer) CanonicalTargetReached() bool {
	return w.wire.canonical && w.wire.targetSet && w.bits >= w.wire.targetBits
}

// TruncationReached marks where a fresh value ends a truncated
// concatenation. TS 44.060 V19.0.0 §11.1.4.4 and TS 44.018 V19.0.0 §8.9
// make "{ <a> <b> <c> } //" any component prefix. Inside a length-delimited
// value the prefix must fill that length exactly, so the writer stops where
// the reader does, at the exhausted bound, and keeps the typed length
// (§12.24 Extension Length). The omitted components must be zero: "The
// receiver shall assume the value zero for any truncated bit" (§12.24).
// When the rest of a length-delimited description's bound is too short for
// its next component, a canonical encoder writes those bits as zeros
// instead, provided that component and all later ones are zero; a reader
// ignores them as a cut component (§11.1.4.4).
// Outside a bound, the canonical target applies. A decoded value follows its
// recorded truncation point instead.
func (w *Writer) TruncationReached() bool {
	if w.wire.sealed {
		return false
	}
	if w.bounded {
		return w.bits >= w.limit
	}
	return w.CanonicalTargetReached()
}

// OmittedFieldError reports a nonzero field after the point where a truncated
// concatenation ends. Only zero components may be omitted (TS 44.060 V19.0.0
// §12.24: "The receiver shall assume the value zero for any truncated bit";
// TS 44.018 V19.0.0 §8.9). The bound is the one TruncationReached applied,
// or the decoded value's recorded truncation point.
func (w *Writer) OmittedFieldError(field string) error {
	detail := "nonzero field omitted from a truncated concatenation; only zero components may be omitted"
	switch {
	case !w.wire.sealed && w.bounded && w.bits >= w.limit:
		return w.operationFailure(w.boundError(LengthBound, w.limit, field, detail), 0, InvalidValue)
	case w.CanonicalTargetReached():
		return w.operationFailure(w.boundError(CanonicalTarget, w.wire.targetBits, field, detail), 0, InvalidValue)
	default:
		return w.operationFailure(w.boundError(ReceivedTruncation, w.bits, field, detail), 0, InvalidValue)
	}
}

// LengthBoundError reports content that cannot fill or fit its enclosing
// length-delimited or fixed-size value. Generated code calls it only inside
// such a value; without one there is no bound to report.
func (w *Writer) LengthBoundError(detail string) error {
	if !w.bounded {
		return w.operationFailure(fmt.Errorf("%s: no enclosing length-delimited value", detail), 0, InvalidValue)
	}
	return w.operationFailure(w.boundError(LengthBound, w.limit, "", detail), 0, InvalidValue)
}

// LengthFieldError reports an alternative that conflicts with the octet
// length printed before it. TS 44.018 V19.0.0 §10.5.2.16: Length of
// frequency parameters is "the number of octets occupied by the frequency
// parameters, before time field. If this length is 0, the frequency
// parameters, before time is not present." The bound starts at the
// alternative, so Limit is the current position plus that many octets.
func (w *Writer) LengthFieldError(field string, octets int, detail string) error {
	if w.bits < 0 || w.bits > maxBits || octets < 0 || octets > (maxBits-w.bits)/8 {
		return w.operationFailure(fmt.Errorf("length field of %d octets outside encoded bit limit", octets), 0, InvalidValue)
	}
	return w.operationFailure(w.boundError(LengthBound, w.bits+octets*8, field, detail), 0, InvalidValue)
}

// boundError builds a BoundError. Limit and Position are always bit offsets
// from the start of the encoding; an invalid offset is an internal error.
func (w *Writer) boundError(kind BoundKind, limit int, field, detail string) error {
	if limit < 0 || limit > maxBits || w.bits < 0 || w.bits > maxBits {
		return w.operationFailure(fmt.Errorf("invalid %s bound %d: %s", kind, limit, detail), 0, InvalidValue)
	}
	path := w.path()
	if field == "" {
		field = path
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			field = path[i+1:]
		}
	}
	return w.operationFailure(&BoundError{Kind: kind, Path: path, Field: field, Detail: detail, Limit: limit, Position: w.bits}, 0, InvalidValue)
}

// RequireCanonicalEnd refuses a canonical null alternative when its bound
// still has positions to fill. TS 24.007 V20.0.0 Annex B.1.1.2 p3987–3988
// defines null as the empty string. Even if <spare padding> follows the
// choice (Rules B4 and B8), its transmitted symbols select a non-null arm;
// decode-back would change the caller's selected alternative. The generator
// excludes length-selected null and source-defined wire padding.
func (w *Writer) RequireCanonicalEnd() error {
	if !w.wire.canonical {
		return nil
	}
	limit := w.bits
	kind := CanonicalTarget
	switch {
	case w.bounded:
		limit, kind = w.limit, LengthBound
	case w.wire.targetSet:
		limit = w.wire.targetBits
	case w.bits%8 != 0:
		limit = w.bits + (8 - w.bits%8)
	}
	if w.bits < limit {
		return w.boundError(kind, limit, "", "null alternative cannot fill the remaining extent")
	}
	// An unbounded default call may still request minimum completion later.
	// Preserve null's end instead of inventing symbols after that choice.
	if !w.bounded && !w.wire.targetSet {
		w.canonicalEnd = true
		// Reuse the existing canonical target guard in put. Ordinary writes
		// need no extra check for a boundary that only canonical calls set.
		w.wire.targetSet, w.wire.targetBits = true, w.bits
	}
	return nil
}

func (w *Writer) Canonical() bool { return w.wire.canonical }

// Truncation consumes the next received truncation entry for path, in the
// order Reader.BeginTruncation listed the instances, and reports where that
// instance ended when it was truncated.
func (w *Writer) Truncation(path string) (int, bool) {
	points := w.wire.TruncatedAt[path]
	i := w.truncationIndex[path]
	if i >= len(points) {
		return 0, false
	}
	w.truncationIndex[path] = i + 1
	return points[i], points[i] >= 0
}
func (w *Writer) SpareCount(path string) (int, bool) {
	counts := w.wire.SpareCounts[path]
	i := w.spareCountIndex[path]
	if i >= len(counts) {
		return 0, false
	}
	if counts[i] < 0 || counts[i] > maxBits {
		w.stateErr = fmt.Errorf("spare repeat count outside bit limit")
		w.stateErrPath = path
		return 0, false
	}
	w.spareCountIndex[path] = i + 1
	return counts[i], true
}
func (w *Writer) Position() int {
	if w == nil {
		return -1
	}
	return w.bits
}
func (w *Writer) RemainingLimit() int {
	if !w.bounded {
		return -1
	}
	if w.bits < 0 || w.bits > maxBits || w.limit < w.bits || w.limit > maxBits {
		return -1
	}
	return w.limit - w.bits
}

// SpareFillCount completes a fresh <spare bits> run to its enclosing
// value limit or octet boundary (TS 24.007 V20.0.0 Annex B.1.2.1 Rule B7).
func (w *Writer) SpareFillCount() int {
	if remaining := w.RemainingLimit(); remaining >= 0 {
		return remaining
	}
	return (8 - w.bits%8) % 8
}

// SpareFillCountToTarget completes a source-defined terminal <spare bit>**
// run to the containing bound or explicit canonical extent. TS 24.007
// V20.0.0 Annex B.2.1 p4112 defines the indefinite repetition; Annex
// B.1.2.1 Rule B7 p4044 sends every spare bit as zero. A printed count
// uses that count instead. Without an explicit extent, complete the octet.
func (w *Writer) SpareFillCountToTarget() int {
	if !w.bounded && w.wire.canonical && w.wire.targetSet && w.bits >= 0 && w.wire.targetBits >= w.bits && w.wire.targetBits <= maxBits {
		return w.wire.targetBits - w.bits
	}
	return w.SpareFillCount()
}
func (w *Writer) BoundEndOr(unbounded int) int {
	if w.bounded {
		return w.limit
	}
	return unbounded
}
func (w *Writer) PushLimit(width int) error {
	if kind := widthKind(width, w.limits.bits()); kind != "" {
		return w.operationFailure(fmt.Errorf("fixed value outside encoded bit limit"), 0, kind)
	}
	position, err := w.logicalPosition()
	if err != nil || width > w.limits.bits()-position || w.bounded && (w.limit < w.bits || w.limit > maxBits) || w.boundDepth >= w.limits.depth() {
		return w.operationFailure(fmt.Errorf("fixed value outside encoded bit limit"), 0, Limit)
	}
	if w.bounded && width > w.limit-w.bits {
		return w.operationFailure(w.boundError(LengthBound, w.limit, "", "length exceeds the enclosing length-delimited value"), 0, InvalidValue)
	}
	w.bounds = &limitFrame{parent: w.bounds, end: w.limit, bounded: w.bounded}
	w.boundDepth++
	w.limit, w.bounded = w.bits+width, true
	return nil
}
func (w *Writer) PopLimit() error {
	if w.bounds == nil || w.bounds == w.scopeFloor {
		return w.operationFailure(fmt.Errorf("invalid enclosing fixed value"), 0, InvalidValue)
	}
	if w.bits != w.limit {
		return w.operationFailure(w.boundError(LengthBound, w.limit, "", "content ends before the length-delimited value"), 0, InvalidValue)
	}
	w.limit, w.bounded, w.bounds = w.bounds.end, w.bounds.bounded, w.bounds.parent
	w.boundDepth--
	return nil
}

func (w *Writer) Set(name string, v uint64)           { w.vars[key(name)] = v }
func (w *Writer) Eval(expression string) (int, error) { return eval(expression, w.vars) }

func (w *Writer) workCounter() *budgetCounter {
	if w.steps == nil {
		w.steps = new(budgetCounter)
	}
	return w.steps
}

func (w *Writer) Enter(name string) error {
	if w.depth >= w.limits.depth() || !w.workCounter().take(1, w.limits.work()) {
		return w.operationFailure(fmt.Errorf("encode nesting limit"), 0, Limit)
	}
	w.components = append(w.components, name)
	w.depth++
	return nil
}
func (w *Writer) Leave() {
	if w.depth > 0 {
		w.depth--
		w.components = w.components[:w.depth]
	}
}

// Only materialize the diagnostic path when reporting a failure.
func (w *Writer) path() string { return strings.Join(w.components, "/") }

// logicalPosition indexes replay spans only; L/H uses the physical or first-run
// inferred coordinate in LHBit instead. Inferred bits never shift transmission.
func (w *Writer) logicalPosition() (int, error) {
	position, ok := combinedBits(w.bits, w.virtual, w.limits.bits())
	if !ok {
		return 0, w.operationFailure(fmt.Errorf("encoded bit limit exceeded"), 0, Limit)
	}
	return position, nil
}

// Check each host integer before evaluating either sum or difference.
func combinedBits(physical, virtual, limit int) (int, bool) {
	if physical < 0 || physical > maxBits || virtual < 0 || virtual > maxBits || limit < 0 || limit > maxBits {
		return 0, false
	}
	if virtual > limit-physical {
		return 0, false
	}
	return physical + virtual, true
}

func (w *Writer) put(bit uint8) error {
	position, err := w.logicalPosition()
	if err != nil {
		return w.operationFailure(err, 0, InvalidValue)
	}
	if position >= w.limits.bits() {
		return w.operationFailure(fmt.Errorf("encoded bit limit exceeded"), 0, Limit)
	}
	if w.wire.canonical && w.allowZero && !w.canonicalEnd && (w.bounded && w.bits >= w.limit || w.wire.targetSet && w.bits >= w.wire.targetBits) {
		if bit != 0 {
			detail := "nonzero bit beyond the receiver-inferred zero extension"
			if w.bounded && w.bits >= w.limit {
				return w.operationFailure(w.boundError(LengthBound, w.limit, "", detail), 0, InvalidValue)
			}
			return w.operationFailure(w.boundError(CanonicalTarget, w.wire.targetBits, "", detail), 0, InvalidValue)
		}
		w.virtual++
		w.lh.infer(w.bits, 1)
		return nil
	}
	if w.wire.canonical && w.wire.targetSet && w.bits >= w.wire.targetBits {
		return w.operationFailure(w.boundError(CanonicalTarget, w.wire.targetBits, "", "encoded bit exceeds the canonical target"), 0, InvalidValue)
	}
	if w.wire.sealed && w.implicitSpan < len(w.wire.ImplicitSpans) {
		span, end, err := w.currentImplicitSpan()
		if err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
		if at := position; at >= span.At && at < end {
			if bit != 0 {
				detail := "edit to receiver-inferred bit"
				if at != w.bits {
					detail = fmt.Sprintf("edit to receiver-inferred bit %d", at)
				}
				return w.operationFailure(fmt.Errorf("%s", detail), 0, InvalidValue)
			}
			w.virtual++
			w.lh.infer(w.bits, 1)
			if w.bits+w.virtual == end {
				w.implicitSpan++
			}
			return nil
		}
	}
	if w.bounded && w.bits >= w.limit {
		return w.operationFailure(w.boundError(LengthBound, w.limit, "", "encoded bit exceeds the length-delimited value"), 0, InvalidValue)
	}
	if w.bits%8 == 0 {
		w.bytes = append(w.bytes, 0)
	}
	if bit != 0 {
		w.bytes[len(w.bytes)-1] |= 1 << (7 - uint(w.bits%8))
	}
	w.bits++
	return nil
}

func (w *Writer) currentImplicitSpan() (ImplicitSpan, int, error) {
	if w.implicitSpan >= len(w.wire.ImplicitSpans) {
		return ImplicitSpan{}, 0, w.operationFailure(fmt.Errorf("receiver-inferred span is missing"), 0, InvalidValue)
	}
	span := w.wire.ImplicitSpans[w.implicitSpan]
	if span.Count <= 0 || span.Count > maxBits || span.At < 0 || span.At > maxBits-span.Count {
		return ImplicitSpan{}, 0, w.operationFailure(fmt.Errorf("receiver-inferred span outside bit limit"), 0, InvalidValue)
	}
	return span, span.At + span.Count, nil
}

// WriteUint writes an unsigned MSB-first field. Width and value errors write
// nothing. A later bound, bit limit or inferred-bit error retains the prefix
// already written. Position counts only transmitted bits.
func (w *Writer) WriteUint(value uint64, width int) error {
	if kind := widthKind(width, 64); kind != "" {
		return w.operationFailure(fmt.Errorf("value outside %d-bit field", width), 0, kind)
	}
	if width < 64 && value >= uint64(1)<<uint(width) {
		return w.operationFailure(fmt.Errorf("value outside %d-bit field", width), width, InvalidValue)
	}
	if width > 0 && w.canWritePhysical(width) {
		w.writePackedUint(value, width)
		return nil
	}
	for i := width - 1; i >= 0; i-- {
		if err := w.put(uint8((value >> uint(i)) & 1)); err != nil {
			return w.operationFailure(err, width, InvalidValue)
		}
	}
	return nil
}

// WriteBitString validates the entire input before writing. Output errors
// preserve partial progress as in WriteUint.
func (w *Writer) WriteBitString(value BitString, width int) error {
	if kind := widthKind(width, w.limits.bits()); kind != "" {
		return w.operationFailure(fmt.Errorf("invalid bit string width"), 0, kind)
	}
	if width != value.BitLength || !value.valid() {
		return w.operationFailure(fmt.Errorf("invalid bit string width"), width, InvalidValue)
	}
	if width > 0 && w.canWritePhysical(width) {
		w.writePackedBytes(value.Bytes, width)
		return nil
	}
	for i := 0; i < width; i++ {
		if err := w.put((value.Bytes[i/8] >> (7 - uint(i%8))) & 1); err != nil {
			return w.operationFailure(err, width, InvalidValue)
		}
	}
	return nil
}
func (w *Writer) WriteLiteral(pattern string) error {
	if !validLiteral(pattern) {
		return w.operationFailure(fmt.Errorf("invalid literal symbol"), 0, InvalidSchema)
	}
	for _, symbol := range pattern {
		bit := literalBit(symbol, w.bits)
		if (symbol == 'L' || symbol == 'H') && w.inferredLHPositionPossible() {
			value, err := w.LHBit(symbol)
			if err != nil {
				return err
			}
			bit = value
		}
		if err := w.put(bit); err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
	}
	return nil
}
func (w *Writer) WriteSpare() error {
	if w.spare < len(w.wire.Spare) {
		v := w.wire.Spare[w.spare]
		w.spare++
		return w.operationFailure(w.WriteLayoutBit(v), 0, InvalidValue)
	}
	if w.wire.sealed {
		return w.operationFailure(fmt.Errorf("received spare-bit state exhausted"), 0, InvalidValue)
	}
	return w.operationFailure(w.WriteUint(0, 1), 0, InvalidValue)
}

// WriteLayoutBit replays a value-local received bit. An empty record writes
// zero. Inferred records carry no transmitted bit, so a replacement at a
// transmitted position is fresh. WriteUint preserves the containing root's
// inferred spans and rejects nonzero edits there.
// Canonical copies clear these records (TS 24.008 §§10.5.5.12, 10.5.5.12a).
func (w *Writer) WriteLayoutBit(v BitString) error {
	if v.BitLength == 1 {
		return w.operationFailure(w.WriteBitString(v, 1), 0, InvalidValue)
	}
	if v.BitLength != 0 || len(v.Bytes) != 0 {
		return w.operationFailure(fmt.Errorf("invalid received spare-bit width"), 0, InvalidValue)
	}

	return w.operationFailure(w.WriteUint(0, 1), 0, InvalidValue)
}
func (w *Writer) WritePadding() error {
	if w.padding < len(w.wire.Padding) {
		v := w.wire.Padding[w.padding]
		w.padding++
		return w.operationFailure(w.WriteBitString(v, v.BitLength), 0, InvalidValue)
	}
	if w.wire.sealed {
		return w.operationFailure(fmt.Errorf("received padding state exhausted"), 0, InvalidValue)
	}
	if w.wire.canonical {
		// TS 24.007 V20.0.0 §B.1.2.2 paragraphs 4046–4053: <spare
		// padding> fills the required extent with L. A fixed carrier
		// supplies that extent even without an explicit canonical target
		// (TS 44.018 V19.0.0 §9.1.50 p10636: 160 SI10 bits).
		if w.bounded && !w.allowZero {
			return w.operationFailure(w.WritePaddingTo(w.limit), 0, InvalidValue)
		}
		// Receiver-inferred padding still evaluates each required L/H bit;
		// exhausting a bound must not hide an undefined later inferred run.
		if w.wire.targetSet && !w.bounded {
			return w.operationFailure(w.WritePaddingTo(w.wire.targetBits), 0, InvalidValue)
		}
	}
	for w.bits%8 != 0 {
		if w.inferredLHPositionPossible() {
			if err := w.WriteLiteral("L"); err != nil {
				return w.operationFailure(err, 0, InvalidValue)
			}
		} else if err := w.put(literalBit('L', w.bits)); err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
	}
	return nil
}

// WritePaddingTo fills a fixed-size rest-octet value with the GSM 0x2b
// L/H pattern. TS 44.018 V19.0.0 §§10.5.2.37h–i specify 20 octets;
// TS 44.060 V19.0.0 §11 defines the padding pattern. A decoded value's
// received padding is retained when its width still fits after editing.
func (w *Writer) WritePaddingTo(bits int) error {
	if bits > maxBits {
		return w.operationFailure(fmt.Errorf("padding target outside encoded bit limit"), 0, InvalidValue)
	}
	if bits < w.bits {
		return w.operationFailure(w.boundError(LengthBound, bits, "", "content exceeds the fixed-size value"), 0, InvalidValue)
	}
	if w.wire.Tail.BitLength == bits-w.bits && w.wire.Tail.BitLength > 0 {
		return w.operationFailure(w.WriteBitString(w.wire.Tail, w.wire.Tail.BitLength), 0, InvalidValue)
	}
	if w.padding < len(w.wire.Padding) {
		v := w.wire.Padding[w.padding]
		w.padding++
		if v.BitLength == bits-w.bits {
			return w.operationFailure(w.WriteBitString(v, v.BitLength), 0, InvalidValue)
		}
		if w.wire.sealed {
			return w.operationFailure(fmt.Errorf("received padding width differs from fixed IE"), 0, InvalidValue)
		}
	}
	if w.wire.sealed && bits > w.bits {
		return w.operationFailure(fmt.Errorf("missing received fixed-IE padding"), 0, InvalidValue)
	}
	for w.bits < bits {
		if w.inferredLHPositionPossible() {
			if err := w.WriteLiteral("L"); err != nil {
				return w.operationFailure(err, 0, InvalidValue)
			}
		} else if err := w.put(literalBit('L', w.bits)); err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
	}
	return nil
}

// PadMinimum completes a fresh value to the minimum length of its containing
// IE. Explicit <spare padding> uses L/H (TS 24.007 V20.0.0 Annex B
// §B.1.2.2); otherwise the value uses zero completion bits.
func (w *Writer) PadMinimum(bits int, sparePadding bool) error {
	if w.wire.sealed || w.bits >= bits {
		return nil
	}
	if w.wire.canonical && w.canonicalEnd {
		return w.boundError(CanonicalTarget, bits, "", "null alternative cannot fill the minimum extent")
	}
	if sparePadding {
		return w.operationFailure(w.WritePaddingTo(bits), 0, InvalidValue)
	}
	for w.bits < bits {
		if err := w.put(0); err != nil {
			return w.operationFailure(err, 0, InvalidValue)
		}
	}
	return nil
}

// WriteZeroLengthTerminal emits the SI18/SI20 list stop record. Its
// discriminator bits are retained from the received wire when available;
// the canonical newly constructed record is zero (TS 44.018 V19.0.0
// §10.5.2.37h table 10.5.2.37h.1, zero container-octet count).
func (w *Writer) WriteZeroLengthTerminal() error {
	if w.terminal < len(w.wire.Terminal) {
		v := w.wire.Terminal[w.terminal]
		w.terminal++
		if v.BitLength != 8 || len(v.Bytes) < 1 || v.Bytes[0]&0x1f != 0 {
			return w.operationFailure(fmt.Errorf("invalid zero-length SI terminal record"), 0, InvalidValue)
		}
		return w.operationFailure(w.WriteBitString(v, 8), 0, InvalidValue)
	}
	return w.operationFailure(w.WriteUint(0, 8), 0, InvalidValue)
}

// WriteIgnored emits exactly the received or supplied fallback bits, without
// adding L/H spare padding inside a length-delimited extension.
func (w *Writer) WriteIgnored(value BitString) error {
	if w.padding < len(w.wire.Padding) {
		stored := w.wire.Padding[w.padding]
		w.padding++
		if value.BitLength == 0 {
			value = stored
		}
	}
	return w.operationFailure(w.WriteBitString(value, value.BitLength), 0, InvalidValue)
}

// FallbackMark is the writer state where an ignored fallback arm starts.
type FallbackMark struct {
	bits, virtual int
	lh            lhPositionState
	allowZero     bool
	vars          map[string]uint64
}

// MarkFallback records the state the decoder's known-arm trial starts from:
// the bit position, the receiver-inferred zeros so far, zero extension and
// the field bindings, which the writer binds as the reader does.
func (w *Writer) MarkFallback() FallbackMark {
	vars := make(map[string]uint64, len(w.vars))
	for k, v := range w.vars {
		vars[k] = v
	}
	return FallbackMark{bits: w.bits, virtual: w.virtual, lh: w.lh, allowZero: w.allowZero, vars: vars}
}

// CheckIgnoredFallback returns a *FallbackError when the bits written since
// mark decode through known, which the decoder would then choose. The trial
// reads exactly the bits the decoder's trial can read: with toBound, the
// completed length-delimited value that the ignored arm fills; otherwise the
// ignored bits alone, which the generator permits only when the known arm
// cannot read past them. An ignored arm that leaves its bound unfilled is
// not tried here, because PopLimit rejects it. Recognized reserved values
// remain value-constraint errors (TS 44.060 V19.0.0 §11.1, §12.24).
func (w *Writer) CheckIgnoredFallback(mark FallbackMark, toBound bool, known func(*Reader) error) error {
	if toBound && (!w.bounded || w.bits != w.limit) {
		return nil
	}
	if mark.bits < 0 || mark.bits > w.bits {
		return w.operationFailure(fmt.Errorf("invalid fallback mark"), 0, InvalidValue)
	}
	r := NewReader(w.bytes)
	// Reader.Check bounds the window by the written bytes; the shared
	// bindings are copied before the trial binds anything.
	r.pos, r.end, r.virtual, r.allowZero, r.vars, r.varsShared = mark.bits, w.bits, mark.virtual, mark.allowZero, mark.vars, true
	r.lh = mark.lh
	r.rootEnd = w.bits
	r.limits = w.limits
	r.depth, r.boundDepth = w.depth, w.boundDepth
	// A mismatched arm and any nested trials still spend writer work.
	r.steps = w.workCounter()
	if toBound {
		r.rootBounded = true
	}
	if err := r.Check(); err != nil {
		return w.operationFailure(err, 0, InvalidValue)
	}
	err := known(r)
	if IsLimitError(err) {
		return w.operationFailure(err, 0, Limit)
	}
	if errors.Is(err, ErrLHPositionUndefined) {
		return w.operationFailure(err, 0, InvalidSchema)
	}
	if err == nil {
		return w.operationFailure(&FallbackError{Path: w.path(), Position: mark.bits}, 0, InvalidValue)
	}
	if IsReservedAlternative(err) {
		return w.operationFailure(err, 0, InvalidValue)
	}
	return nil
}

// WriteIgnoredFixed re-emits a received ignored field or a zero-valued
// field for a newly constructed value (TS 44.018 V19.0.0 §10.5.2.33b).
func (w *Writer) WriteIgnoredFixed(width int) error {
	if kind := widthKind(width, 64); kind != "" {
		return w.operationFailure(fmt.Errorf("ignored field width outside 0..64"), 0, kind)
	}
	if w.padding < len(w.wire.Padding) {
		value := w.wire.Padding[w.padding]
		w.padding++
		return w.operationFailure(w.WriteBitString(value, width), 0, InvalidValue)
	}
	return w.operationFailure(w.WriteUint(0, width), 0, InvalidValue)
}
func (w *Writer) checkFinal() error {
	if w.stateErr != nil {
		return w.OperationError(InvalidValue, w.stateErrPath, 0, w.stateErr)
	}
	if w.bounds != nil {
		return w.operationFailure(fmt.Errorf("unclosed length limit"), 0, InvalidValue)
	}
	_, err := w.logicalPosition()
	return err
}

func (w *Writer) Finish(tail BitString) ([]byte, error) {
	if err := w.checkFinal(); err != nil {
		return nil, err
	}
	if !tail.valid() {
		return nil, w.operationFailure(errors.New("invalid tail"), 0, InvalidValue)
	}
	if w.wire.sealed {
		if err := w.validateSemantic(); err != nil {
			return nil, w.operationFailure(err, 0, InvalidValue)
		}
		if !sameBits(tail, w.wire.Tail) {
			return nil, w.operationFailure(fmt.Errorf("wire tail length differs from received boundary"), 0, InvalidValue)
		}
	}
	if tail.BitLength > 0 {
		if err := w.WriteBitString(tail, tail.BitLength); err != nil {
			return nil, w.operationFailure(err, 0, InvalidValue)
		}
	}
	if w.bits%8 != 0 {
		// TS 24.007 V20.0.0 Annex B.1.2.1 Rule B7:
		// octet completion outside an explicit <spare padding>
		// construct uses zero bits. WritePadding alone emits L.
		for w.bits%8 != 0 {
			if err := w.put(0); err != nil {
				return nil, w.operationFailure(err, 0, InvalidValue)
			}
		}
	}
	return w.Bytes()
}
func (w *Writer) Bytes() ([]byte, error) {
	if err := w.checkFinal(); err != nil {
		return nil, err
	}
	if w.wire.sealed {
		if err := w.validateState(); err != nil {
			return nil, w.operationFailure(err, 0, InvalidValue)
		}
		if w.bits != w.wire.TransmittedBits {
			return nil, w.operationFailure(fmt.Errorf("encoded length %d differs from transmitted %d", w.bits, w.wire.TransmittedBits), 0, InvalidValue)
		}
	}
	if w.bits%8 != 0 {
		return nil, w.operationFailure(fmt.Errorf("encoded %d bits is not octet-aligned", w.bits), 0, InvalidValue)
	}
	return append([]byte(nil), w.bytes...), nil
}

func (w *Writer) validateSemantic() error { return w.validateValueSemantic(true) }
func (w *Writer) validateValueSemantic(octets bool) error {
	if err := w.validateValueState(octets); err != nil {
		return err
	}
	if w.bits != w.wire.BitsConsumed || w.virtual-w.virtualBase != w.wire.ImplicitZeros || w.implicitSpan != len(w.wire.ImplicitSpans) {
		return fmt.Errorf("encoded semantic boundary %d+%d differs from received %d+%d", w.bits, w.virtual, w.wire.BitsConsumed, w.wire.ImplicitZeros)
	}
	return nil
}

func (w *Writer) validateState() error { return w.validateValueState(true) }
func (w *Writer) validateValueState(octets bool) error {
	if w.wire.TransmittedBits < 0 || w.wire.TransmittedBits > maxBits || (octets && w.wire.TransmittedBits%8 != 0) || w.wire.BitsConsumed < 0 || w.wire.BitsConsumed > w.wire.TransmittedBits || w.wire.ImplicitZeros < 0 || w.wire.ImplicitZeros > w.limits.bits()-w.wire.TransmittedBits-w.virtualBase || w.wire.Tail.BitLength < 0 || w.wire.Tail.BitLength > maxBits {
		return fmt.Errorf("inconsistent received wire boundary or tail")
	}
	if w.wire.Tail.BitLength != w.wire.TransmittedBits-w.wire.BitsConsumed || !w.wire.Tail.valid() {
		return fmt.Errorf("inconsistent received wire boundary or tail")
	}
	count, end := 0, 0
	for _, span := range w.wire.ImplicitSpans {
		if span.Count <= 0 || span.Count > maxBits || span.At < end || span.At > maxBits-span.Count || count > maxBits-span.Count {
			return fmt.Errorf("inconsistent inferred-zero span")
		}
		count += span.Count
		end = span.At + span.Count
	}
	if count != w.wire.ImplicitZeros {
		return fmt.Errorf("inconsistent inferred-zero count")
	}
	if w.spare != len(w.wire.Spare) || w.padding != len(w.wire.Padding) || w.terminal != len(w.wire.Terminal) {
		return fmt.Errorf("unconsumed received spare, padding, or terminal state")
	}
	for path, points := range w.wire.TruncatedAt {
		if w.truncationIndex[path] != len(points) {
			return fmt.Errorf("unused truncation point %s", path)
		}
	}
	for path, counts := range w.wire.SpareCounts {
		if w.spareCountIndex[path] != len(counts) {
			return fmt.Errorf("unused spare count %s", path)
		}
	}
	return nil
}

// ValidateOutput checks a non-writer wrapper against its received boundary.
// Wrapper encoders still construct every byte from typed fields and wire state.
func (wire WireInfo) ValidateOutput(encoded []byte, consumed int) error {
	if !wire.sealed {
		return nil
	}
	w := NewWriter()
	w.WithWire(wire)
	if len(encoded) > maxBits/8 || wire.TransmittedBits != len(encoded)*8 || consumed != wire.BitsConsumed {
		return fmt.Errorf("inconsistent wrapper wire boundary or tail")
	}
	if len(wire.Spare) != 0 || len(wire.Padding) != 0 || len(wire.Terminal) != 0 || len(wire.TruncatedAt) != 0 || len(wire.SpareCounts) != 0 || wire.ImplicitZeros != 0 || len(wire.ImplicitSpans) != 0 {
		return fmt.Errorf("unexpected wrapper wire state")
	}
	if err := w.validateState(); err != nil {
		return err
	}
	for i := 0; i < wire.Tail.BitLength; i++ {
		got := (encoded[(consumed+i)/8] >> (7 - uint((consumed+i)%8))) & 1
		want := (wire.Tail.Bytes[i/8] >> (7 - uint(i%8))) & 1
		if got != want {
			return fmt.Errorf("wrapper tail differs from wire state")
		}
	}
	return nil
}

// LHBit returns the L/H value at the absolute bit position. TS 24.007
// V20.0.0 Annex B §B.1.2.2 and TS 44.018 V19.0.0 §10.5.2.32 use the
// octet-aligned 0x2b pattern for position-relative L/H constraints.
func LHBit(symbol rune, position int) (uint8, error) {
	if position < 0 || (symbol != 'L' && symbol != 'H') {
		return 0, &DecodeError{Kind: InvalidSchema, Offset: position, Detail: "invalid L/H coordinate or symbol"}
	}
	return literalBit(symbol, position), nil
}

func literalBit(symbol rune, position int) uint8 {
	// TS 24.007 V20.0.0 Annex B §B.1.2.2 and TS 44.060 V19.0.0
	// §11: L is the bit in octet-aligned 0x2b; H is its complement.
	// Wireshark packet-csn1.c and pycrate_csn1/csnobj.py agree.
	padding := uint8((0x2b >> (7 - uint(position%8))) & 1)
	switch symbol {
	case '0':
		return 0
	case '1':
		return 1
	case 'L':
		return padding
	case 'H':
		return padding ^ 1
	default:
		return 2
	}
}

func bitsAt(data []byte, start, count int) BitString {
	if len(data) > maxBits/8 || start < 0 || count <= 0 || start > len(data)*8 || count > len(data)*8-start {
		return BitString{}
	}
	out := make([]byte, (count+7)/8)
	src := data[start/8 : (start+count+7)/8]
	if shift := start % 8; shift == 0 {
		copy(out, src)
	} else {
		for i := range out {
			out[i] = src[i] << shift
			if i+1 < len(src) {
				out[i] |= src[i+1] >> (8 - shift)
			}
		}
	}
	if rem := count % 8; rem != 0 {
		out[len(out)-1] &= 0xff << (8 - rem)
	}
	return BitString{Bytes: out, BitLength: count}
}

// TrailingBits retains received bits beyond a decoded value boundary.
// TS 24.008 V20.1.0 §10.5.5.12a bounds MS RA capability at 50
// octets; any accepted excess carrier padding is outside that value.
func TrailingBits(data []byte, consumed int) BitString {
	if len(data) > maxBits/8 || consumed < 0 || consumed > len(data)*8 {
		return BitString{}
	}
	return bitsAt(data, consumed, len(data)*8-consumed)
}

// ReceivedBits reports the original whole-message extent when encoding a
// decoded value. TS 44.018 V19.0.0 §9.1.55 permits a shorter pre-Rel-8
// bitmap only when the trailing no-report positions did not fit.
func (w *Writer) ReceivedBits() (int, bool) {
	return w.wire.TransmittedBits, w.wire.sealed
}
