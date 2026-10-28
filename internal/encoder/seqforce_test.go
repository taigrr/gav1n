package encoder

import (
	"fmt"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

func TestSeqForceScreenIntegerMV(t *testing.T) {
	const w, h, n = 96, 72, 6
	for _, sc := range []int{0, 1, 2} {
		for _, im := range []int{0, 1, 2} {
			t.Run(fmt.Sprint(sc, im), func(t *testing.T) {
				cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 9, QIndex: 110, Threads: 1, GopSize: 4, KeepRecon: true}
				cfg.SeqScreenContent, cfg.SeqIntegerMV = sc, im
				enc, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				var tus [][]byte
				for i := 0; i < n; i++ {
					var pic *Picture
					if i%2 == 0 {
						pic = &screenPicture(w, h, 8, 1, 1, 5, i).pic
					} else {
						pic = rcTestPicture(w, h, i)
					}
					pk, err := enc.Encode(pic, int64(i))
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
				d := decoder.New(decoder.Options{})
				var outs []decoder.Output
				for _, tu := range tus {
					if err := d.Decode(tu); err != nil {
						t.Fatal(err)
					}
					outs = append(outs, d.Outputs()...)
				}
				d.Drain()
				outs = append(outs, d.Outputs()...)
				if len(outs) != n {
					t.Fatalf("%d outputs", len(outs))
				}
				for i, o := range outs {
					for p := 0; p < 3; p++ {
						pw, ph := w, h
						if p > 0 {
							pw, ph = w/2, h/2
						}
						comparePlane(t, fmt.Sprint("frame ", i), rec[i][p], pw, ph, o.Frame, p)
					}
				}
				s := outs[0].Seq
				wantSC := map[int]int{0: 2, 1: 1, 2: 0}[sc]
				wantIM := map[int]int{0: 2, 1: 1, 2: 0}[im]
				if sc == 2 {
					wantIM = 2
				}
				if s.SeqForceScreenContentTools != wantSC || s.SeqForceIntegerMv != wantIM {
					t.Errorf("seq force sc %d intmv %d, want %d %d", s.SeqForceScreenContentTools, s.SeqForceIntegerMv, wantSC, wantIM)
				}
			})
		}
	}
}
