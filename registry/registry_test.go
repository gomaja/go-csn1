package registry

import (
	"bytes"
	"errors"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
	"github.com/gomaja/go-csn1/ts24008/classmark"
	"github.com/gomaja/go-csn1/ts44018/measurement"
	"github.com/gomaja/go-csn1/ts44018/restoctets"
	"github.com/gomaja/go-csn1/ts44060/ies"
)

func TestEveryGeneratedDescriptorRejectsMalformedReader(t *testing.T) {
	oversized := runtime.NewReader(make([]byte, (1<<20)/8+1))
	for _, descriptor := range publishedDescriptors() {
		if descriptor.DecodeFrom == nil {
			continue // Framing wrappers expose only byte-slice entry points.
		}
		if _, err := descriptor.DecodeFrom(oversized); err == nil {
			t.Fatalf("%s §%s %s accepted oversized reader", descriptor.Standard, descriptor.Clause, descriptor.Name)
		}
		if _, err := descriptor.DecodeFrom(nil); err == nil {
			t.Fatalf("%s §%s %s accepted nil reader", descriptor.Standard, descriptor.Clause, descriptor.Name)
		}
	}
}

// Every generated descriptor must round-trip through its direct encoder.
// The fixed corpus covers short truncations, padding, and random branches.
func TestDirectEncoderCorpus(t *testing.T) {
	descriptors := sampleDescriptors(t, publishedDescriptors(), "direct-probe-order.tsv")
	accepted, covered := 0, 0
	for i, descriptor := range descriptors {
		n := checkDirectReplays(t, descriptor, int64(0x5c51+i))
		if n == 0 {
			t.Errorf("no exact replay for %s", sampleKey(descriptor))
			continue
		}
		covered++
		accepted += n
	}
	t.Logf("%d exact replays across %d/%d descriptors", accepted, covered, len(descriptors))
	cm3, err := classmark.DecodeClassmark3ValuePart([]byte{0})
	if err != nil {
		t.Fatal(err)
	}
	cm3.Value.MultibandSupportedChoice.A5Bits.A5Bits.A57 = 1
	if out, err := classmark.EncodeClassmark3ValuePart(cm3.Value); err != nil || !bytes.Equal(out, []byte{0x08}) {
		t.Fatalf("one-octet Classmark 3 edit: %x, %v", out, err)
	}
	emr, err := measurement.DecodeEnhancedMeasurementReport([]byte{0x10, 0x01})
	if err != nil {
		t.Fatal(err)
	}
	emr.Value.Wire.Tail = runtime.BitString{Bytes: []byte{0xaa}, BitLength: 8}
	if _, err := measurement.EncodeEnhancedMeasurementReport(emr.Value); err == nil {
		t.Fatal("invented EMR tail accepted")
	}
}

func checkDirectReplays(t *testing.T, d runtime.Descriptor, seed int64) int {
	t.Helper()
	if d.DecodeWithContext != nil {
		// TS 44.018 §10.5.2.35 supplies the ACS bit for SI7 and SI8.
		raw := bytes.Repeat([]byte{0x2b}, 20)
		for _, acs := range []runtime.SI4ACS{runtime.SI4ACSZero, runtime.SI4ACSOne} {
			value, err := d.DecodeWithContext(raw, acs)
			if err != nil {
				t.Fatalf("%s ACS=%d: %v", sampleKey(d), acs, err)
			}
			if got, err := d.EncodeWithContext(value, acs); err != nil || !bytes.Equal(got, raw) {
				t.Fatalf("%s ACS=%d: replay %x, want %x, error %v", sampleKey(d), acs, got, raw, err)
			}
		}
		return 2
	}
	if d.Standard == "TS 44.018" && d.Clause == "10.5.2.16" && d.Name == "Frequency Parameters, before time" {
		return checkFrequencyReplays(t, d)
	}

	rng := rand.New(rand.NewSource(seed))
	inputs := [][]byte{{0}, {0x2b}, {0xff}, {0x10, 0x01}, {0, 0}, {0x2b, 0x2b}}
	for range 80 {
		b := make([]byte, 1+rng.Intn(12))
		_, _ = rng.Read(b)
		inputs = append(inputs, b)
	}
	// Keep the original short probes and add full-size rest octets, longer
	// control messages, short headers and the framed GERAN-CS container.
	for n := 15; n <= 21; n++ {
		inputs = append(inputs, make([]byte, n), bytes.Repeat([]byte{0x2b}, n))
	}
	inputs = append(inputs, []byte{0x33, 3, 0, 0, 0, 0}, []byte{0x20, 0},
		[]byte{8, 0}, []byte{8, 0, 0}, []byte{0x48}, []byte{1, 0, 0})
	for _, header := range []struct {
		first byte
		size  int
	}{{0x04, 7}, {0x18, 7}, {0x1c, 19}, {0x2c, 21}, {0x34, 12}} {
		b := make([]byte, header.size)
		b[0] = header.first
		inputs = append(inputs, b)
	}
	accepted := 0
	for _, input := range inputs {
		decoded, err := d.Decode(input)
		if err != nil {
			continue
		}
		encoded, err := d.Encode(decoded)
		if err != nil && d.Standard == "TS 36.331" {
			// Framing wrappers accept the concrete value in the registry.
			encoded, err = d.Encode(reflect.ValueOf(decoded).FieldByName("Value").Interface())
		}
		if err != nil || !bytes.Equal(encoded, input) {
			t.Fatalf("%s input=%x encoded=%x err=%v", sampleKey(d), input, encoded, err)
		}
		accepted++
	}
	return accepted
}

// TS 44.018 §10.5.2.16 selects the arm by a preceding length. Only the
// reader and writer entry points can bind it for this nested definition.
func checkFrequencyReplays(t *testing.T, d runtime.Descriptor) int {
	t.Helper()
	const length = "Length of frequency parameters"
	for _, raw := range [][]byte{nil, {0, 0}} {
		r, err := runtime.NewReaderBits(raw, 8*len(raw), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Set(length, uint64(len(raw)))
		decoded, err := d.DecodeFrom(r)
		if err != nil {
			t.Fatalf("%s input=%x: %v", sampleKey(d), raw, err)
		}
		w := runtime.NewWriter()
		w.Set(length, uint64(len(raw)))
		value := decoded.(runtime.Decoded[restoctets.FrequencyParametersBeforeTime])
		if err := restoctets.EncodeFrequencyParametersBeforeTimeTo(w, value.Value); err != nil {
			t.Fatal(err)
		}
		if got, err := w.Bytes(); err != nil || !bytes.Equal(got, raw) {
			t.Fatalf("%s replay %x, want %x, error %v", sampleKey(d), got, raw, err)
		}
	}
	return 2
}

func FuzzGeneratedDecodeFrom(f *testing.F) {
	entries := sampleDescriptors(f, publishedDescriptors(), "direct-probe-order.tsv")
	for i, entry := range entries {
		if entry.DecodeFrom != nil {
			f.Add(uint16(i), []byte{0x2b, 0x2b})
		}
	}
	f.Fuzz(func(t *testing.T, index uint16, data []byte) {
		if len(data) > 4096 {
			return
		}
		entry := entries[int(index)%len(entries)]
		if entry.DecodeFrom == nil {
			return
		}
		reader := sourceReader(t, entry, data)
		_, _ = entry.DecodeFrom(reader)
	})
}

func TestClauseQualifiedLookup(t *testing.T) {
	_, err := Lookup("TS 24.008", "A5 bits")
	if err == nil || !strings.Contains(err.Error(), "10.5.1.7") || !strings.Contains(err.Error(), "10.5.5.12a") {
		t.Fatalf("ambiguous A5 bits: %v", err)
	}
	first, err := LookupClause("TS 24.008", "10.5.1.7", "A5 bits")
	if err != nil || first.Clause != "10.5.1.7" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	second, err := LookupClause("TS 24.008", "10.5.5.12a", "A5 bits")
	if err != nil || second.Clause != "10.5.5.12a" {
		t.Fatalf("second=%+v err=%v", second, err)
	}
	if _, err := Lookup("TS 24.008", "MS RA capability value part"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ standard, clause, name string }{
		{"TS 24.008", "10.5.5.12", "MS network capability value part"},
		{"TS 44.018", "10.5.2.1e", "Cell Selection Indicator after release of all TCH and SDCCH value part"},
		{"TS 44.018", "10.5.2.16", "IA Rest Octets"},
		{"TS 44.018", "10.5.2.17", "IAR Rest Octets"},
		{"TS 44.018", "10.5.2.18", "IAX Rest Octets"},
		{"TS 44.060", "12.5.2", "EGPRS Window Size IE"},
		{"TS 44.060", "12.12", "Packet Timing Advance IE"},
	} {
		if _, err := LookupClause(tc.standard, tc.clause, tc.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Lookup("TS 44.018", "PEO IMM Cell Group Details struct"); err == nil || !strings.Contains(err.Error(), "10.5.2.18") {
		t.Fatalf("clause ambiguity was lost: %v", err)
	}
}

func TestOneVersionPerStandard(t *testing.T) {
	entries := publishedDescriptors()
	if err := validateVersions(entries); err != nil {
		t.Fatal(err)
	}
	first := entries[0]
	entries = append(entries, runtime.Descriptor{Standard: first.Standard, Version: first.Version + ".other"})
	if err := validateVersions(entries); err == nil {
		t.Fatal("accepted a second version for one standard")
	}
}

func TestSI7ContextRegistry(t *testing.T) {
	data := make([]byte, 20)
	if _, err := Decode("TS 44.018", "SI7 Rest Octets", data); !errors.Is(err, runtime.ErrContextRequired) {
		t.Fatalf("missing context error: %v", err)
	} else {
		var required *runtime.ContextRequiredError
		if !errors.As(err, &required) || required.Clause != "10.5.2.36" || required.Name != "SI7 Rest Octets" {
			t.Fatalf("missing typed context details: %v", err)
		}
	}
	if _, err := DecodeWithContext("TS 44.018", "SI7 Rest Octets", data, runtime.SI4ACSOne); err != nil {
		t.Fatal(err)
	}
}

// The seven extension bits of 00002300 fit the known arm. A trial stopped
// by a limit cannot validate an ignored arm (TS 44.060 §12.24).
func TestGPRSCellOptionsFallbackBudget(t *testing.T) {
	decoded, err := ies.DecodeGPRSCellOptionsIE([]byte{0, 0, 0x23, 0})
	if err != nil {
		t.Fatal(err)
	}
	v := runtime.Canonical(decoded.Value)
	arm := &v.ExtensionLengthGroup.Content
	if arm.Known == nil {
		t.Fatal("expected a known extension")
	}
	arm.Alternative = ies.GPRSCellOptionsIEExtensionLengthGroupExtensionInformationExtensionInformationFallbackAlternativeIgnored
	arm.Known = nil
	arm.Ignored = &runtime.BitString{Bytes: []byte{0}, BitLength: 7}
	if _, err := ies.EncodeGPRSCellOptionsIE(v); !errors.Is(err, runtime.ErrFallbackKnown) {
		t.Fatalf("unrestricted replay: %v", err)
	}
	for _, limits := range []runtime.Limits{{MaxWork: 10}, {MaxDepth: 3}} {
		w, err := runtime.NewWriterWithOptions(runtime.EncodeOptions{Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		if err := ies.EncodeGPRSCellOptionsIETo(w, v); !runtime.IsLimitError(err) {
			t.Errorf("limits %+v: %v", limits, err)
		}
	}
}
