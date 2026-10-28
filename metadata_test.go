package gav1n

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/taigrr/gav1n/obu"
)

func TestMetadataRoundTrip(t *testing.T) {
	const w, h, n = 64, 64, 9
	stream := []Metadata{
		{Type: MetadataHDRCLL, CLL: ContentLightLevel{MaxCLL: 1000, MaxFALL: 400}},
		{Type: MetadataHDRMDCV, MDCV: MasteringDisplay{Primaries: [3][2]uint16{{34000, 16000}, {13250, 34500}, {7500, 3000}},
			WhitePoint: [2]uint16{15635, 16450}, LuminanceMax: 1000 << 8, LuminanceMin: 50}},
	}
	frameMeta := func(i int) []Metadata {
		tc := Timecode{CountingType: 2, NFrames: uint16(i), SecondsPresent: true, Seconds: uint8(i), TimeOffsetLength: 7, TimeOffsetValue: 99}
		if i%2 == 0 {
			tc.MinutesPresent, tc.Minutes = true, 3
		}
		if i == 8 {
			tc = Timecode{FullTimestamp: true, Discontinuity: true, NFrames: 300, Seconds: 59, Minutes: 7, Hours: 23}
		}
		ms := []Metadata{{Type: MetadataTimecode, Timecode: tc}}
		if i%3 == 0 {
			ms = append(ms, Metadata{Type: MetadataITUTT35, T35: ITUTT35{CountryCode: 0xB5, Payload: []byte{0, 0x3c, 0, 1, 4, byte(i), 0}}})
		}
		if i == 4 {
			ms = append(ms, Metadata{Type: MetadataITUTT35, T35: ITUTT35{CountryCode: 0xFF, CountryCodeExt: 7, Payload: []byte{9}}})
		}
		return ms
	}
	for _, low := range []bool{false, true} {
		enc, err := NewEncoder(EncoderOptions{Width: w, Height: h, BitDepth: 8, Format: Chroma420, Speed: 9, Quality: 30,
			KeyframeInterval: 6, LowDelay: low, GopSize: 4, Metadata: stream})
		if err != nil {
			t.Fatal(err)
		}
		var pkts []Packet
		for i := 0; i < n; i++ {
			f := metaFrame(w, h, i)
			f.Metadata = frameMeta(i)
			p, err := enc.Encode(f)
			if err != nil {
				t.Fatal(err)
			}
			pkts = append(pkts, p...)
		}
		p, err := enc.Flush()
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p...)
		dec, err := NewDecoder(DecoderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var got [][]Metadata
		for _, pk := range pkts {
			if err := dec.Decode(pk.Data); err != nil {
				t.Fatal(err)
			}
			drainFrames(t, dec, func(f *Frame) { got = append(got, f.Metadata) })
		}
		dec.Flush()
		drainFrames(t, dec, func(f *Frame) { got = append(got, f.Metadata) })
		dec.Close()
		if len(got) != n {
			t.Fatalf("lowdelay %v: %d frames", low, len(got))
		}
		for i := range got {
			want := frameMeta(i)
			if i%6 == 0 {
				want = append(append([]Metadata(nil), stream...), want...)
			}
			if !reflect.DeepEqual(got[i], want) {
				t.Errorf("lowdelay %v frame %d:\n got %+v\nwant %+v", low, i, got[i], want)
			}
		}
	}
}

func metaFrame(w, h, idx int) *Frame {
	f := &Frame{Width: w, Height: h, BitDepth: 8, Format: Chroma420}
	for p := 0; p < 3; p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = w/2, h/2
		}
		pl := &f.Planes[p]
		pl.Width, pl.Height, pl.Stride = pw, ph, pw
		pl.Pix8 = make([]uint8, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				pl.Pix8[y*pw+x] = uint8((x*3+idx*2)^(y*5+p*40)) / 2
			}
		}
	}
	return f
}

func TestAnnexBOutput(t *testing.T) {
	const w, h, n = 64, 48, 7
	enc := func(annexb bool) []Packet {
		e, err := NewEncoder(EncoderOptions{Width: w, Height: h, BitDepth: 8, Format: Chroma420, Speed: 9, Quality: 30,
			GopSize: 4, AnnexB: annexb, Metadata: []Metadata{{Type: MetadataHDRCLL, CLL: ContentLightLevel{MaxCLL: 5}}}})
		if err != nil {
			t.Fatal(err)
		}
		var out []Packet
		for i := 0; i < n; i++ {
			p, err := e.Encode(metaFrame(w, h, i))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, p...)
		}
		p, err := e.Flush()
		if err != nil {
			t.Fatal(err)
		}
		return append(out, p...)
	}
	lo, ab := enc(false), enc(true)
	if len(lo) != len(ab) {
		t.Fatalf("%d vs %d packets", len(lo), len(ab))
	}
	var stream []byte
	for i := range ab {
		tus, err := obu.AnnexBToLowOverhead(ab[i].Data)
		if err != nil || len(tus) != 1 || !bytes.Equal(tus[0], lo[i].Data) {
			t.Fatalf("packet %d: annex b does not convert back (%v)", i, err)
		}
		stream = append(stream, ab[i].Data...)
	}
	for _, f := range []BitstreamFormat{FormatAnnexB, FormatAuto} {
		dec, err := NewDecoder(DecoderOptions{Format: f})
		if err != nil {
			t.Fatal(err)
		}
		if err := dec.Decode(stream); err != nil {
			t.Fatal(err)
		}
		dec.Flush()
		got := 0
		drainFrames(t, dec, func(*Frame) { got++ })
		dec.Close()
		if got != n {
			t.Fatalf("format %v: %d frames", f, got)
		}
	}
}
