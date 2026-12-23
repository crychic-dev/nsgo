// Package qrpayload reads the byte-mode data out of a QR code's error-corrected data codewords, for macOS and iOS, whose system reads those codewords but decodes byte-mode data only as text.
package qrpayload

// The mode indicators of ISO/IEC 18004's segments, and GB 18030's Hanzi segment.
const (
	modeTerminator       = 0b0000
	modeNumeric          = 0b0001
	modeAlphanumeric     = 0b0010
	modeStructuredAppend = 0b0011
	modeByte             = 0b0100
	modeFNC1First        = 0b0101
	modeECI              = 0b0111
	modeKanji            = 0b1000
	modeFNC1Second       = 0b1001
	modeHanzi            = 0b1101
)

// Bytes returns the data of the byte-mode segments in payload, the data codewords of a QR code of version 1 to 40, in order; nil when it has none or payload is malformed.
func Bytes(payload []byte, version int) []byte {
	if version < 1 || version > 40 {
		return nil
	}
	// Character counts take more bits in larger symbols: versions 1 to 9, 10 to 26 and 27 to 40.
	size := 0
	switch {
	case version >= 27:
		size = 2
	case version >= 10:
		size = 1
	}
	r := bitReader{data: payload}
	var out []byte
	for r.left() >= 4 {
		mode, _ := r.read(4)
		var ok bool
		switch mode {
		case modeTerminator:
			return out
		case modeNumeric:
			ok = r.skipChars([3]int{10, 12, 14}[size], func(n int) int { return n/3*10 + [3]int{0, 4, 7}[n%3] })
		case modeAlphanumeric:
			ok = r.skipChars([3]int{9, 11, 13}[size], func(n int) int { return n/2*11 + n%2*6 })
		case modeByte:
			var n int
			if n, ok = r.read([3]int{8, 16, 16}[size]); ok {
				for range n {
					var b int
					if b, ok = r.read(8); !ok {
						break
					}
					out = append(out, byte(b))
				}
			}
		case modeKanji:
			ok = r.skipChars([3]int{8, 10, 12}[size], func(n int) int { return n * 13 })
		case modeHanzi:
			if _, ok = r.read(4); ok {
				ok = r.skipChars([3]int{8, 10, 12}[size], func(n int) int { return n * 13 })
			}
		case modeECI:
			ok = r.skipECI()
		case modeStructuredAppend:
			_, ok = r.read(16)
		case modeFNC1First:
			ok = true
		case modeFNC1Second:
			_, ok = r.read(8)
		}
		if !ok {
			return nil
		}
	}
	return out
}

// bitReader reads data most significant bit first.
type bitReader struct {
	data []byte
	pos  int
}

func (r *bitReader) left() int { return len(r.data)*8 - r.pos }

// read returns the next n bits, n at most 24, and false when fewer are left.
func (r *bitReader) read(n int) (int, bool) {
	if n > r.left() {
		return 0, false
	}
	v := 0
	for range n {
		v = v<<1 | int(r.data[r.pos/8]>>(7-r.pos%8)&1)
		r.pos++
	}
	return v, true
}

// skipChars skips a segment whose character count takes countBits and whose characters take bits(count) bits.
func (r *bitReader) skipChars(countBits int, bits func(count int) int) bool {
	n, ok := r.read(countBits)
	if !ok {
		return false
	}
	skip := bits(n)
	if skip > r.left() {
		return false
	}
	r.pos += skip
	return true
}

// skipECI skips an ECI designator of one, two or three bytes, which its leading bits say.
func (r *bitReader) skipECI() bool {
	first, ok := r.read(8)
	switch {
	case !ok:
		return false
	case first&0x80 == 0:
		return true
	case first&0xc0 == 0x80:
		_, ok = r.read(8)
	case first&0xe0 == 0xc0:
		_, ok = r.read(16)
	default:
		return false
	}
	return ok
}
