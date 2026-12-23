package obu

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// AppendLowOverhead appends all OBUs of tu to dst in low-overhead format
// (every OBU carrying obu_size).
func (tu TemporalUnit) AppendLowOverhead(dst []byte) []byte {
	for _, fu := range tu.FrameUnits {
		for _, o := range fu {
			dst = o.Append(dst)
		}
	}
	return dst
}

// maxUnitSize bounds a single temporal unit read from a stream.
const maxUnitSize = 1 << 30

// readLeb128From reads one leb128 value from r. It returns io.EOF only when
// no byte at all could be read.
func readLeb128From(r io.ByteReader) (uint64, error) {
	var v uint64
	for i := range 8 {
		b, err := r.ReadByte()
		if err != nil {
			if i > 0 && errors.Is(err, io.EOF) {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
		v |= uint64(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, ErrLeb128
}

// AnnexBReader splits an Annex B bitstream read from an io.Reader into
// temporal units.
type AnnexBReader struct {
	r   *bufio.Reader
	buf []byte
}

// NewAnnexBReader returns a reader of Annex B temporal units.
func NewAnnexBReader(r io.Reader) *AnnexBReader {
	return &AnnexBReader{r: bufio.NewReader(r)}
}

// NextRaw returns the next temporal_unit(temporal_unit_size) including its
// leading size field. The returned slice is valid until the next call.
// It returns io.EOF at a clean end of stream.
func (a *AnnexBReader) NextRaw() ([]byte, error) {
	size, err := readLeb128From(a.r)
	if err != nil {
		return nil, err
	}
	if size > maxUnitSize {
		return nil, fmt.Errorf("obu: temporal unit size %d too large", size)
	}
	a.buf = AppendLeb128(a.buf[:0], size)
	hdr := len(a.buf)
	a.buf = append(a.buf, make([]byte, size)...)
	if _, err := io.ReadFull(a.r, a.buf[hdr:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return a.buf, nil
}

// Next returns the next temporal unit converted to low-overhead format.
// The returned slice is freshly allocated.
func (a *AnnexBReader) Next() ([]byte, error) {
	raw, err := a.NextRaw()
	if err != nil {
		return nil, err
	}
	tu, _, err := ParseAnnexBTemporalUnit(raw)
	if err != nil {
		return nil, err
	}
	return tu.AppendLowOverhead(nil), nil
}

// LowOverheadReader splits a raw low-overhead OBU stream (section 5.2, e.g. a
// ".obu" file written by aomenc --obu) into temporal units, each starting at
// a temporal delimiter OBU.
type LowOverheadReader struct {
	r       *bufio.Reader
	pending []byte // first OBU of the next temporal unit
	eof     bool
}

// NewLowOverheadReader returns a reader of low-overhead temporal units.
func NewLowOverheadReader(r io.Reader) *LowOverheadReader {
	return &LowOverheadReader{r: bufio.NewReader(r)}
}

func (l *LowOverheadReader) readOBU() ([]byte, Header, error) {
	b, err := l.r.ReadByte()
	if err != nil {
		return nil, Header{}, err
	}
	raw := []byte{b}
	if b&0x04 != 0 {
		e, err := l.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, Header{}, err
		}
		raw = append(raw, e)
	}
	h, err := ParseHeader(raw)
	if err != nil {
		return nil, Header{}, err
	}
	if !h.HasSize {
		return nil, Header{}, ErrNoSize
	}
	size, err := readLeb128From(l.r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, Header{}, err
	}
	if size > maxUnitSize {
		return nil, Header{}, fmt.Errorf("obu: OBU size %d too large", size)
	}
	raw = AppendLeb128(raw, size)
	n := len(raw)
	raw = append(raw, make([]byte, size)...)
	if _, err := io.ReadFull(l.r, raw[n:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, Header{}, err
	}
	return raw, h, nil
}

// Next returns the next temporal unit. It returns io.EOF at end of stream.
func (l *LowOverheadReader) Next() ([]byte, error) {
	var tu []byte
	if l.pending != nil {
		tu, l.pending = l.pending, nil
	}
	for !l.eof {
		raw, h, err := l.readOBU()
		if errors.Is(err, io.EOF) {
			l.eof = true
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Type == TypeTemporalDelimiter && len(tu) > 0 {
			l.pending = raw
			return tu, nil
		}
		tu = append(tu, raw...)
	}
	if len(tu) == 0 {
		return nil, io.EOF
	}
	return tu, nil
}
