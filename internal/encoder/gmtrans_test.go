package encoder

import (
	"fmt"
	"math"
	"testing"
)

// panPicture is a smooth texture translated by (dx, dy) * i pixels.
func panPicture(w, h, i int, dx, dy float64) *Picture {
	var p Picture
	for pl := 0; pl < 3; pl++ {
		pw, ph, s := w, h, 1.0
		if pl > 0 {
			pw, ph, s = w/2, h/2, 2
		}
		buf := make([]uint8, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				fx, fy := float64(x)*s+dx*float64(i), float64(y)*s+dy*float64(i)
				v := 128 + 50*math.Sin(fx/7.3)*math.Cos(fy/5.1) + 30*math.Sin((fx+fy)/3.7) + 20*math.Cos(fx*fy/400)
				if pl > 0 {
					v = 128 + (v-128)/3
				}
				buf[y*pw+x] = uint8(max(0, min(255, int(v))))
			}
		}
		p.Pix8[pl], p.Stride[pl] = buf, pw
	}
	return &p
}

func TestGlobalMotionTranslation(t *testing.T) {
	const w, h, n = 160, 96, 4
	before := gmTransUsed.Load()
	speedTweak = func(s *speedCfg) { s.gmTrans = true }
	defer func() { speedTweak = nil }()
	cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 4, QIndex: 100, Threads: 2}
	enc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	var recons [][3][]uint16
	for i := 0; i < n; i++ {
		tu, err := enc.EncodeFrame(panPicture(w, h, i, 3.25, -1.5))
		if err != nil {
			t.Fatal(err)
		}
		tus = append(tus, tu)
		var rp [3][]uint16
		for p := 0; p < 3; p++ {
			rp[p], _, _ = enc.Recon(p)
		}
		recons = append(recons, rp)
	}
	dec := decodeOurs(t, tus)
	for i := range dec {
		for p := 0; p < 3; p++ {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprint("frame ", i), recons[i][p], pw, ph, dec[i], p)
		}
	}
	if gmTransUsed.Load() == before {
		t.Errorf("no TRANSLATION global motion coded")
	}
}
