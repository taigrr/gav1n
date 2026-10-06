// Package bitio implements the bit-level descriptors used by AV1 headers
// (spec section 4.10): f(n), uvlc(), le(n), leb128(), su(n), ns(n).
package bitio

import "errors"

// ErrOverrun is reported when a read goes past the end of the buffer.
var ErrOverrun = errors.New("bitio: read past end of data")

// Reader reads MSB-first bits from a byte slice. Reads past the end return
// zero bits and set Err; callers check Err once after parsing a structure.
type Reader struct {
	data []byte
	pos  int // bit position
	Err  error
}

// NewReader returns a Reader over data.
func NewReader(data []byte) *Reader { return &Reader{data: data} }

// Reset re-targets the reader at data.
func (r *Reader) Reset(data []byte) { r.data, r.pos, r.Err = data, 0, nil }

// Pos returns the current bit position (get_position()).
func (r *Reader) Pos() int { return r.pos }

// BytePos returns the current position rounded up to a byte boundary.
func (r *Reader) BytePos() int { return (r.pos + 7) >> 3 }

// Data returns the underlying buffer.
func (r *Reader) Data() []byte { return r.data }

// Bit reads a single bit.
func (r *Reader) Bit() int {
	i := r.pos >> 3
	if i >= len(r.data) {
		r.Err = ErrOverrun
		r.pos++
		return 0
	}
	b := int(r.data[i]>>(7-uint(r.pos&7))) & 1
	r.pos++
	return b
}

// F reads an n-bit unsigned value, n <= 32.
func (r *Reader) F(n int) int {
	if n == 0 {
		return 0
	}
	// fast path: 64-bit window
	i := r.pos >> 3
	if i+8 <= len(r.data) && n <= 32 {
		w := uint64(r.data[i])<<56 | uint64(r.data[i+1])<<48 | uint64(r.data[i+2])<<40 |
			uint64(r.data[i+3])<<32 | uint64(r.data[i+4])<<24 | uint64(r.data[i+5])<<16 |
			uint64(r.data[i+6])<<8 | uint64(r.data[i+7])
		w <<= uint(r.pos & 7)
		r.pos += n
		return int(w >> (64 - uint(n)))
	}
	x := 0
	for k := 0; k < n; k++ {
		x = x<<1 | r.Bit()
	}
	return x
}

// Bool reads a single bit as a boolean.
func (r *Reader) Bool() bool { return r.Bit() != 0 }

// UVLC reads a variable-length unsigned value (uvlc()).
func (r *Reader) UVLC() uint32 {
	leading := 0
	for {
		if r.Err != nil {
			return 0
		}
		if r.Bit() != 0 {
			break
		}
		leading++
	}
	if leading >= 32 {
		return (1 << 32) - 1
	}
	return uint32(r.F(leading)) + (1 << uint(leading)) - 1
}

// LE reads n little-endian bytes (le(n)).
func (r *Reader) LE(n int) int {
	t := 0
	for i := 0; i < n; i++ {
		t += r.F(8) << (uint(i) * 8)
	}
	return t
}

// LEB128 reads an unsigned LEB128 value.
func (r *Reader) LEB128() uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		b := r.F(8)
		v |= uint64(b&0x7f) << (uint(i) * 7)
		if b&0x80 == 0 {
			break
		}
	}
	return v
}

// SU reads an n-bit signed value (su(n)).
func (r *Reader) SU(n int) int {
	v := r.F(n)
	signMask := 1 << uint(n-1)
	if v&signMask != 0 {
		v -= 2 * signMask
	}
	return v
}

// NS reads a non-symmetric unsigned value in [0, n) (ns(n)).
func (r *Reader) NS(n int) int {
	w := 0
	for x := n; x != 0; x >>= 1 {
		w++
	}
	m := (1 << uint(w)) - n
	v := r.F(w - 1)
	if v < m {
		return v
	}
	extra := r.Bit()
	return (v << 1) - m + extra
}

// ByteAlign advances to the next byte boundary.
func (r *Reader) ByteAlign() { r.pos = (r.pos + 7) &^ 7 }

// SkipBits advances n bits.
func (r *Reader) SkipBits(n int) { r.pos += n }

// ReadLEB128 decodes a LEB128 value from buf, returning the value and the
// number of bytes consumed (0 on error).
func ReadLEB128(buf []byte) (uint64, int) {
	var v uint64
	for i := 0; i < 8 && i < len(buf); i++ {
		v |= uint64(buf[i]&0x7f) << (uint(i) * 7)
		if buf[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, 0
}
