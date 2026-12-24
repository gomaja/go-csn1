package runtime

import "testing"

var benchmarkReader *Reader

func BenchmarkReaderFork(b *testing.B) {
	r := NewReader([]byte{0x2b, 0x2b})
	r.Set("N_E-UTRAN", 2)
	b.ReportAllocs()
	for b.Loop() {
		benchmarkReader = r.Fork()
	}
}

func BenchmarkReaderPath(b *testing.B) {
	r := NewReader([]byte{0x2b})
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if i%1000 == 0 {
			r = NewReader([]byte{0x2b})
		}
		_ = r.Enter("First")
		_ = r.Enter("Second")
		_ = r.Enter("Third")
		r.Leave()
		r.Leave()
		r.Leave()
	}
}

func BenchmarkReadUint64(b *testing.B) {
	data := []byte{0x12, 0x34, 0x56, 0x78, 0x90, 0xab, 0xcd, 0xef}
	for b.Loop() {
		if _, err := NewReader(data).ReadUint(64); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWriteUint64(b *testing.B) {
	for b.Loop() {
		if err := NewWriter().WriteUint(0x1234567890abcdef, 64); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadBitString1024(b *testing.B) {
	data := make([]byte, 128)
	for b.Loop() {
		if _, err := NewReader(data).ReadBitString(1024); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWriteBitString1024(b *testing.B) {
	value := BitString{Bytes: make([]byte, 128), BitLength: 1024}
	for b.Loop() {
		if err := NewWriter().WriteBitString(value, 1024); err != nil {
			b.Fatal(err)
		}
	}
}
