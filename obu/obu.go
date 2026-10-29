// Package obu parses AV1 Open Bitstream Unit headers (spec section 5.3),
// splits temporal units into OBUs and converts between the low-overhead
// bitstream format (section 5.2) and the length-delimited format (Annex B).
package obu

import (
	"errors"
	"fmt"
)

// Type is an OBU type (obu_type).
type Type uint8

// OBU types (spec section 6.2.2).
const (
	TypeSequenceHeader       Type = 1
	TypeTemporalDelimiter    Type = 2
	TypeFrameHeader          Type = 3
	TypeTileGroup            Type = 4
	TypeMetadata             Type = 5
	TypeFrame                Type = 6
	TypeRedundantFrameHeader Type = 7
	TypeTileList             Type = 8
	TypePadding              Type = 15
)

// String returns the OBU type name.
func (t Type) String() string {
	switch t {
	case TypeSequenceHeader:
		return "SEQUENCE_HEADER"
	case TypeTemporalDelimiter:
		return "TEMPORAL_DELIMITER"
	case TypeFrameHeader:
		return "FRAME_HEADER"
	case TypeTileGroup:
		return "TILE_GROUP"
	case TypeMetadata:
		return "METADATA"
	case TypeFrame:
		return "FRAME"
	case TypeRedundantFrameHeader:
		return "REDUNDANT_FRAME_HEADER"
	case TypeTileList:
		return "TILE_LIST"
	case TypePadding:
		return "PADDING"
	}
	return fmt.Sprintf("RESERVED_%d", uint8(t))
}

// Errors returned by this package.
var (
	ErrTruncated = errors.New("obu: truncated data")
	ErrForbidden = errors.New("obu: forbidden bit set")
	ErrLeb128    = errors.New("obu: invalid leb128")
	ErrNoSize    = errors.New("obu: obu_has_size_field is 0 in low-overhead stream")
	ErrMismatch  = errors.New("obu: obu_size inconsistent with enclosing length")
)

// Header is a parsed obu_header().
type Header struct {
	Type         Type
	HasExtension bool
	HasSize      bool
	TemporalID   uint8
	SpatialID    uint8
}

// Len returns the encoded size of the header in bytes (1 or 2).
func (h Header) Len() int {
	if h.HasExtension {
		return 2
	}
	return 1
}

// AppendTo appends the encoded header.
func (h Header) AppendTo(dst []byte) []byte {
	b := byte(h.Type&0xf) << 3
	if h.HasExtension {
		b |= 4
	}
	if h.HasSize {
		b |= 2
	}
	dst = append(dst, b)
	if h.HasExtension {
		dst = append(dst, (h.TemporalID&7)<<5|(h.SpatialID&3)<<3)
	}
	return dst
}

// ParseHeader parses an obu_header() at the start of data.
func ParseHeader(data []byte) (Header, error) {
	if len(data) < 1 {
		return Header{}, ErrTruncated
	}
	b := data[0]
	if b&0x80 != 0 {
		return Header{}, ErrForbidden
	}
	h := Header{
		Type:         Type(b >> 3 & 0xf),
		HasExtension: b&4 != 0,
		HasSize:      b&2 != 0,
	}
	if h.HasExtension {
		if len(data) < 2 {
			return Header{}, ErrTruncated
		}
		h.TemporalID = data[1] >> 5
		h.SpatialID = data[1] >> 3 & 3
	}
	return h, nil
}

// ReadLeb128 decodes a leb128() value, returning the value and bytes consumed.
func ReadLeb128(data []byte) (uint64, int, error) {
	var v uint64
	for i := 0; i < 8; i++ {
		if i >= len(data) {
			return 0, 0, ErrTruncated
		}
		v |= uint64(data[i]&0x7f) << (7 * i)
		if data[i]&0x80 == 0 {
			if v > 1<<32-1 {
				return 0, 0, ErrLeb128
			}
			return v, i + 1, nil
		}
	}
	return 0, 0, ErrLeb128
}

// AppendLeb128 appends the minimal leb128 encoding of v.
func AppendLeb128(dst []byte, v uint64) []byte {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			dst = append(dst, b|0x80)
			continue
		}
		return append(dst, b)
	}
}

// Leb128Len returns the minimal leb128 encoded length of v.
func Leb128Len(v uint64) int {
	n := 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

// OBU is a single OBU. Payload aliases the input buffer.
type OBU struct {
	Header  Header
	Payload []byte
	// Raw is the complete OBU as it appeared in the input (header, optional
	// size field and payload).
	Raw []byte
}

// parseOne parses one OBU from data. If length >= 0 the OBU occupies exactly
// length bytes (Annex B obu_length); otherwise obu_size must be present.
func parseOne(data []byte, length int) (OBU, int, error) {
	h, err := ParseHeader(data)
	if err != nil {
		return OBU{}, 0, err
	}
	pos := h.Len()
	if length >= 0 && length < pos {
		return OBU{}, 0, ErrTruncated
	}
	if pos > len(data) {
		return OBU{}, 0, ErrTruncated
	}
	var size int
	if h.HasSize {
		v, n, err := ReadLeb128(data[pos:])
		if err != nil {
			return OBU{}, 0, err
		}
		pos += n
		if v > uint64(len(data)-pos) {
			return OBU{}, 0, ErrTruncated
		}
		size = int(v)
		if length >= 0 && pos+size != length {
			return OBU{}, 0, ErrMismatch
		}
	} else {
		if length < 0 {
			return OBU{}, 0, ErrNoSize
		}
		size = length - pos
	}
	if pos+size > len(data) {
		return OBU{}, 0, ErrTruncated
	}
	end := pos + size
	return OBU{Header: h, Payload: data[pos:end:end], Raw: data[:end:end]}, end, nil
}

// Split splits low-overhead format data (e.g. one temporal unit from an IVF
// file) into OBUs. Every OBU must carry obu_size.
func Split(data []byte) ([]OBU, error) {
	var out []OBU
	for len(data) > 0 {
		o, n, err := parseOne(data, -1)
		if err != nil {
			return out, err
		}
		out = append(out, o)
		data = data[n:]
	}
	return out, nil
}

// Append appends o to dst in low-overhead format (with obu_size).
func (o OBU) Append(dst []byte) []byte {
	h := o.Header
	h.HasSize = true
	dst = h.AppendTo(dst)
	dst = AppendLeb128(dst, uint64(len(o.Payload)))
	return append(dst, o.Payload...)
}

// appendNoSize appends o without obu_size.
func (o OBU) appendNoSize(dst []byte) []byte {
	h := o.Header
	h.HasSize = false
	dst = h.AppendTo(dst)
	return append(dst, o.Payload...)
}

func (o OBU) noSizeLen() int { return o.Header.Len() + len(o.Payload) }

// TemporalUnit is a parsed Annex B temporal_unit().
type TemporalUnit struct {
	FrameUnits [][]OBU
}

// OBUs returns all OBUs of the temporal unit in order.
func (tu TemporalUnit) OBUs() []OBU {
	var out []OBU
	for _, fu := range tu.FrameUnits {
		out = append(out, fu...)
	}
	return out
}

// ParseAnnexB parses an entire Annex B bitstream into temporal units.
func ParseAnnexB(data []byte) ([]TemporalUnit, error) {
	var tus []TemporalUnit
	for len(data) > 0 {
		tu, n, err := ParseAnnexBTemporalUnit(data)
		if err != nil {
			return tus, err
		}
		tus = append(tus, tu)
		data = data[n:]
	}
	return tus, nil
}

func readLen(data []byte) (int, int, error) {
	v, n, err := ReadLeb128(data)
	if err != nil {
		return 0, 0, err
	}
	if v > uint64(len(data)-n) {
		return 0, 0, ErrTruncated
	}
	return int(v), n, nil
}

// ParseAnnexBTemporalUnit parses one temporal_unit_size + temporal_unit()
// from data and returns it with the number of bytes consumed.
func ParseAnnexBTemporalUnit(data []byte) (TemporalUnit, int, error) {
	tuSize, n, err := readLen(data)
	if err != nil {
		return TemporalUnit{}, 0, err
	}
	total := n + tuSize
	tuData := data[n:total]
	var tu TemporalUnit
	for len(tuData) > 0 {
		fuSize, n, err := readLen(tuData)
		if err != nil {
			return tu, 0, err
		}
		fuData := tuData[n : n+fuSize]
		tuData = tuData[n+fuSize:]
		var fu []OBU
		for len(fuData) > 0 {
			obuLen, n, err := readLen(fuData)
			if err != nil {
				return tu, 0, err
			}
			o, _, err := parseOne(fuData[n:n+obuLen], obuLen)
			if err != nil {
				return tu, 0, err
			}
			fu = append(fu, o)
			fuData = fuData[n+obuLen:]
		}
		tu.FrameUnits = append(tu.FrameUnits, fu)
	}
	return tu, total, nil
}

// AnnexBToLowOverhead converts a complete Annex B bitstream into a
// low-overhead bitstream, returning one byte slice per temporal unit.
func AnnexBToLowOverhead(data []byte) ([][]byte, error) {
	tus, err := ParseAnnexB(data)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(tus))
	for _, tu := range tus {
		var b []byte
		for _, o := range tu.OBUs() {
			b = o.Append(b)
		}
		out = append(out, b)
	}
	return out, nil
}

func isFrameHeader(t Type) bool { return t == TypeFrameHeader || t == TypeFrame }

// groupFrameUnits groups the OBUs of one temporal unit into frame units: a
// new frame unit starts before the first OBU following the previous frame's
// last tile/header data that precedes the next FRAME_HEADER or FRAME OBU.
func groupFrameUnits(obus []OBU) [][]OBU {
	var fus [][]OBU
	var cur []OBU
	hasFrame := false
	lastData := -1 // index in cur of the last frame data OBU
	for _, o := range obus {
		if isFrameHeader(o.Header.Type) {
			if hasFrame {
				split := lastData + 1
				fus = append(fus, cur[:split:split])
				cur = append([]OBU(nil), cur[split:]...)
			}
			hasFrame = true
			cur = append(cur, o)
			lastData = len(cur) - 1
			continue
		}
		cur = append(cur, o)
		switch o.Header.Type {
		case TypeTileGroup, TypeRedundantFrameHeader, TypeTileList:
			if hasFrame {
				lastData = len(cur) - 1
			}
		}
	}
	if len(cur) > 0 {
		fus = append(fus, cur)
	}
	return fus
}

// AppendAnnexBTemporalUnit appends a low-overhead temporal unit (as stored in
// IVF) to dst in Annex B format.
func AppendAnnexBTemporalUnit(dst, tu []byte) ([]byte, error) {
	obus, err := Split(tu)
	if err != nil {
		return dst, err
	}
	fus := groupFrameUnits(obus)
	fuSizes := make([]int, len(fus))
	tuSize := 0
	for i, fu := range fus {
		s := 0
		for _, o := range fu {
			l := o.noSizeLen()
			s += Leb128Len(uint64(l)) + l
		}
		fuSizes[i] = s
		tuSize += Leb128Len(uint64(s)) + s
	}
	dst = AppendLeb128(dst, uint64(tuSize))
	for i, fu := range fus {
		dst = AppendLeb128(dst, uint64(fuSizes[i]))
		for _, o := range fu {
			dst = AppendLeb128(dst, uint64(o.noSizeLen()))
			dst = o.appendNoSize(dst)
		}
	}
	return dst, nil
}

// LowOverheadToAnnexB converts a sequence of low-overhead temporal units into
// a single Annex B bitstream.
func LowOverheadToAnnexB(tus [][]byte) ([]byte, error) {
	var out []byte
	for _, tu := range tus {
		var err error
		out, err = AppendAnnexBTemporalUnit(out, tu)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Format identifies a bitstream packaging.
type Format int

const (
	// FormatUnknown means the format could not be determined.
	FormatUnknown Format = iota
	// FormatLowOverhead is the section 5.2 format (OBUs with obu_size).
	FormatLowOverhead
	// FormatAnnexB is the length-delimited format of Annex B.
	FormatAnnexB
)

// String returns the format name.
func (f Format) String() string {
	switch f {
	case FormatLowOverhead:
		return "low-overhead"
	case FormatAnnexB:
		return "annexb"
	}
	return "unknown"
}

func validType(t Type) bool {
	return (t >= TypeSequenceHeader && t <= TypeTileList) || t == TypePadding
}

// Detect guesses whether data (the start of a bitstream, ideally at least one
// whole temporal unit) is low-overhead or Annex B. A low-overhead stream must
// begin with a temporal delimiter or sequence header carrying obu_size; an
// Annex B stream must begin with a temporal delimiter inside consistent
// nested lengths.
func Detect(data []byte) Format {
	if detectLowOverhead(data) {
		return FormatLowOverhead
	}
	if detectAnnexB(data) {
		return FormatAnnexB
	}
	return FormatUnknown
}

func detectLowOverhead(data []byte) bool {
	n := 0
	for len(data) > 0 && n < 8 {
		h, err := ParseHeader(data)
		if err != nil || !h.HasSize || !validType(h.Type) {
			return false
		}
		if n == 0 && h.Type != TypeTemporalDelimiter && h.Type != TypeSequenceHeader {
			return false
		}
		if n == 0 && h.Type == TypeTemporalDelimiter && len(data) >= 2 && data[1] != 0 {
			return false
		}
		_, sz, err := parseOne(data, -1)
		if errors.Is(err, ErrTruncated) && n > 0 {
			return true
		}
		if err != nil {
			return false
		}
		data = data[sz:]
		n++
	}
	return n > 0
}

func detectAnnexB(data []byte) bool {
	tuSize, n, err := ReadLeb128(data)
	if err != nil || tuSize == 0 {
		return false
	}
	data = data[n:]
	if uint64(len(data)) > tuSize {
		data = data[:tuSize]
	}
	fuSize, n, err := ReadLeb128(data)
	if err != nil || fuSize == 0 || fuSize > tuSize {
		return false
	}
	data = data[n:]
	obuLen, n, err := ReadLeb128(data)
	if err != nil || obuLen == 0 || obuLen > fuSize {
		return false
	}
	data = data[n:]
	h, err := ParseHeader(data)
	if err != nil || h.Type != TypeTemporalDelimiter {
		return false
	}
	if h.HasSize {
		v, m, err := ReadLeb128(data[h.Len():])
		if err != nil || uint64(h.Len()+m)+v != obuLen {
			return false
		}
	} else if obuLen != uint64(h.Len()) {
		return false
	}
	return true
}
