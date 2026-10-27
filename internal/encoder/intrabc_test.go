package encoder

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
)

// textPicture draws lines of "text" from a small glyph alphabet on 8x8
// cells (so glyph blocks repeat exactly), plus a colored window.
func textPicture(w, h, bd, subX, subY int, seed uint64) *testPic {
	tp := &testPic{w: w, h: h, bd: bd, subX: subX, subY: subY}
	label := make([]uint8, w*h)
	rnd := rand.New(rand.NewPCG(seed, 3))
	var glyphs [5]uint64
	for i := range glyphs {
		glyphs[i] = rnd.Uint64()
	}
	for x := w / 2; x < w; x++ {
		for y := 0; y < h/3; y++ {
			label[y*w+x] = 1
		}
	}
	for cy := 0; cy+8 <= h; cy += 8 {
		if rnd.IntN(4) == 0 {
			continue
		}
		for cx := 0; cx+8 <= w; cx += 8 {
			gl := glyphs[rnd.IntN(len(glyphs))]
			col := uint8(2 + (cy/8)%2)
			for y := 1; y < 7; y++ {
				for x := 1; x < 7; x++ {
					if gl>>uint(y*8+x)&1 != 0 {
						label[(cy+y)*w+cx+x] = col
					}
				}
			}
		}
	}
	maxV := (1 << uint(bd)) - 1
	pal := [3][4]float64{{0.9, 0.3, 0.05, 0.6}, {0.5, 0.7, 0.5, 0.2}, {0.5, 0.4, 0.5, 0.8}}
	for p := 0; p < 3; p++ {
		pw, ph, sx, sy := w, h, 0, 0
		if p > 0 {
			pw, ph, sx, sy = (w+subX)>>uint(subX), (h+subY)>>uint(subY), subX, subY
		}
		tp.pic.Stride[p] = pw
		vals := make([]int, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				vals[y*pw+x] = int(pal[p][label[min(y<<uint(sy), h-1)*w+min(x<<uint(sx), w-1)]] * float64(maxV))
			}
		}
		if bd == 8 {
			b := make([]uint8, len(vals))
			for i, v := range vals {
				b[i] = uint8(v)
			}
			tp.pic.Pix8[p] = b
		} else {
			b := make([]uint16, len(vals))
			for i, v := range vals {
				b[i] = uint16(v)
			}
			tp.pic.Pix16[p] = b
		}
	}
	return tp
}

func countIntrabc(enc *Encoder) int {
	var blocks []blockInfo
	switch fe := enc.core.(type) {
	case *frameEnc[uint8]:
		blocks = fe.blocks
	case *frameEnc[uint16]:
		blocks = fe.blocks
	}
	n := 0
	for i := range blocks {
		if blocks[i].useIntrabc {
			n++
		}
	}
	return n
}

// encodeIntrabc encodes pics, checks recon against our decoder and returns
// the stream and the number of intrabc blocks of the last frame.
func encodeIntrabc(t *testing.T, pics []*testPic, cfg Config) ([]byte, int) {
	t.Helper()
	tp0 := pics[0]
	cfg.Width, cfg.Height, cfg.BitDepth, cfg.SubX, cfg.SubY = tp0.w, tp0.h, tp0.bd, tp0.subX, tp0.subY
	enc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	var recons [][][]uint16
	var all bytes.Buffer
	n := 0
	for _, tp := range pics {
		tu, err := enc.EncodeFrame(&tp.pic)
		if err != nil {
			t.Fatal(err)
		}
		n += countIntrabc(enc)
		tus = append(tus, tu)
		all.Write(tu)
		var rp [][]uint16
		for p := 0; p < 3; p++ {
			rec, _, _ := enc.Recon(p)
			rp = append(rp, rec)
		}
		recons = append(recons, rp)
	}
	dec := decodeOurs(t, tus)
	if len(dec) != len(pics) {
		t.Fatalf("decoded %d frames, want %d", len(dec), len(pics))
	}
	for i := range dec {
		for p := 0; p < 3; p++ {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
		}
	}
	return all.Bytes(), n
}

func TestIntrabc(t *testing.T) {
	cases := []struct {
		w, h, bd, sx, sy int
		q, speed, tiles  int
		gop              int
		mayMiss          bool
	}{
		{192, 128, 8, 1, 1, 100, 6, 0, 1, false},
		{200, 136, 10, 1, 1, 80, 6, 0, 1, false},
		{160, 96, 8, 0, 0, 120, 8, 0, 1, false},
		{176, 112, 8, 1, 0, 60, 4, 0, 1, false},
		{384, 256, 8, 1, 1, 100, 6, 1, 1, false},
		{256, 192, 10, 1, 1, 140, 8, 1, 2, true},
		{128, 96, 8, 1, 1, 0, 8, 0, 1, true},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%dx%d_bd%d_%d%d_q%d_s%d_t%d", c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed, c.tiles)
		t.Run(name, func(t *testing.T) {
			var pics []*testPic
			for i := 0; i < 2; i++ {
				pics = append(pics, textPicture(c.w, c.h, c.bd, c.sx, c.sy, uint64(c.w+i)))
			}
			withScreenMode(1, func() {
				var ref []byte
				for _, th := range []int{1, 4} {
					cfg := Config{Speed: c.speed, QIndex: c.q, Threads: th, TileColsLog2: c.tiles, TileRowsLog2: c.tiles, GopSize: c.gop}
					out, n := encodeIntrabc(t, pics, cfg)
					if n == 0 && !c.mayMiss {
						t.Errorf("threads %d: no intrabc blocks", th)
					}
					t.Logf("threads %d: %d bytes, %d intrabc blocks", th, len(out), n)
					if ref == nil {
						ref = out
					} else if !bytes.Equal(ref, out) {
						t.Errorf("threads %d output differs from threads 1", th)
					}
				}
				cfg := Config{Speed: c.speed, QIndex: c.q, Threads: 1, TileColsLog2: c.tiles, TileRowsLog2: c.tiles, GopSize: c.gop}
				cfg.NoIntraBC = true
				off, n := encodeIntrabc(t, pics, cfg)
				if n != 0 {
					t.Errorf("NoIntraBC: %d intrabc blocks", n)
				}
				t.Logf("intrabc off: %d bytes (on %.1f%%)", len(off), 100*float64(len(ref))/float64(len(off)))
			})
		})
	}
}

func TestIntrabcAQ(t *testing.T) {
	pics := []*testPic{textPicture(192, 128, 8, 1, 1, 9)}
	for _, m := range []struct {
		mode, dlf int
	}{{AQVariance, 0}, {AQDeltaQ, 2}, {aqTestSeg, 0}, {aqTestLossless, 0}, {aqTestDelta, 0}} {
		t.Run(fmt.Sprint(m.mode, "_", m.dlf), func(t *testing.T) {
			withScreenMode(1, func() {
				var ref []byte
				for _, th := range []int{1, 4} {
					out, n := encodeIntrabc(t, pics, Config{Speed: 6, QIndex: 100, Threads: th, AQMode: m.mode, DeltaLF: m.dlf})
					if n == 0 {
						t.Errorf("threads %d: no intrabc blocks", th)
					}
					if ref == nil {
						ref = out
					} else if !bytes.Equal(ref, out) {
						t.Errorf("threads %d output differs", th)
					}
				}
			})
		})
	}
}
