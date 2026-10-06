package bitio

// Writer writes MSB-first bits into a growing byte slice. It is the inverse
// of Reader.
type Writer struct {
	buf []byte
	pos int // bit position
}

// NewWriter returns an empty Writer.
func NewWriter() *Writer { return &Writer{} }

// Reset empties the writer, keeping its buffer.
func (w *Writer) Reset() { w.buf, w.pos = w.buf[:0], 0 }

// Pos returns the number of bits written.
func (w *Writer) Pos() int { return w.pos }

// Bytes returns the written bytes; a partial final byte is zero padded.
func (w *Writer) Bytes() []byte { return w.buf }

// Bit writes a single bit.
func (w *Writer) Bit(b int) {
	if w.pos&7 == 0 {
		w.buf = append(w.buf, 0)
	}
	if b&1 != 0 {
		w.buf[w.pos>>3] |= 0x80 >> uint(w.pos&7)
	}
	w.pos++
}

// Bool writes a boolean as one bit.
func (w *Writer) Bool(b bool) {
	if b {
		w.Bit(1)
	} else {
		w.Bit(0)
	}
}

// F writes v in n bits (f(n)), n <= 32.
func (w *Writer) F(v, n int) {
	for i := n - 1; i >= 0; i-- {
		w.Bit(v >> uint(i))
	}
}

// UVLC writes v as uvlc().
func (w *Writer) UVLC(v uint32) {
	x := uint64(v) + 1
	leading := 0
	for t := x; t > 1; t >>= 1 {
		leading++
	}
	for i := 0; i < leading; i++ {
		w.Bit(0)
	}
	w.Bit(1)
	w.F(int(x-(1<<uint(leading))), leading)
}

// LE writes v as n little-endian bytes.
func (w *Writer) LE(v, n int) {
	for i := 0; i < n; i++ {
		w.F((v>>(uint(i)*8))&0xff, 8)
	}
}

// LEB128 writes v as unsigned LEB128.
func (w *Writer) LEB128(v uint64) {
	for {
		b := int(v & 0x7f)
		v >>= 7
		if v != 0 {
			w.F(b|0x80, 8)
			continue
		}
		w.F(b, 8)
		return
	}
}

// SU writes a signed value in n bits (su(n)).
func (w *Writer) SU(v, n int) {
	w.F(v&(1<<uint(n)-1), n)
}

// NS writes v in [0, n) as ns(n).
func (w *Writer) NS(v, n int) {
	bw := 0
	for x := n; x != 0; x >>= 1 {
		bw++
	}
	m := (1 << uint(bw)) - n
	if v < m {
		w.F(v, bw-1)
		return
	}
	t := v + m
	w.F(t>>1, bw-1)
	w.Bit(t & 1)
}

// ByteAlign pads with zero bits to the next byte boundary.
func (w *Writer) ByteAlign() { w.pos = (w.pos + 7) &^ 7 }

// TrailingBits writes trailing_bits(): a one bit then zeros to alignment.
func (w *Writer) TrailingBits() {
	w.Bit(1)
	w.ByteAlign()
}

// AppendBytes appends whole bytes; the writer must be byte aligned.
func (w *Writer) AppendBytes(b []byte) {
	w.ByteAlign()
	w.buf = append(w.buf, b...)
	w.pos += len(b) * 8
}

// AppendLEB128 appends v as LEB128 to dst, using at least minBytes bytes.
func AppendLEB128(dst []byte, v uint64, minBytes int) []byte {
	for i := 0; ; i++ {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 || i+1 < minBytes {
			dst = append(dst, b|0x80)
			continue
		}
		return append(dst, b)
	}
}
