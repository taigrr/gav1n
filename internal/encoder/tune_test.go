package encoder

import (
	"bytes"
	"fmt"
	"math"
	"testing"
)

func TestTuneSSIM(t *testing.T) {
	for _, bd := range []int{8, 10} {
		t.Run(fmt.Sprintf("%dbit", bd), func(t *testing.T) {
			w, h := 136, 100
			base := synthPicture(w, h, bd, 1, 1, false, 3)
			var outs [][]byte
			for _, threads := range []int{1, 4} {
				enc, err := New(Config{Width: w, Height: h, BitDepth: bd, SubX: 1, SubY: 1, Speed: 8, QIndex: 110,
					GopSize: 4, KeepRecon: true, Threads: threads, Tune: TuneSSIM})
				if err != nil {
					t.Fatal(err)
				}
				var all []byte
				var tus [][]byte
				for i := 0; i < 6; i++ {
					tp := shiftedPicture(base, i, i)
					pks, err := enc.Encode(&tp.pic, int64(i))
					if err != nil {
						t.Fatal(err)
					}
					for _, pk := range pks {
						all = append(all, pk.Data...)
						tus = append(tus, pk.Data)
					}
				}
				pks, _ := enc.Flush()
				for _, pk := range pks {
					all = append(all, pk.Data...)
					tus = append(tus, pk.Data)
				}
				recons := enc.ReconFrames()
				dec := decodeOurs(t, tus)
				if len(dec) != 6 {
					t.Fatalf("decoded %d", len(dec))
				}
				for i := range dec {
					for p := 0; p < 3; p++ {
						_, pw, ph := enc.Recon(p)
						comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
					}
				}
				outs = append(outs, all)
			}
			if !bytes.Equal(outs[0], outs[1]) {
				t.Fatal("SSIM-tuned output depends on thread count")
			}
		})
	}
}

func TestSSIMMapNormalized(t *testing.T) {
	const w, h = 128, 96
	pb := newPlane[uint16](w, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := 512
			if x >= w/2 {
				v += ((x*7 + y*13) % 64) * 8
			}
			pb.pix[y*w+x] = uint16(v)
		}
	}
	var m ssimMap
	buildSSIMMap(&m, &pb, h/4, w/4, 10)
	logSum := 0.0
	for _, f := range m.factor {
		logSum += math.Log(f)
	}
	if math.Abs(logSum/float64(len(m.factor))) > 1e-9 {
		t.Fatalf("geometric mean %v, want 1", math.Exp(logSum/float64(len(m.factor))))
	}
	if flat, tex := m.factor[0], m.factor[m.cols-1]; !(flat < 1 && tex > 1) {
		t.Fatalf("flat factor %v, textured %v", flat, tex)
	}
	if s := m.scale(0, 0, w/4, h/4); math.Abs(s-1) > 1e-9 {
		t.Fatalf("frame scale %v", s)
	}
}
