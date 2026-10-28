package encoder

import (
	"fmt"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

func TestFrameIDsAndRemovalTimes(t *testing.T) {
	const w, h, n = 96, 64, 11
	for _, c := range []struct {
		gop, scal int
		ids, dm   bool
		refsShort bool
		errRes    bool
	}{
		{16, 0, true, true, false, false},
		{1, 0, true, false, true, false},
		{1, ScalabilityL1T3, true, true, false, false},
		{1, ScalabilityL2T2, true, true, false, false},
		{4, 0, false, true, false, true},
	} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 9, QIndex: 120, Threads: 2, GopSize: c.gop,
				KeepRecon: true, KeyInt: 7}
			cfg.FrameIDs, cfg.DecoderModel, cfg.Scalability = c.ids, c.dm, c.scal
			cfg.ShortRefs, cfg.ErrorResilient = c.refsShort, c.errRes
			enc, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var tus [][]byte
			for i := 0; i < n; i++ {
				pk, err := enc.Encode(rcTestPicture(w, h, i), int64(i))
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range pk {
					tus = append(tus, p.Data)
				}
			}
			pk, _ := enc.Flush()
			for _, p := range pk {
				tus = append(tus, p.Data)
			}
			rec := enc.ReconFrames()
			d := decoder.New(decoder.Options{AllLayers: true})
			var outs []decoder.Output
			for i, tu := range tus {
				if err := d.Decode(tu); err != nil {
					t.Fatalf("tu %d: %v", i, err)
				}
				outs = append(outs, d.Outputs()...)
			}
			if err := d.Drain(); err != nil {
				t.Fatal(err)
			}
			outs = append(outs, d.Outputs()...)
			if len(outs) != len(rec) {
				t.Fatalf("%d outputs, %d recons", len(outs), len(rec))
			}
			for i, o := range outs {
				f := o.Frame
				for p := 0; p < 3; p++ {
					pw, ph := f.Width, f.Height
					if p > 0 {
						pw, ph = (pw+1)/2, (ph+1)/2
					}
					comparePlane(t, fmt.Sprint("frame ", i), rec[i][p], pw, ph, f, p)
				}
			}
			s := outs[0].Seq
			if s.FrameIDNumbersPresent != c.ids || s.DecoderModelInfoPresent != c.dm {
				t.Fatalf("seq ids %v model %v", s.FrameIDNumbersPresent, s.DecoderModelInfoPresent)
			}
		})
	}
}
