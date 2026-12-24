package registry

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
	"github.com/gomaja/go-csn1/ts24008/classmark"
	"github.com/gomaja/go-csn1/ts36331/uecapability"
	"github.com/gomaja/go-csn1/ts44018/measurement"
	"github.com/gomaja/go-csn1/ts44018/restoctets"
	"github.com/gomaja/go-csn1/ts44060/controlmessages"
	"github.com/gomaja/go-csn1/ts44060/ies"
)

func BenchmarkTypedCodec(b *testing.B) {
	benchmarkCodec(b, "GERAN-PS", "1000", uecapability.DecodeGERANPS, uecapability.EncodeGERANPS)
	benchmarkCodec(b, "GERAN-CS", "330320000000", uecapability.DecodeGERANCS, uecapability.EncodeGERANCS)
	benchmarkCodec(b, "Classmark2", "a08041", classmark.DecodeClassmark2ValuePart, classmark.EncodeClassmark2ValuePart)
	benchmarkCodec(b, "SI13RestOctets", "e1b88bbdf784a1a279df24ba4896ad235775bf40", restoctets.DecodeSI13RestOctets, restoctets.EncodeSI13RestOctets)
	benchmarkCodec(b, "GPRSCellOptions", "00002300", ies.DecodeGPRSCellOptionsIE, ies.EncodeGPRSCellOptionsIE)
	benchmarkCodec(b, "MeasurementResults", "a826269e1daa1cc00000000000000000", measurement.DecodeMeasurementResultsContents, measurement.EncodeMeasurementResultsContents)
	benchmarkCodec(b, "PacketPDCHRelease", "2aaacacacacacacacacacacacacacacacacacacacac0", controlmessages.DecodePacketPDCHReleaseMessageContent, controlmessages.EncodePacketPDCHReleaseMessageContent)
}

func benchmarkCodec[T any](b *testing.B, name, input string, decode func([]byte) (runtime.Decoded[T], error), encode func(T) ([]byte, error)) {
	b.Helper()
	data, err := hex.DecodeString(input)
	if err != nil {
		b.Fatal(err)
	}
	d, err := decode(data)
	if err != nil {
		b.Fatal(err)
	}
	if replay, err := encode(d.Value); err != nil || !bytes.Equal(replay, data) {
		b.Fatalf("%s replay %x, want %x, error %v", name, replay, data, err)
	}
	b.Run(name+"/Decode", func(b *testing.B) {
		for b.Loop() {
			if _, err := decode(data); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run(name+"/Replay", func(b *testing.B) {
		for b.Loop() {
			if _, err := encode(d.Value); err != nil {
				b.Fatal(err)
			}
		}
	})
}
