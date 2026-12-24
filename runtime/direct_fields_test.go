package runtime

import (
	"bytes"
	"errors"
	"testing"
)

func TestDirectFieldsAtEveryPhase(t *testing.T) {
	data := bytes.Repeat([]byte{0xb3, 0x05, 0xc7, 0x69, 0x8e, 0x1f, 0xa2, 0x54}, 17)
	for phase := range 8 {
		for width := range 65 {
			checkField(t, data, phase, width)
		}
		checkField(t, data, phase, 1024)
	}
}

func checkField(t *testing.T, data []byte, phase, width int) {
	t.Helper()
	// Extract one bit at a time, independently of the runtime's packing code.
	var number uint64
	want := make([]byte, (width+7)/8)
	for i := range width {
		at := phase + i
		bit := data[at/8] >> (7 - at%8) & 1
		number = number<<1 | uint64(bit)
		want[i/8] |= bit << (7 - i%8)
	}
	const origin = 13
	end := phase + width
	packed := bytes.Clone(data[:(end+7)/8])
	if end%8 != 0 {
		packed[len(packed)-1] &= 0xff << (8 - end%8)
	}
	for _, numeric := range []bool{false, true} {
		if numeric && width > 64 {
			continue
		}
		r, err := NewReaderBitsAt(data[:len(packed)], end, origin, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWriter()
		if err := w.PushLimit(end); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ReadUint(phase); err != nil {
			t.Fatal(err)
		}
		if err := w.WriteUint(uint64(data[0]>>(8-phase)), phase); err != nil {
			t.Fatal(err)
		}
		if numeric {
			if got, err := r.ReadUint(width); err != nil || got != number {
				t.Fatalf("phase %d width %d: read %x, want %x, err %v", phase, width, got, number, err)
			}
			err = w.WriteUint(number, width)
		} else {
			got, readErr := r.ReadBitString(width)
			if readErr != nil || got.BitLength != width || !bytes.Equal(got.Bytes, want) {
				t.Fatalf("phase %d width %d: read %+v, want %x, err %v", phase, width, got, want, readErr)
			}
			// Low bits outside the significant extent must never leak to the next field.
			if width%8 != 0 {
				got.Bytes[len(got.Bytes)-1] |= 0xff >> (width % 8)
			}
			err = w.WriteBitString(got, width)
		}
		if err != nil || r.Position() != origin+end || w.Position() != end || !bytes.Equal(w.bytes, packed) {
			t.Fatalf("phase %d width %d numeric %t: positions %d/%d, wrote %x, want %x, err %v", phase, width, numeric, r.Position(), w.Position(), w.bytes, packed, err)
		}
	}
}

func TestDirectFieldPartialProgress(t *testing.T) {
	for _, numeric := range []bool{false, true} {
		for _, bits := range []int{3, 13} {
			r, err := NewReaderBits([]byte{0xff, 0xff}, bits, nil)
			if err != nil {
				t.Fatal(err)
			}
			w := NewWriter()
			if err := w.PushLimit(bits); err != nil {
				t.Fatal(err)
			}
			width := bits + 1
			wantRead := 0
			var readErr, writeErr error
			if numeric {
				wantRead = bits
				_, readErr = r.ReadUint(width)
				writeErr = w.WriteUint(1<<width-1, width)
			} else {
				_, readErr = r.ReadBitString(width)
				writeErr = w.WriteBitString(BitString{Bytes: bytes.Repeat([]byte{0xff}, (width+7)/8), BitLength: width}, width)
			}
			var de *DecodeError
			if !errors.As(readErr, &de) || de.Kind != Truncated || de.Offset != bits || r.Position() != wantRead {
				t.Fatalf("read at %d: %v", r.Position(), readErr)
			}
			if !errors.Is(writeErr, ErrBoundConflict) || w.Position() != bits {
				t.Fatalf("write at %d: %v", w.Position(), writeErr)
			}
		}
	}
}

func TestWriterPathAllocatesOnlyOnFailure(t *testing.T) {
	w := NewWriter()
	if err := w.Enter("parent"); err != nil {
		t.Fatal(err)
	}
	n := testing.AllocsPerRun(100, func() {
		if err := w.Enter("child"); err != nil {
			t.Fatal(err)
		}
		w.Leave()
	})
	if !raceEnabled && n != 0 {
		t.Errorf("reusing a successful path allocated %g times", n)
	}
	if err := w.Enter("field"); err != nil {
		t.Fatal(err)
	}
	err := w.WriteUint(2, 1)
	w.Leave()
	var op *OperationError
	if !errors.As(err, &op) || op.Location.Path != "parent/field" {
		t.Fatalf("path lost after leave: %v", err)
	}
}

func TestSealedSpareRecordsHaveIndependentStorage(t *testing.T) {
	r := NewReader([]byte{0xff})
	for range 4 {
		if _, err := r.ReadSpare(); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := r.Wire()
	var sealed WireInfo
	n := testing.AllocsPerRun(100, func() {
		sealed = Seal(0, []byte{0xff}, 4, r.Tail(), snapshot)
	})
	snapshot.Spare[0].Bytes[0] = 0
	sealed.Spare[1].Bytes = append(sealed.Spare[1].Bytes, 0)
	sealed.Spare[3].Bytes[0] = 0
	if sealed.Spare[0].Bytes[0] != 128 || sealed.Spare[2].Bytes[0] != 128 || snapshot.Spare[3].Bytes[0] != 128 || r.Wire().Spare[0].Bytes[0] != 128 {
		t.Fatal("spare storage shared across records or snapshots")
	}
	// Tail extraction and copy, truncation map, record headers and packed bytes.
	if !raceEnabled && n > 5 {
		t.Fatalf("sealing four spares allocated %g times", n)
	}
}

func TestReaderSealOwnsWireAndTail(t *testing.T) {
	raw := []byte{0xab}
	r := NewReader(raw)
	if _, err := r.ReadSpare(); err != nil {
		t.Fatal(err)
	}
	tail := r.Tail()
	r.BeginTruncation("record")
	original := r.Wire()
	sealed := r.Seal(raw, 1, tail)
	tail.Bytes[0] = 0
	r.RecordTruncation("record", 0, 7)
	original.Spare[0].Bytes[0] = 0
	if !sealed.sealed || sealed.TransmittedBits != 8 || sealed.BitsConsumed != 1 || sealed.Tail.Bytes[0] != 0x56 || sealed.Spare[0].Bytes[0] != 128 || sealed.TruncatedAt["record"][0] != -1 {
		t.Fatalf("changed seal: %+v", sealed)
	}
	sealed.Spare[0].Bytes[0] = 0
	if r.Wire().Spare[0].Bytes[0] != 128 {
		t.Fatal("seal mutated reader")
	}
}

func TestReaderSpareSnapshotCost(t *testing.T) {
	var wire WireInfo
	data := []byte{0xa0}
	n := testing.AllocsPerRun(100, func() {
		r := NewReader(data)
		for range 4 {
			v, err := r.ReadSpare()
			if err != nil {
				t.Fatal(err)
			}
			v.Bytes[0] = 0xff
		}
		wire = r.Seal(data, 4, r.Tail())
	})
	for i, v := range wire.Spare {
		if v.BitLength != 1 || v.Bytes[0] != data[0]<<i&0x80 {
			t.Fatalf("spare %d: %+v", i, v)
		}
	}
	// Reader, owned field results, one spare buffer, snapshot and tail.
	if !raceEnabled && n > 12 {
		t.Fatalf("one snapshot with four spare bits allocated %g times", n)
	}
}

func TestReadUintInvalidReaderPreservesFieldWidth(t *testing.T) {
	r := new(Reader)
	_, err := r.ReadUint(12)
	var op *OperationError
	if !errors.As(err, &op) || op.Location.Width != 12 || op.Kind != InvalidValue || r.Position() != 0 {
		t.Fatalf("read error lost field metadata: %+v", err)
	}
}
