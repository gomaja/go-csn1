package controlblock

import "github.com/gomaja/go-csn1/runtime"

// MessageDefinition binds the source clause to the selector and its map.
// Only ResolveMessage constructs a usable definition.
type MessageDefinition struct {
	clause    string
	selector  uint64
	width     int
	mode      runtime.RLCMACMode
	direction runtime.RLCMACDirection
}

// TS 44.060 V19.0.0 §§11.2.0.1–2. Keys are the exact clause suffix
// following 11.2. The selector alone is ambiguous across these maps.
var downlink = map[string]uint64{
	"1": 33, "4": 1, "7": 2, "9b": 3, "10": 34, "11": 35, "12": 4, "13": 5, "14": 36, "15": 6,
	"31": 7, "26": 8, "28": 9, "29": 10, "2a": 11, "9e": 12, "17a": 13, "5b": 14, "7a": 15,
	"29a": 16, "31a": 17, "41": 19, "39": 20, "43": 21, "45": 22, "46": 23, "8": 37,
	"18": 49, "19": 50, "20": 51, "21": 52, "23": 54, "23a": 48, "23b": 56, "24": 57,
	"25": 55, "25a": 58, "21a": 60, "21b": 61, "25b": 62, "25c": 40, "17c": 32,
	"36": 39, "37": 41, "39a": 42, "40": 43, "42": 44, "47": 45,
}
var uplink = map[string]uint64{
	"3": 0, "2": 1, "6": 2, "8b": 3, "9": 4, "9d": 10, "16": 5, "9c": 6, "17": 7, "6a": 8,
	"6e": 17, "6f": 18, "30a": 9, "32": 11, "3a": 12, "17b": 13, "35": 14, "38": 15, "6d": 16, "48": 19,
}
var ecDownlink = map[string]uint64{"49": 17, "52": 1, "54": 2, "55": 3, "56": 4, "57": 5, "58": 6, "59": 7, "53": 18}
var ecUplink = map[string]uint64{"50": 1, "51": 2}
var ecHigher = map[string]uint64{"61": 1, "60": 2}

// ResolveMessage accepts only published clauses in the selected map.
// A missing coverage class cannot select a default EC uplink map.
func ResolveMessage(ctx runtime.RLCMACContext, clause string) (MessageDefinition, error) {
	width, err := SelectorWidth(ctx)
	if err != nil {
		return MessageDefinition{}, err
	}
	table := downlink
	switch {
	case ctx.Mode == runtime.RLCMACDBPSCH:
		return MessageDefinition{}, unsupportedCarrier()
	case ctx.Mode == runtime.RLCMACEC && ctx.Direction == runtime.RLCMACDownlink:
		table = ecDownlink
	case ctx.Mode == runtime.RLCMACEC && width == 3:
		table = ecHigher
	case ctx.Mode == runtime.RLCMACEC:
		table = ecUplink
	case ctx.Direction == runtime.RLCMACUplink:
		table = uplink
	}
	const prefix = "11.2."
	if len(clause) > len(prefix) && clause[:len(prefix)] == prefix {
		if selector, ok := table[clause[len(prefix):]]; ok {
			return MessageDefinition{clause, selector, width, ctx.Mode, ctx.Direction}, nil
		}
	}
	return MessageDefinition{}, segmentFailure(0, 0, "11.2.0", "unknown message clause for selector map")
}

// Reassemble checks a resolved message against its received selector and
// source permissions. messageBits includes the selector and octet completion,
// excluding final filler octets. Obtain this boundary from the message codec.
// TS 44.060 V19.0.0 §9.1.12a permits filler only in the final segment and
// forbids extended segmentation when ordinary segmentation suffices.
func Reassemble(ctx runtime.RLCMACContext, definition MessageDefinition, segments []Segment, messageBits int) (ReassembledMessage, error) {
	var zero ReassembledMessage
	m, err := Concatenate(ctx, segments)
	if err != nil {
		return zero, err
	}
	expected, err := ResolveMessage(ctx, definition.clause)
	if err != nil || expected != definition {
		return zero, segmentFailure(0, 0, "11.2.0", "definition disagrees with selector map")
	}
	r, err := runtime.NewReaderBits(m.Bytes, m.BitLength, nil)
	if err != nil {
		return zero, err
	}
	selector, err := r.ReadReceivedUint(definition.width)
	if err != nil || selector != definition.selector {
		return zero, segmentFailure(0, 0, definition.clause, "MESSAGE_TYPE disagrees with resolved definition")
	}
	if segments[0].Format == CS3 && definition.clause != "11.2.48" {
		return zero, segmentFailure(0, 0, "10.3", "CS-3 control contents require §11.2.48")
	}
	maximum, err := segmentationMaximum(ctx, definition.clause, len(segments))
	if err != nil {
		return zero, &SegmentError{Clause: definition.clause, Detail: err.Error(), Cause: err}
	}
	if len(segments) > maximum {
		return zero, segmentFailure(0, 0, definition.clause, "segmentation exceeds this message's source permission")
	}
	last := len(segments) - 1
	if messageBits < definition.width || messageBits > m.BitLength || messageBits <= m.BitLength-segments[last].Contents.BitLength || (m.BitLength-messageBits)%8 != 0 {
		return zero, segmentFailure(last, 0, "9.1.12a", "invalid semantic boundary or filler outside final block")
	}
	if len(segments) > 2 {
		// In the ordinary two-block form the second block has FS=1
		// and no RBSNe/FSe octet (§10.3.1.1 figure 10.3.1.1.1).
		ordinary := segments[0].Contents.BitLength + segments[1].Contents.BitLength + 8
		if messageBits <= ordinary {
			return zero, segmentFailure(1, 6, "9.1.12a", "extended segmentation unnecessary")
		}
	}
	return m, nil
}
