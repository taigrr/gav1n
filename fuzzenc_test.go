package gav1n_test

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/taigrr/gav1n"
)

// fuzzReader hands out values from the fuzz input (zeros once exhausted).
type fuzzReader struct{ b []byte }

func (r *fuzzReader) u8() int {
	if len(r.b) == 0 {
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return int(v)
}

func (r *fuzzReader) n(k int) int { return r.u8() % k }
func (r *fuzzReader) bit() bool   { return r.u8()&1 != 0 }

// fuzzOptions maps fuzz bytes to EncoderOptions, including out-of-range
// values that NewEncoder must reject with ErrInvalidOption/ErrUnsupported.
func fuzzOptions(r *fuzzReader) gav1n.EncoderOptions {
	o := gav1n.EncoderOptions{
		Width: 1 + r.n(72), Height: 1 + r.n(56),
		BitDepth:         []int{0, 8, 10, 12, 9, 16}[r.n(6)],
		Format:           gav1n.ChromaFormat(r.n(5)),
		Speed:            r.n(12),
		RateControl:      gav1n.RateControl(r.n(5)),
		Quality:          r.n(70),
		Lossless:         r.n(10) == 0,
		BitrateKbps:      r.n(4) * 100,
		KeyframeInterval: r.n(8),
		Threads:          r.n(5),
		Tune:             gav1n.Tune(r.n(3)),
		AQMode:           gav1n.AQMode(r.n(6)),
		DeltaLF:          r.n(4),
		QuantMatrix:      r.bit(),
		ErrorResilient:   r.bit(),
		ShortRefs:        r.bit(),
		NoIntraBC:        r.bit(),
		FrameIDs:         r.bit(),
		Superblock128:    r.bit(),
		ForwardKeyframes: r.bit(),
		AnnexB:           r.bit(),
		GopSize:          r.n(18),
		LowDelay:         r.bit(),
		TileColsLog2:     r.n(4),
		TileRowsLog2:     r.n(4),
		TileGroups:       r.n(4),
	}
	if r.n(4) == 0 {
		o.SwitchFrameInterval = r.n(5)
	}
	if r.n(6) == 0 {
		o.FilmGrain = true
		o.DenoiseLevel = r.n(60)
	}
	if r.n(5) == 0 {
		o.ScalabilityMode = gav1n.ScalabilityMode(r.n(7))
	}
	if r.n(5) == 0 {
		o.SuperresMode, o.SuperresDenom, o.SuperresQThreshold = gav1n.SuperresMode(r.n(4)), r.n(20), r.n(300)
	}
	if r.n(5) == 0 {
		o.ResizeMode, o.ResizeDenom, o.ResizeKFDenom = gav1n.ResizeMode(r.n(5)), r.n(20), r.n(20)
	}
	if r.n(6) == 0 {
		o.TileWidthsSB = []int{r.n(4), r.n(4)}
		o.TileHeightsSB = []int{r.n(3)}
	}
	if r.n(8) == 0 {
		o.StillPicture = true
		o.ReducedStillHeader = r.bit()
	}
	o.TimingInfo = r.bit()
	o.DecoderModel = r.bit()
	o.DisplayDelay = r.bit()
	o.MinQuantizer, o.MaxQuantizer = r.n(70), r.n(70)
	if r.n(8) == 0 {
		o.Level = r.n(32)
	}
	if r.n(3) == 0 {
		o.Usage = gav1n.Usage(r.n(3))
	}
	return o
}

// FuzzEncode encodes fuzzer-chosen options and pixels: NewEncoder may only
// fail with ErrInvalidOption / ErrUnsupported, Encode and Flush must not
// fail or panic, and the output must decode cleanly.
func FuzzEncode(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{40, 30, 1, 0, 9, 0, 30})
	f.Add([]byte{63, 50, 2, 3, 6, 3, 20, 0, 3, 2, 1, 2, 1, 1, 0, 1, 1, 1, 1, 0, 1, 8})
	f.Add(binary.LittleEndian.AppendUint64(nil, 0x0123456789abcdef))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := &fuzzReader{b: data}
		o := fuzzOptions(r)
		if o.Speed < 5 && o.Width*o.Height > 32*32 {
			o.Speed = 5 // keep slow presets on tiny frames only
		}
		enc, err := gav1n.NewEncoder(o)
		if err != nil {
			if !errors.Is(err, gav1n.ErrInvalidOption) && !errors.Is(err, gav1n.ErrUnsupported) {
				t.Fatalf("NewEncoder: unexpected error %v for %+v", err, o)
			}
			return
		}
		bd := max(o.BitDepth, 8)
		n := 1 + r.n(4)
		if o.StillPicture {
			n = 1
		}
		var tus [][]byte
		for i := 0; i < n; i++ {
			fr := synthFrame(o.Width, o.Height, bd, o.Format, i)
			// overwrite with fuzz pixels
			for p := 0; p < fr.NumPlanes(); p++ {
				pl := &fr.Planes[p]
				for k := range pl.Pix8 {
					pl.Pix8[k] = byte(r.u8())
				}
				for k := range pl.Pix16 {
					pl.Pix16[k] = uint16(r.u8()<<(bd-8)) | uint16(r.u8())&(1<<(bd-8)-1)
				}
				if len(r.b) == 0 {
					break
				}
			}
			pks, err := enc.Encode(fr)
			if err != nil {
				t.Fatalf("Encode %d: %v for %+v", i, err, o)
			}
			for _, p := range pks {
				tus = append(tus, p.Data)
			}
		}
		pks, err := enc.Flush()
		if err != nil {
			t.Fatalf("Flush: %v for %+v", err, o)
		}
		for _, p := range pks {
			tus = append(tus, p.Data)
		}
		enc.Close()
		d, _ := gav1n.NewDecoder(gav1n.DecoderOptions{})
		got := 0
		for _, tu := range tus {
			if err := d.Decode(tu); err != nil {
				t.Fatalf("decoding our output: %v for %+v", err, o)
			}
			for {
				fr, err := d.NextFrame()
				if err != nil {
					break
				}
				got++
				fr.Release()
			}
		}
		d.Flush()
		for {
			fr, err := d.NextFrame()
			if err != nil {
				break
			}
			got++
			fr.Release()
		}
		if got == 0 && len(tus) > 0 {
			t.Fatalf("no frames decoded for %+v", o)
		}
		d.Close()
	})
}
