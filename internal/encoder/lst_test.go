package encoder

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

func TestLargeScaleTileEncode(t *testing.T) {
	const w, h = 128, 128
	var ref [][]byte
	for _, th := range []int{1, 4} {
		cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 90, Threads: th,
			TileColsLog2: 1, TileRowsLog2: 1, KeepRecon: true}
		enc, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		anchors := []*Picture{rcTestPicture(w, h, 0), rcTestPicture(w, h, 25)}
		var cams []*Picture
		var of []int
		for i := 0; i < 5; i++ {
			a := i % 2
			cams = append(cams, rcTestPicture(w, h, a*25+1+i))
			of = append(of, a)
		}
		res, err := enc.EncodeLargeScaleTile(anchors, cams, of)
		if err != nil {
			t.Fatal(err)
		}
		if ref == nil {
			ref = res.TUs
		} else {
			for i := range ref {
				if !bytes.Equal(ref[i], res.TUs[i]) {
					t.Fatalf("threads %d: tu %d differs", th, i)
				}
			}
		}
		for _, mode := range []decoder.TileListOutput{decoder.TileListFrame, decoder.TileListTiles} {
			d := decoder.New(decoder.Options{LargeScaleTile: true, TileListOutput: mode})
			var got []*decoder.Frame
			for i, tu := range res.TUs {
				if err := d.Decode(tu); err != nil {
					t.Fatalf("tu %d: %v", i, err)
				}
				for _, o := range d.Outputs() {
					got = append(got, o.Frame)
				}
			}
			if err := d.Drain(); err != nil {
				t.Fatal(err)
			}
			for _, o := range d.Outputs() {
				got = append(got, o.Frame)
			}
			got = got[len(anchors):]
			if mode == decoder.TileListFrame {
				if len(got) != len(cams) {
					t.Fatalf("got %d tile list outputs, want %d", len(got), len(cams))
				}
				for i := range cams {
					for p := 0; p < 3; p++ {
						pw, ph := w, h
						if p > 0 {
							pw, ph = w/2, h/2
						}
						comparePlane(t, fmt.Sprintf("camera %d", i), res.CameraRecon[i][p], pw, ph, got[i], p)
					}
				}
			} else if len(got) != 4*len(cams) {
				t.Fatalf("got %d tiles, want %d", len(got), 4*len(cams))
			}
		}
	}
}
