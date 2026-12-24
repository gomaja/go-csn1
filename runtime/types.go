// Package runtime supplies bounded bit operations for generated CSN.1 codecs.
package runtime

import (
	"errors"
	"fmt"
	"strings"
)

// ErrEmptyValue means a named rest-octet value is absent from the containing
// message. TS 44.018 V19.0.0 §10.5.2.16 permits a zero-octet IE length,
// while its printed CSN.1 grammar begins with a required discriminator.
var ErrEmptyValue = errors.New("empty CSN.1 value")

// ErrUnsupported identifies a named value whose printed grammar cannot be
// selected from its bytes without information outside that value.
var ErrUnsupported = errors.New("unsupported CSN.1 value")

// ErrContextRequired identifies a value whose alternatives are selected by
// a field in its containing message (TS 44.018 V19.0.0 §10.5.2.35), or whose
// extent is the rest of the containing value: Non-GSM container length code
// 31 fills the enclosing SI 18/SI 20 value (§10.5.2.37h table 10.5.2.37h.1).
var ErrContextRequired = errors.New("CSN.1 context required")

type ContextRequiredError struct{ Standard, Clause, Name string }

func (e *ContextRequiredError) Error() string {
	return fmt.Sprintf("%s §%s <%s>: %s", e.Standard, e.Clause, e.Name, ErrContextRequired)
}

func (e *ContextRequiredError) Unwrap() error { return ErrContextRequired }

// SI4ACS is the ACS bit in the containing SI4 message. TS 44.018 V19.0.0
// §10.5.2.35 selects SI7/SI8's O+S layout for one and S-only for zero.
type SI4ACS uint8

const (
	SI4ACSZero SI4ACS = 0
	SI4ACSOne  SI4ACS = 1
)

func (c SI4ACS) Valid() bool { return c == SI4ACSZero || c == SI4ACSOne }

// BitString is an MSB-first bit sequence. Unused low bits in the last byte
// are ignored; BitLength is the exact number of significant bits.
type BitString struct {
	Bytes     []byte
	BitLength int
}

type Decoded[T any] struct {
	Value        T
	BitsConsumed int
	Tail         BitString
}

// Descriptor identifies a definition by published specification, clause and
// printed name and publication context. Version is metadata and never part of the lookup key.
type Descriptor struct {
	Standard, Version, Clause, Name string
	// Context is the opaque, exact publication context; empty means unqualified.
	Context string
	// MaxOctets is the finite canonical octet ceiling, or zero if unknown.
	MaxOctets int
	// SourceOrigin is the absolute block bit at which content starts in the
	// owned readers used by DecodeBits and DecodeBitsWithReport. Zero starts
	// at bit zero. It does not reposition a caller-owned DecodeFrom reader.
	// TS 24.007 V20.0.0 Annex B §B.1.2.2 makes L/H position-dependent;
	// TS 44.060 V19.0.0 §§10.3.1–10.3.2, 11.2.0.1–11.2.0.2 place ordinary
	// control-message content after the MAC header and message selector.
	SourceOrigin int
	Extent       Extent
	Decode       func([]byte) (any, error)
	// DecodeFrom returns the same value and error as Decode when the reader's
	// containing limit covers exactly the input, except where only that limit
	// supplies an extent the definition needs. TS 44.018 §10.5.2.37h's
	// Non-GSM Message struct with NR OF CONTAINER OCTETS 31 needs its
	// enclosing value extent. When the limit ends inside a component of the
	// truncated concatenation of a length-delimited description, the reader
	// keeps the complete components before it and ignores the cut one
	// (TS 44.060 V19.0.0 §11.1.4.4), where Decode reports truncated input.
	// Without a containing limit, the tail belongs to the caller; definitions
	// that need the value's extent return an error wrapping ErrContextRequired.
	DecodeFrom func(*Reader) (any, error)
	// DecodeWithCollector preserves the byte entry point policy while using an optional collector.
	DecodeWithCollector            func([]byte, *Collector) (any, error)
	DecodeWithCollectorWithContext func([]byte, *Collector, SI4ACS) (any, error)
	Encode                         func(any) ([]byte, error)
	Canonical                      func(any) ([]byte, error)
	CanonicalAtLength              func(any, int) ([]byte, error)
	DecodeWithContext              func([]byte, SI4ACS) (any, error)
	DecodeFromWithContext          func(*Reader, SI4ACS) (any, error)
	CanonicalAtLengthWithContext   func(any, int, SI4ACS) ([]byte, error)
	EncodeWithContext              func(any, SI4ACS) ([]byte, error)
	CanonicalWithContext           func(any, SI4ACS) ([]byte, error)
}

type ErrorKind string

const (
	Truncated           ErrorKind = "truncated"
	InvalidBranch       ErrorKind = "invalid-branch"
	ReservedAlternative ErrorKind = "reserved-alternative"
	InvalidValue        ErrorKind = "invalid-value"
	Limit               ErrorKind = "limit"
	InvalidSchema       ErrorKind = "invalid-schema"
)

type DecodeError struct {
	Kind         ErrorKind
	Offset       int
	Path, Detail string
}

// ExtentError reports a missing caller-supplied extent (Required: the
// definition has no standalone maximum), or an encoding or requested length,
// Actual octets, outside a source-defined or caller-supplied octet extent.
// A plain encoder checks its definition's minimum and maximum separately, so
// a zero Maximum there means only the minimum was checked.
type ExtentError struct {
	Actual, Minimum, Maximum int
	Required                 bool
}

func (e *ExtentError) Error() string {
	if e.Required {
		return "CSN.1 canonical encoding requires an explicit containing-message length"
	}
	if e.Maximum == 0 && e.Minimum > 0 {
		return fmt.Sprintf("CSN.1 extent %d below minimum %d octets", e.Actual, e.Minimum)
	}
	return fmt.Sprintf("CSN.1 extent %d outside %d..%d octets", e.Actual, e.Minimum, e.Maximum)
}

// ErrBoundConflict identifies a typed value that cannot be encoded within a
// bound enclosing it. Every *BoundError unwraps to it.
var ErrBoundConflict = errors.New("CSN.1 value conflicts with its enclosing bound")

// BoundKind names the bound that a typed value conflicts with.
type BoundKind string

const (
	// LengthBound is a length-delimited value such as TS 44.060 V19.0.0
	// §12.24 "< bit (val(Extension Length) + 1) & … >", or a fixed-size
	// value such as the TS 44.018 V19.0.0 §10.5.2.37h 20-octet SI 18 value.
	LengthBound BoundKind = "length"
	// CanonicalTarget is the explicit extent of a canonical encoding.
	CanonicalTarget BoundKind = "canonical-target"
	// ReceivedTruncation is the truncation point recorded when a value was
	// decoded (TS 44.060 V19.0.0 §11.1.4.4, TS 44.018 V19.0.0 §8.9).
	ReceivedTruncation BoundKind = "received-truncation"
)

// BoundError reports a typed value that does not fit a bound enclosing it.
// For example, a GPRS Cell Options Extension Length that is too short for a
// nonzero later field (TS 44.060 V19.0.0 §12.24): the truncated
// concatenation must end at the length, and only zero components may be
// omitted. Path is the encoder path at the conflict, Field the conflicting
// field or component, Limit the bound and Position the bits written so far,
// both counted from the start of the encoding. Limit and Position are never
// negative: a value that needs a containing message which is absent reports
// ErrContextRequired instead, because there is no bound to name.
type BoundError struct {
	Kind            BoundKind
	Path, Field     string
	Detail          string
	Limit, Position int
}

func (e *BoundError) Error() string {
	location := errorPath(e.Path, e.Field)
	if location == "" {
		return fmt.Sprintf("CSN.1 %s bound (limit %d) at bit %d: %s", e.Kind, e.Limit, e.Position, e.Detail)
	}
	return fmt.Sprintf("CSN.1 %s bound (limit %d) at bit %d in %s: %s", e.Kind, e.Limit, e.Position, location, e.Detail)
}

func (e *BoundError) Unwrap() error { return ErrBoundConflict }

// ErrFallbackKnown identifies ignored fallback bits that the decoder would
// read through the known arm. Every *FallbackError unwraps to it.
var ErrFallbackKnown = errors.New("CSN.1 ignored fallback bits decode through the known arm")

// FallbackError reports an ignored fallback value whose bits decode through
// the known arm, so its encoding would not decode back to it. TS 44.060
// V19.0.0 §12.24 and TS 44.018 V19.0.0 §10.5.2.33b print { <known> !
// <ignored> }: the decoder tries the known arm first and keeps the bits as
// ignored only when it fails. Path is the encoder path of the fallback and
// Position the bit offset, from the start of the encoding, where the
// ignored bits start.
type FallbackError struct {
	Path     string
	Position int
}

func (e *FallbackError) Error() string {
	return fmt.Sprintf("CSN.1 ignored fallback bits at %s (bit %d) decode through the known arm", e.Path, e.Position)
}

func (e *FallbackError) Unwrap() error { return ErrFallbackKnown }

// PreferTruncation retains the deepest truncated choice arm. TS 24.007
// V20.0.0 Annex B §B.1.1.4 defines the union of matching alternatives. When
// none matches, this runtime retains the deepest input boundary as its diagnostic.
// ErrLHPositionUndefined takes priority, even in a non-selected trial arm:
// accepting another arm would hide an evaluation without a source-defined position.
// A resource limit also takes priority over an ordinary arm mismatch.
func PreferTruncation(current, candidate error) error {
	if IsLimitError(current) {
		return current
	}
	if IsLimitError(candidate) {
		return candidate
	}
	if next, ok := candidate.(*deferredFailure); ok {
		if previous, yes := current.(*deferredFailure); yes {
			if previous.lh {
				return current
			}
			if next.lh {
				return candidate
			}
			if next.cause.Kind == Truncated && next.cause.Offset > previous.cause.Offset {
				return candidate
			}
			return current
		}
		if current == nil {
			if next.lh || next.cause.Kind == Truncated {
				return candidate
			}
			return nil
		}
	}

	if IsLHPositionUndefined(current) {
		return current
	}
	if IsLHPositionUndefined(candidate) {
		return candidate
	}
	kind, offset, ok := choiceFailurePosition(candidate)
	if !ok || kind != Truncated {
		return current
	}
	_, previous, exists := choiceFailurePosition(current)
	if !exists || offset > previous {
		return candidate
	}
	return current
}

func (e *DecodeError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("CSN.1 %s at bit %d: %s", e.Kind, e.Offset, e.Detail)
	}
	return fmt.Sprintf("CSN.1 %s at bit %d in %s: %s", e.Kind, e.Offset, e.Path, e.Detail)
}

// Expression names are ASCII in the published sources. Normalize them with
// one allocation; preserve the existing Unicode and invalid-UTF-8 behavior.
func key(name string) string {
	if strings.HasPrefix(name, "\x00") {
		return name
	}
	canonical := true
	space := true
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 128 {
			return strings.ToLower(strings.Join(strings.Fields(name), " "))
		}
		white := c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
		if c >= 'A' && c <= 'Z' || white && (c != ' ' || space || i == len(name)-1) {
			canonical = false
		}
		space = white
	}
	if canonical {
		return name
	}
	var b strings.Builder
	b.Grow(len(name))
	pending := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			if b.Len() > 0 {
				pending = true
			}
			continue
		}
		if pending {
			b.WriteByte(' ')
			pending = false
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// Keep the map-copy loop in one compiled body instead of expanding it in each
// binding-state caller.
//
//go:noinline
func cloneVars(input map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(input))
	for k, v := range input {
		out[k] = v
	}
	return out
}

// Source identifies the exact published rule used by a codec.
type Source struct{ Standard, Version, Clause, Table string }

// Extent bounds canonical source bits, excluding framing, octet completion and Tail.
// MinimumBits may be conservative; finite zero differs from an unknown maximum.
type Extent struct {
	MinimumBits, MaximumBits    int
	Finite, Fixed, NeedsContext bool
	Source                      Source
}

// Location is absolute from the caller's reader or writer origin. A bit
// offset of -1 means the operation failed before any bit existed.
type Location struct {
	Path             string
	BitOffset, Width int
	Source           Source
}

// OperationError adds operation and source information while retaining the
// original typed cause and sentinel identities through Unwrap.
type OperationError struct {
	Operation string
	Kind      ErrorKind
	Location  Location
	Cause     error
	Detail    string
}

func (e *OperationError) Error() string {
	where := ""
	if e.Location.BitOffset >= 0 {
		where = fmt.Sprintf(" at bit %d", e.Location.BitOffset)
	}
	if e.Location.Path != "" {
		where += " in " + e.Location.Path
	}
	detail := e.Detail
	if detail == "" && e.Cause != nil {
		detail = operationCauseDetail(e.Cause, e)
	} else if inner, ok := e.Cause.(*OperationError); ok && inner.Detail == detail {
		detail = causeFacts(inner.Operation, inner.Kind, inner.Location, detail, e)
	}
	return fmt.Sprintf("CSN.1 %s %s%s: %s", e.Operation, e.Kind, where, detail)
}
func (e *OperationError) Unwrap() error { return e.Cause }
