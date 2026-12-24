package runtime

import (
	"fmt"
	"sync/atomic"
)

// Limits tightens operational ceilings. Zero selects the runtime default.
// Bit coordinates include the source origin. MaxWork bounds component entries
// across all trials, including discarded alternatives and writer fallback
// checks. MaxDepth bounds active component and length nesting separately.
// Diagnostics have separate visit budgets.
type Limits struct {
	MaxBits, MaxDepth, MaxWork, MaxEvents, MaxPathBytes int
}

// DiagnosticOptions applies independently to each diagnostic stream.
// Work includes discarded trials. Events count only the retained branch.
type DiagnosticOptions struct {
	Receiver                         bool
	MaxWork, MaxEvents, MaxPathBytes int
}

// DecodeOptions is copied at construction. The collector, when supplied,
// belongs to this decode session. Grammar rules control zero extension.
type DecodeOptions struct {
	Limits       Limits
	Diagnostics  DiagnosticOptions
	SourceOrigin int
	Collector    *Collector
}

// EncodeOptions selects fresh encoding by default. A sealed Wire selects
// replay and a canonical Wire selects fresh canonical encoding.
type EncodeOptions struct {
	Limits Limits
	Wire   WireInfo
}

var defaultLimits = Limits{maxBits, 128, maxBits, maxBits, maxBits * 128}

func ceiling(n, limit int) int {
	if n == 0 {
		return limit
	}
	return n
}
func (l Limits) validated() (Limits, error) {
	out := Limits{ceiling(l.MaxBits, maxBits), ceiling(l.MaxDepth, 128), ceiling(l.MaxWork, maxBits), ceiling(l.MaxEvents, maxBits), ceiling(l.MaxPathBytes, maxBits*128)}
	if out.MaxBits < 1 || out.MaxBits > maxBits || out.MaxDepth < 1 || out.MaxDepth > 128 || out.MaxWork < 1 || out.MaxWork > maxBits || out.MaxEvents < 1 || out.MaxEvents > maxBits || out.MaxPathBytes < 1 || out.MaxPathBytes > maxBits*128 {
		return Limits{}, fmt.Errorf("invalid runtime limits")
	}
	return out, nil
}

// NewReaderWithOptions starts a decode with an explicit significant extent.
func NewReaderWithOptions(data []byte, bits int, opts DecodeOptions) (*Reader, error) {
	l, err := opts.Limits.validated()
	if err != nil {
		return nil, err
	}
	d := opts.Diagnostics
	if d.MaxWork < 0 || d.MaxWork > maxBits+128 || d.MaxEvents < 0 || d.MaxEvents > maxBits || d.MaxPathBytes < 0 || d.MaxPathBytes > maxBits*128 {
		return nil, fmt.Errorf("invalid diagnostic limits")
	}
	r, err := NewReaderBitsAt(data, bits, opts.SourceOrigin, nil)
	if err != nil {
		return nil, err
	}
	if r.end > l.MaxBits {
		return nil, r.fail(Limit, "content exceeds configured bit limit")
	}
	r.limits = &l
	if c := opts.Collector; c != nil {
		if d.Receiver && c.receiver == nil {
			c.receiver = new(receiverState)
		}
		r.attachCollector(c)
		c.budget.tighten(l, d)
		if c.receiver != nil {
			c.receiver.budget.tighten(l, d)
		}
	} else if d.Receiver {
		return nil, fmt.Errorf("receiver diagnostics require a collector")
	}
	return r, nil
}

// NewWriterWithOptions creates an independent encoding session.
func NewWriterWithOptions(opts EncodeOptions) (*Writer, error) {
	l, err := opts.Limits.validated()
	if err != nil {
		return nil, err
	}
	w := NewWriter()
	w.limits = &l
	wire := opts.Wire
	if wire.targetSet && (wire.targetBits < 0 || wire.targetBits > l.MaxBits) || wire.sealed && (wire.TransmittedBits < 0 || wire.TransmittedBits > l.MaxBits || wire.ImplicitZeros < 0 || wire.ImplicitZeros > l.MaxBits-wire.TransmittedBits) {
		return nil, w.operationFailure(fmt.Errorf("wire exceeds configured bit limit"), 0, Limit)
	}
	if wire.sealed || wire.canonical {
		w.WithWire(wire)
	}
	return w, nil
}

func (l *Limits) bits() int {
	if l == nil {
		return maxBits
	}
	return l.MaxBits
}
func (l *Limits) depth() int {
	if l == nil {
		return defaultLimits.MaxDepth
	}
	return l.MaxDepth
}
func (l *Limits) work() int {
	if l == nil {
		return maxBits
	}
	return l.MaxWork
}

// Limit frames are immutable. Forking shares the prefix without sharing
// any writable stack storage. An explicit reader root is never a frame.
type limitFrame struct {
	parent  *limitFrame
	end     int
	bounded bool
}

// A counter belongs to the session. Forks keep their own positions and
// diagnostics, but reserving work is irreversible, even on rollback.
type budgetCounter struct{ atomic.Int64 }

func (c *budgetCounter) take(n, limit int) bool {
	for {
		used := c.Load()
		if used > int64(limit-n) {
			return false
		}
		if c.CompareAndSwap(used, used+int64(n)) {
			return true
		}
	}
}
