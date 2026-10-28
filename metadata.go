package gav1n

import (
	"errors"
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
)

// MetadataType is the AV1 metadata_type of a metadata OBU (spec 6.7.1).
type MetadataType int

// Metadata types.
const (
	MetadataHDRCLL      MetadataType = 1 // content light level
	MetadataHDRMDCV     MetadataType = 2 // mastering display colour volume
	MetadataScalability MetadataType = 3
	MetadataITUTT35     MetadataType = 4 // ITU-T T.35 user data
	MetadataTimecode    MetadataType = 5
)

// ContentLightLevel is metadata_hdr_cll (cd/m^2).
type ContentLightLevel struct {
	MaxCLL, MaxFALL uint16
}

// MasteringDisplay is metadata_hdr_mdcv: chromaticities in 0.16 fixed
// point (x, y), luminances in 24.8 (max) and 18.14 (min) fixed point.
type MasteringDisplay struct {
	Primaries    [3][2]uint16
	WhitePoint   [2]uint16
	LuminanceMax uint32
	LuminanceMin uint32
}

// ITUTT35 is metadata_itut_t35. CountryCodeExt is used when CountryCode
// is 0xFF.
type ITUTT35 struct {
	CountryCode    uint8
	CountryCodeExt uint8
	Payload        []byte
}

// Timecode is metadata_timecode (spec 5.8.4.5). With FullTimestamp all of
// Seconds/Minutes/Hours are coded; otherwise only the ones marked present.
type Timecode struct {
	CountingType     uint8
	FullTimestamp    bool
	Discontinuity    bool
	CountDropped     bool
	NFrames          uint16
	SecondsPresent   bool
	MinutesPresent   bool
	HoursPresent     bool
	Seconds, Minutes uint8
	Hours            uint8
	TimeOffsetLength uint8
	TimeOffsetValue  uint32
}

// Metadata is one metadata OBU. The field matching Type is used; other
// types keep their payload (after metadata_type) in Raw.
type Metadata struct {
	Type     MetadataType
	CLL      ContentLightLevel
	MDCV     MasteringDisplay
	T35      ITUTT35
	Timecode Timecode
	Raw      []byte
}

// MarshalOBU returns the metadata OBU payload (metadata_obu() including
// trailing bits).
func (m *Metadata) MarshalOBU() ([]byte, error) {
	w := bitio.NewWriter()
	out := appendLeb(nil, uint64(m.Type))
	switch m.Type {
	case MetadataHDRCLL:
		w.F(int(m.CLL.MaxCLL), 16)
		w.F(int(m.CLL.MaxFALL), 16)
	case MetadataHDRMDCV:
		for i := 0; i < 3; i++ {
			w.F(int(m.MDCV.Primaries[i][0]), 16)
			w.F(int(m.MDCV.Primaries[i][1]), 16)
		}
		w.F(int(m.MDCV.WhitePoint[0]), 16)
		w.F(int(m.MDCV.WhitePoint[1]), 16)
		w.F(int(m.MDCV.LuminanceMax>>16), 16)
		w.F(int(m.MDCV.LuminanceMax&0xFFFF), 16)
		w.F(int(m.MDCV.LuminanceMin>>16), 16)
		w.F(int(m.MDCV.LuminanceMin&0xFFFF), 16)
	case MetadataITUTT35:
		w.F(int(m.T35.CountryCode), 8)
		if m.T35.CountryCode == 0xFF {
			w.F(int(m.T35.CountryCodeExt), 8)
		}
		for _, b := range m.T35.Payload {
			w.F(int(b), 8)
		}
	case MetadataTimecode:
		t := &m.Timecode
		if t.CountingType > 31 || t.NFrames > 511 || t.Seconds > 59 || t.Minutes > 59 || t.Hours > 23 ||
			t.TimeOffsetLength > 31 || (t.TimeOffsetLength < 32 && t.TimeOffsetValue>>t.TimeOffsetLength != 0) {
			return nil, fmt.Errorf("%w: timecode field out of range", ErrUnsupported)
		}
		w.F(int(t.CountingType), 5)
		w.Bool(t.FullTimestamp)
		w.Bool(t.Discontinuity)
		w.Bool(t.CountDropped)
		w.F(int(t.NFrames), 9)
		if t.FullTimestamp {
			w.F(int(t.Seconds), 6)
			w.F(int(t.Minutes), 6)
			w.F(int(t.Hours), 5)
		} else {
			w.Bool(t.SecondsPresent)
			if t.SecondsPresent {
				w.F(int(t.Seconds), 6)
				w.Bool(t.MinutesPresent)
				if t.MinutesPresent {
					w.F(int(t.Minutes), 6)
					w.Bool(t.HoursPresent)
					if t.HoursPresent {
						w.F(int(t.Hours), 5)
					}
				}
			}
		}
		w.F(int(t.TimeOffsetLength), 5)
		if t.TimeOffsetLength > 0 {
			w.F(int(t.TimeOffsetValue), int(t.TimeOffsetLength))
		}
	default:
		return append(out, m.Raw...), nil
	}
	w.TrailingBits()
	return append(out, w.Bytes()...), nil
}

func appendLeb(dst []byte, v uint64) []byte {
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

var errMeta = errors.New("gav1n: truncated metadata OBU")

// ParseMetadata parses a metadata OBU payload.
func ParseMetadata(payload []byte) (Metadata, error) {
	var m Metadata
	var typ uint64
	n := 0
	for shift := 0; ; shift += 7 {
		if n >= len(payload) || n == 8 {
			return m, errMeta
		}
		b := payload[n]
		typ |= uint64(b&0x7f) << uint(shift)
		n++
		if b&0x80 == 0 {
			break
		}
	}
	m.Type = MetadataType(typ)
	body := payload[n:]
	r := bitio.NewReader(body)
	need := func(bits int) bool { return r.Pos()+bits <= len(body)*8 }
	switch m.Type {
	case MetadataHDRCLL:
		if !need(32) {
			return m, errMeta
		}
		m.CLL.MaxCLL, m.CLL.MaxFALL = uint16(r.F(16)), uint16(r.F(16))
	case MetadataHDRMDCV:
		if !need(24 * 8) {
			return m, errMeta
		}
		for i := 0; i < 3; i++ {
			m.MDCV.Primaries[i][0], m.MDCV.Primaries[i][1] = uint16(r.F(16)), uint16(r.F(16))
		}
		m.MDCV.WhitePoint[0], m.MDCV.WhitePoint[1] = uint16(r.F(16)), uint16(r.F(16))
		m.MDCV.LuminanceMax = uint32(r.F(16))<<16 | uint32(r.F(16))
		m.MDCV.LuminanceMin = uint32(r.F(16))<<16 | uint32(r.F(16))
	case MetadataITUTT35:
		data := stripTrailing(body)
		if len(data) < 1 {
			return m, errMeta
		}
		m.T35.CountryCode = data[0]
		data = data[1:]
		if m.T35.CountryCode == 0xFF {
			if len(data) < 1 {
				return m, errMeta
			}
			m.T35.CountryCodeExt = data[0]
			data = data[1:]
		}
		m.T35.Payload = append([]byte(nil), data...)
	case MetadataTimecode:
		if !need(17) {
			return m, errMeta
		}
		t := &m.Timecode
		t.CountingType = uint8(r.F(5))
		t.FullTimestamp = r.Bool()
		t.Discontinuity = r.Bool()
		t.CountDropped = r.Bool()
		t.NFrames = uint16(r.F(9))
		if t.FullTimestamp {
			t.Seconds, t.Minutes, t.Hours = uint8(r.F(6)), uint8(r.F(6)), uint8(r.F(5))
		} else if t.SecondsPresent = r.Bool(); t.SecondsPresent {
			t.Seconds = uint8(r.F(6))
			if t.MinutesPresent = r.Bool(); t.MinutesPresent {
				t.Minutes = uint8(r.F(6))
				if t.HoursPresent = r.Bool(); t.HoursPresent {
					t.Hours = uint8(r.F(5))
				}
			}
		}
		t.TimeOffsetLength = uint8(r.F(5))
		if t.TimeOffsetLength > 0 {
			t.TimeOffsetValue = uint32(r.F(int(t.TimeOffsetLength)))
		}
		if r.Pos() > len(body)*8 {
			return m, errMeta
		}
	default:
		m.Raw = append([]byte(nil), body...)
	}
	return m, nil
}

// stripTrailing removes trailing_bits from a byte-aligned payload.
func stripTrailing(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == 0x80 {
		b = b[:len(b)-1]
	}
	return b
}

func marshalMetadata(ms []Metadata) ([][]byte, error) {
	var out [][]byte
	for i := range ms {
		b, err := ms[i].MarshalOBU()
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func parseMetadataList(raw [][]byte) []Metadata {
	var out []Metadata
	for _, p := range raw {
		if m, err := ParseMetadata(p); err == nil {
			out = append(out, m)
		}
	}
	return out
}
