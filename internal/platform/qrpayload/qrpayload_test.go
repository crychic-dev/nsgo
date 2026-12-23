package qrpayload

import (
	"bytes"
	"testing"
)

// bitWriter writes a data codeword stream most significant bit first.
type bitWriter struct {
	data []byte
	n    int
}

func (w *bitWriter) put(v, bits int) *bitWriter {
	for i := bits - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.data = append(w.data, 0)
		}
		w.data[len(w.data)-1] |= byte(v>>i&1) << (7 - w.n%8)
		w.n++
	}
	return w
}

func (w *bitWriter) bytes(countBits int, b []byte) *bitWriter {
	w.put(modeByte, 4).put(len(b), countBits)
	for _, c := range b {
		w.put(int(c), 8)
	}
	return w
}

// padded ends the stream with a terminator and the pad codewords a symbol fills its capacity with.
func (w *bitWriter) padded() []byte {
	w.put(modeTerminator, 4)
	return append(w.data, 0xec, 0x11, 0xec)
}

func TestBytesReadsAByteSegment(t *testing.T) {
	data := []byte("MATRIX\x02\x00\xff\x80binary")
	got := Bytes(new(bitWriter).bytes(8, data).padded(), 5)
	if !bytes.Equal(got, data) {
		t.Fatalf("Bytes = %q, want %q", got, data)
	}
}

func TestBytesTakesLongerCountsInLargerSymbols(t *testing.T) {
	data := bytes.Repeat([]byte{0xa5}, 300)
	for _, version := range []int{10, 26, 27, 40} {
		if got := Bytes(new(bitWriter).bytes(16, data).padded(), version); !bytes.Equal(got, data) {
			t.Fatalf("version %d: Bytes read %d bytes, want %d", version, len(got), len(data))
		}
	}
}

func TestBytesSkipsOtherSegments(t *testing.T) {
	w := new(bitWriter)
	w.put(modeECI, 4).put(26, 8) // UTF-8
	w.put(modeNumeric, 4).put(4, 10).put(123, 10).put(4, 4)
	w.bytes(8, []byte("ab"))
	w.put(modeAlphanumeric, 4).put(3, 9).put(0, 11).put(0, 6)
	w.put(modeKanji, 4).put(1, 8).put(0, 13)
	w.put(modeFNC1Second, 4).put(0, 8)
	w.bytes(8, []byte{0, 1})
	if got := Bytes(w.padded(), 1); !bytes.Equal(got, []byte("ab\x00\x01")) {
		t.Fatalf("Bytes = %q, want the two byte segments", got)
	}
}

func TestBytesReadsWithoutATerminator(t *testing.T) {
	// A symbol filled to its last bit has no room for a terminator.
	w := new(bitWriter).bytes(8, []byte("x"))
	if got := Bytes(w.data, 1); string(got) != "x" {
		t.Fatalf("Bytes = %q, want x", got)
	}
}

func TestBytesRefusesMalformedPayloads(t *testing.T) {
	cut := new(bitWriter).bytes(8, []byte("abcdef")).data[:4]
	for name, c := range map[string]struct {
		payload []byte
		version int
	}{
		"a count past the end": {cut, 1},
		"an unknown mode":      {new(bitWriter).put(0b1111, 4).padded(), 1},
		"a long ECI":           {new(bitWriter).put(modeECI, 4).put(0xe0, 8).padded(), 1},
		"version 0":            {new(bitWriter).bytes(8, []byte("a")).padded(), 0},
		"version 41":           {new(bitWriter).bytes(8, []byte("a")).padded(), 41},
	} {
		if got := Bytes(c.payload, c.version); got != nil {
			t.Errorf("%s: Bytes = %q, want nil", name, got)
		}
	}
	if got := Bytes(new(bitWriter).put(modeNumeric, 4).put(1, 10).put(7, 4).padded(), 1); got != nil {
		t.Errorf("a code without byte segments read %q", got)
	}
}
