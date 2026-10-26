package encoder

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

// rcTestPicture is a moving texture with per-frame noise and a scene cut
// at frame 20.
func rcTestPicture(w, h, i int) *Picture {
	rng := rand.New(rand.NewSource(int64(i)))
	var p Picture
	fx, fy := 13.0, 17.0
	if i >= 20 {
		fx, fy = 5.0, 29.0
		rng = rand.New(rand.NewSource(int64(i) + 99))
	}
	for pl := 0; pl < 3; pl++ {
		pw, ph := w, h
		if pl > 0 {
			pw, ph = w/2, h/2
		}
		buf := make([]uint8, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				v := 128 + 60*math.Sin(float64(x+2*i)/fx)*math.Cos(float64(y+i)/fy) + rng.NormFloat64()*1.5 + 20*math.Sin(float64(x*y+i)/50)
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

func rcEncode(t *testing.T, cfg Config, n int) ([]byte, int) {
	enc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	keys := 0
	add := func(pks []Packet) {
		for _, pk := range pks {
			all = append(all, pk.Data...)
			if pk.Keyframe {
				keys++
			}
		}
	}
	for i := 0; i < n; i++ {
		pic := rcTestPicture(cfg.Width, cfg.Height, i)
		pks, err := enc.Encode(pic, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		add(pks)
	}
	pks, err := enc.Flush()
	if err != nil {
		t.Fatal(err)
	}
	add(pks)
	return all, keys
}

func TestRateControlEncode(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	const n = 30
	for _, c := range []struct {
		name string
		mode int
		gop  int
		pass int
	}{{"vbr", RCVBR, 8, 0}, {"cbr-lowdelay", RCCBR, 1, 0}, {"vbr-2pass", RCVBR, 8, 2}} {
		cfg := Config{Width: 320, Height: 192, BitDepth: 8, SubX: 1, SubY: 1, Speed: 10, QIndex: 128,
			RateControl: c.mode, BitrateKbps: 300, FPSNum: 30, FPSDen: 1, GopSize: c.gop, KeyInt: 9999}
		if c.mode == RCCBR {
			cfg.BufInitialMs, cfg.BufOptimalMs, cfg.BufSizeMs = 500, 500, 1000
		}
		if c.pass == 2 {
			p1 := cfg
			p1.Pass = 1
			enc, _ := New(p1)
			for i := 0; i < n; i++ {
				enc.Encode(rcTestPicture(cfg.Width, cfg.Height, i), int64(i))
			}
			enc.Flush()
			cfg.Pass, cfg.Stats = 2, enc.FirstPassStats()
		}
		var outs [][]byte
		for _, th := range []int{1, 4} {
			cfg.Threads = th
			out, _ := rcEncode(t, cfg, n)
			outs = append(outs, out)
		}
		kbps := float64(len(outs[0])*8) * 30 / n / 1000
		tol := 0.06
		if c.mode == RCCBR {
			tol = 0.25 // two key frames in a 1 s clip against a 1 s buffer
		}
		if math.Abs(kbps/300-1) > tol {
			t.Errorf("%s: %.1f kbps vs 300", c.name, kbps)
		}
		if !bytes.Equal(outs[0], outs[1]) {
			t.Errorf("%s: not deterministic across threads", c.name)
		}
		t.Logf("%s: %.1f kbps (target 300)", c.name, kbps)
	}
}
