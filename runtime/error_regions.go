package runtime

import (
	"bytes"
	"errors"
	"slices"
	"strings"
)

// ErrorLabel identifies a printed receiver error arm, not an application
// protocol action. TS 44.060 V19.0.0 §§11.1.2–11.1.3.3.
type ErrorLabel string

const (
	UnknownMessageType          ErrorLabel = "Unknown message type"
	DistributionPartError       ErrorLabel = "Distribution part error"
	AddressInformationPartError ErrorLabel = "Address information part error"
	NonDistributionPartError    ErrorLabel = "Non-distribution part error"
	DBPSCHMessagePartError      ErrorLabel = "DBPSCH message part error"
	MessageEscape               ErrorLabel = "Message escape"
	Ignore                      ErrorLabel = "Ignore"

	// PDCHPairsConfigurationError identifies the printed reserved-designation arm:
	// TS 44.060 V19.0.0 §11.2.7 pp14851,14862; §11.2.7a pp15263,15275;
	// §11.2.31 pp19026,19037; §11.2.31a pp19572,19584; §12.5.5 pp22504,22514;
	// §12.48a.2 pp24701,24712; §12.48a.5 pp24921,24932;
	// TS 44.018 V19.0.0 §10.5.2.25e pp18316,18328.
	PDCHPairsConfigurationError ErrorLabel = "PDCH pairs configuration error"
	// FrequencyparametersError identifies the printed reserved-designation arm
	// in TS 44.060 V19.0.0 §11.2.37 p20100.
	FrequencyparametersError ErrorLabel = "Frequency parameters error"
	// FrequencyParametersError identifies the capitalized printed reserved-designation arm:
	// TS 44.060 V19.0.0 §11.2.7 p14874; §11.2.7a p15242; §11.2.29 p18212;
	// §11.2.29a p18611; §11.2.31 p19048; §11.2.31a p19559; §12.42a p23904.
	FrequencyParametersError ErrorLabel = "Frequency Parameters error"
	// TBFModeError identifies the printed reserved-designation arm in
	// TS 44.060 V19.0.0 §12.48 p24544 and §12.64 p25616.
	TBFModeError ErrorLabel = "TBF mode error"
)

func (label ErrorLabel) valid() bool {
	switch label {
	case UnknownMessageType, DistributionPartError, AddressInformationPartError, NonDistributionPartError, DBPSCHMessagePartError, MessageEscape, Ignore, PDCHPairsConfigurationError, FrequencyparametersError, FrequencyParametersError, TBFModeError:
		return true
	}
	return false
}

// ErrorRegionSite identifies a published production and the full sequence
// of grammar components to its error arm. Components are opaque strings,
// including any embedded slashes. Offsets belong to the received value.
type ErrorRegionSite struct {
	Standard, Version, Clause, Definition, Context string
	Source                                         Source
	Components                                     []string
	Label                                          ErrorLabel
}

func (s ErrorRegionSite) valid() bool {
	if !s.Label.valid() || s.Standard == "" || s.Version == "" || s.Clause == "" || s.Definition == "" || s.Source.Standard == "" || s.Source.Version == "" || s.Source.Clause == "" || len(s.Components) == 0 || len(s.Components) > 128 {
		return false
	}
	for _, part := range s.Components {
		if part == "" {
			return false
		}
	}
	return true
}
func (s ErrorRegionSite) same(t ErrorRegionSite) bool {
	return s.Standard == t.Standard && s.Version == t.Version && s.Clause == t.Clause && s.Definition == t.Definition && s.Context == t.Context && s.Source == t.Source && s.Label == t.Label && slices.Equal(s.Components, t.Components)
}

// ErrorRegion is an owned error-arm value. Location.BitOffset identifies the
// end of the accepted enclosing prefix; Bits retains only the selected arm.
// The generated value retains its accepted typed prefix separately. A received
// region may be copied between decoded values at the same path. Replay at
// another parent path is refused; the decoder enters one additional scope for
// the region itself. The current bit offset may differ after prefix edits.
type ErrorRegion struct {
	Label    ErrorLabel
	Location Location
	Bits     BitString
	received errorRegionReceipt
}

// errorRegionReceipt owns an immutable snapshot separate from the editable
// public fields. It exists only for a received error arm, including an empty
// one (TS 44.060 V19.0.0 §§11.1.2–11.1.3).
type errorRegionReceipt struct {
	site      ErrorRegionSite
	parent    []string
	location  Location
	bits      [128]byte
	larger    []byte
	bitLength int
	octets    int
	present   bool
}

// RegionDiagnostic describes a selected error arm. Replay bits belong to the
// typed ErrorRegion, not to a diagnostic collector or an ordinary WireInfo.
type RegionDiagnostic struct {
	Label    ErrorLabel
	Location Location
}

// ReceiverReport owns committed error-region and inferred-zero locations.
// ZeroFill widths identify every inferred bit in logical order; they are
// never received reserved observations. Dropped explicitly marks omissions.
type ReceiverReport struct {
	Regions  []RegionDiagnostic
	ZeroFill []Location
	Dropped  uint64
}

// ReadErrorRegion reads a source-selected error arm at the current accepted
// prefix. width -1 means the active containing end; a nonnegative width leaves
// subsequent fields available. Selection and region nesting belong to the
// generated decoder. TS 44.060 V19.0.0 §§11.1.2–11.1.3 preserve correctly
// recognized prefixes and interpret the selected error label.
func (r *Reader) ReadErrorRegion(site ErrorRegionSite, width int) (ErrorRegion, error) {
	label, source := site.Label, site.Source
	if err := r.Check(); err != nil {
		return ErrorRegion{}, err
	}
	if !site.valid() {
		return ErrorRegion{}, r.fail(InvalidSchema, "invalid receiver error site")
	}
	if width < -1 {
		return ErrorRegion{}, r.fail(InvalidSchema, "invalid receiver error-region width")
	}
	if width > maxBits {
		return ErrorRegion{}, r.fail(Limit, "receiver error-region width exceeds bit limit")
	}
	if width == -1 {
		width = r.end - r.pos
	}
	if width < 0 || width > r.end-r.pos {
		return ErrorRegion{}, r.fail(Truncated, "error region exceeds containing extent")
	}
	start := r.pos
	bits, err := r.ReadBitString(width)
	if err != nil {
		return ErrorRegion{}, err
	}
	region := ErrorRegion{Label: label, Location: Location{Path: strings.Join(r.path, "/"), BitOffset: start, Width: width, Source: source}, Bits: bits}
	site.Components = slices.Clone(site.Components)
	parent := r.path
	if len(parent) > 0 {
		parent = parent[:len(parent)-1]
	}
	region.received = errorRegionReceipt{site: site, parent: slices.Clone(parent), location: region.Location, bitLength: bits.BitLength, octets: len(bits.Bytes), present: true}
	if len(bits.Bytes) <= len(region.received.bits) {
		copy(region.received.bits[:], bits.Bytes)
	} else {
		region.received.larger = append([]byte(nil), bits.Bytes...)
	}
	r.recordReceiver(label, start, width, source, nil)
	return region, nil
}

// Site returns a detached copy of the captured grammar identity.
// A generated encoder supplies its own expected site independently.
func (region ErrorRegion) Site() ErrorRegionSite {
	site := region.received.site
	site.Components = slices.Clone(site.Components)
	return site
}

// WriteErrorRegion replays an unedited arm at its expected site and parent.
func (w *Writer) WriteErrorRegion(site ErrorRegionSite, region ErrorRegion) error {
	receipt := &region.received
	receivedBits := receipt.larger
	if receivedBits == nil {
		receivedBits = receipt.bits[:receipt.octets]
	}
	// The region decoder enters its own scope; its encoder uses the parent.
	// TS 44.060 V19.0.0 §11.1.3.2 applies an error label at the
	// received position. Prefix edits may move its bits, but not its path.
	if w.Canonical() || !receipt.present || !receipt.site.same(site) || !slices.Equal(receipt.parent, w.components) || site.Label != region.Label || receipt.location != region.Location || receipt.bitLength != region.Bits.BitLength || !bytes.Equal(receivedBits, region.Bits.Bytes) {
		return w.operationFailure(errors.New("receiver error region was not received or was edited"), 0, InvalidValue)
	}
	if !region.Label.valid() || region.Location.Width != region.Bits.BitLength {
		return w.operationFailure(errors.New("inconsistent receiver error region"), 0, InvalidValue)
	}
	return w.WriteBitString(region.Bits, region.Bits.BitLength)
}

// IsRegionSyntaxError recognizes wire syntax failures eligible for a printed
// error arm. Resource, schema and required-context failures stay errors.
// Opaque choice handles may be tested while their choice scope is active.
func IsRegionSyntaxError(err error) bool {
	if f, ok := err.(*deferredFailure); ok && f.lh {
		return false
	}
	kind, _, ok := choiceFailurePosition(err)
	if !ok {
		return false
	}
	if _, scoped := err.(*deferredFailure); !scoped && (errors.Is(err, ErrContextRequired) || errors.Is(err, ErrLHPositionUndefined)) {
		return false
	}
	return kind == Truncated || kind == InvalidBranch || kind == InvalidValue
}

// receiverEvent is immutable after publication. Forks share immutable prefixes
// rather than mutable slices; appending and committing never copy the prefix.
type receiverEvent struct {
	previous *receiverEvent
	label    ErrorLabel
	location Location
}

type receiverSnapshot struct {
	head           *receiverEvent
	regions, fills int
	dropped        uint64
}

type receiverBudget struct {
	limit, events, pathBudget int
	visits, pathUsed          budgetCounter
}

func (b *receiverBudget) reset() {
	b.visits.Store(0)
	b.pathUsed.Store(0)
}

type receiverState struct {
	current receiverSnapshot
	budget  *receiverBudget
}

// NewReceiverCollector enables receiver diagnostics as well as the independent
// reserved-value collector. An ordinary Collector collects reserved values only.
// Complete or discard every fork before taking either report or reusing it.
func NewReceiverCollector() *Collector {
	c := new(Collector)
	c.receiver = &receiverState{budget: new(receiverBudget)}
	return c
}

// TakeReceiverReport copies immutable committed locations into owned slices and
// releases their event chain. It never consumes reserved-value observations.
func (c *Collector) TakeReceiverReport() ReceiverReport {
	if c == nil || c.receiver == nil {
		return ReceiverReport{}
	}
	state := c.receiver
	snapshot := state.current
	report := ReceiverReport{Dropped: snapshot.dropped}
	if snapshot.regions != 0 {
		report.Regions = make([]RegionDiagnostic, snapshot.regions)
	}
	if snapshot.fills != 0 {
		report.ZeroFill = make([]Location, snapshot.fills)
	}
	regions, fills := snapshot.regions, snapshot.fills
	for event := snapshot.head; event != nil; event = event.previous {
		if event.label == "" {
			fills--
			report.ZeroFill[fills] = event.location
		} else {
			regions--
			report.Regions[regions] = RegionDiagnostic{Label: event.label, Location: event.location}
		}
	}
	state.current = receiverSnapshot{}

	if state.budget != nil {
		state.budget.reset()
	}
	return report
}

func (r *Reader) recordReceiver(label ErrorLabel, offset, width int, source Source, field []string) {
	if r.collector == nil || r.collector.receiver == nil {
		return
	}
	state := r.collector.receiver
	budget := state.budget

	if !budget.visits.take(1, budget.limit) {
		state.current.dropped++
		return
	}
	if state.current.regions+state.current.fills >= budget.events {
		state.current.dropped++
		return
	}
	path, ok := r.receiverPath(field, budget)
	if !ok {
		state.current.dropped++
		return
	}
	location := Location{Path: path, BitOffset: offset, Width: width, Source: source}
	state.current.head = &receiverEvent{previous: state.current.head, label: label, location: location}
	if label == "" {
		state.current.fills++
	} else {
		state.current.regions++
	}
}

func (r *Reader) receiverPath(field []string, budget *receiverBudget) (string, bool) {
	c := r.collector
	if len(field) > 1 || c.indexDepth > 128 {
		return "", false
	}
	length := 0
	for _, part := range r.path {
		if len(part) > maxBits-length-1 {
			return "", false
		}
		length += len(part) + 1
	}
	for _, part := range field {
		if len(part) > maxBits-length-1 {
			return "", false
		}
		length += len(part) + 1
	}
	for _, scope := range c.indices {
		if scope.index < -1 || len(scope.path) > maxBits-length-24 {
			return "", false
		}
		length += len(scope.path) + 24
	}
	if !budget.pathUsed.take(length, budget.pathBudget) {
		return "", false
	}
	var path strings.Builder
	path.Grow(length)
	for depth := 0; depth <= len(r.path); depth++ {
		for _, scope := range c.indices {
			if scope.depth == depth {
				appendObservationPart(&path, scope.path, scope.index)
			}
		}
		if depth < len(r.path) {
			appendObservationPart(&path, r.path[depth], -1)
		}
	}
	for _, part := range field {
		appendObservationPart(&path, part, -1)
	}
	return path.String(), true
}
