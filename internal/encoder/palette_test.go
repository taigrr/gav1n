package encoder

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
)

// screenPicture synthesises screen-like content: flat background, colored
// windows and "text" strokes from a small palette. scroll shifts the text.
func screenPicture(w, h, bd, subX, subY int, seed uint64, scroll int) *testPic {
	tp := &testPic{w: w, h: h, bd: bd, subX: subX, subY: subY}
	label := make([]uint8, w*h)
	rnd := rand.New(rand.NewPCG(seed, 7))
	for i := 0; i < 6; i++ {
		x0, y0 := rnd.IntN(w), rnd.IntN(h)
		x1, y1 := min(w, x0+8+rnd.IntN(w/2)), min(h, y0+8+rnd.IntN(h/2))
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				label[y*w+x] = uint8(1 + i%3)
			}
		}
	}
	glyphs := rand.New(rand.NewPCG(seed, 11))
	for gy := 2; gy+7 < h; gy += 10 {
		for gx := 2; gx+5 < w; gx += 7 {
			bits := glyphs.Uint32()
			col := uint8(4 + (gx/7+gy/10)%3)
			for y := 0; y < 7; y++ {
				for x := 0; x < 5; x++ {
					if bits>>(uint(y*5+x)%32)&1 != 0 {
						xx := gx + x + scroll
						if xx < w {
							label[(gy+y)*w+xx] = col
						}
					}
				}
			}
		}
	}
	maxV := (1 << uint(bd)) - 1
	pal := [3][7]float64{
		{0.95, 0.2, 0.55, 0.75, 0.05, 0.4, 0.3},
		{0.5, 0.3, 0.7, 0.5, 0.5, 0.2, 0.8},
		{0.5, 0.7, 0.4, 0.5, 0.5, 0.6, 0.3},
	}
	for p := 0; p < 3; p++ {
		pw, ph, sx, sy := w, h, 0, 0
		if p > 0 {
			pw, ph, sx, sy = (w+subX)>>uint(subX), (h+subY)>>uint(subY), subX, subY
		}
		tp.pic.Stride[p] = pw
		vals := make([]int, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				l := label[min(y<<uint(sy), h-1)*w+min(x<<uint(sx), w-1)]
				vals[y*pw+x] = int(pal[p][l] * float64(maxV))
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

// encodeClip encodes pics, checks our decoder (and aomdec/dav1d when
// available) against the encoder recon and returns total bytes and mean
// PSNR.
func encodeClip(t *testing.T, pics []*testPic, q, speed, tiles int, external bool) (int, float64) {
	t.Helper()
	tp0 := pics[0]
	enc, err := New(Config{Width: tp0.w, Height: tp0.h, BitDepth: tp0.bd, SubX: tp0.subX, SubY: tp0.subY, Speed: speed, QIndex: q, Threads: 1 + 3*tiles, TileColsLog2: tiles, TileRowsLog2: tiles})
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	var recons [][][]uint16
	var raw bytes.Buffer
	total := 0
	var ps float64
	for _, tp := range pics {
		tu, err := enc.EncodeFrame(&tp.pic)
		if err != nil {
			t.Fatal(err)
		}
		tus = append(tus, tu)
		total += len(tu)
		var rp [][]uint16
		for p := 0; p < 3; p++ {
			rec, _, _ := enc.Recon(p)
			rp = append(rp, rec)
		}
		recons = append(recons, rp)
		raw.Write(rawRecon(enc, 3, tp0.bd))
		ps += psnr(tp, enc)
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
	if external {
		path := filepath.Join(t.TempDir(), "out.ivf")
		writeIVF(t, path, tp0.w, tp0.h, tus)
		checkExternal(t, path, raw.Bytes(), false)
	}
	return total, ps / float64(len(pics))
}

func withScreenMode(mode int, f func()) {
	old := screenMode
	screenMode = mode
	defer func() { screenMode = old }()
	f()
}

func TestScreenDetect(t *testing.T) {
	sc := screenPicture(128, 96, 8, 1, 1, 1, 0)
	nat := synthPicture(128, 96, 8, 1, 1, false, 1)
	for _, c := range []struct {
		tp   *testPic
		want bool
	}{{sc, true}, {nat, false}} {
		fe := newCore[uint8](&Encoder{cfg: Config{Width: 128, Height: 96, BitDepth: 8, SubX: 1, SubY: 1}, seq: seqParams{subX: 1, subY: 1, numPlanes: 3}})
		if err := fe.loadSource(&c.tp.pic); err != nil {
			t.Fatal(err)
		}
		if got := fe.detectScreenContent(); got != c.want {
			t.Errorf("detectScreenContent = %v, want %v", got, c.want)
		}
	}
}

func TestPaletteScreen(t *testing.T) {
	cases := []struct {
		w, h, bd, sx, sy int
		q, speed, n      int
		tiles            int
	}{
		{96, 72, 8, 1, 1, 100, 6, 1, 0},
		{96, 72, 8, 1, 1, 100, 6, 3, 0},
		{77, 53, 10, 1, 1, 80, 8, 1, 0},
		{80, 48, 10, 1, 1, 120, 8, 3, 0},
		{64, 64, 8, 0, 0, 100, 4, 1, 0},
		{72, 40, 8, 0, 0, 140, 8, 3, 0},
		{64, 48, 10, 0, 0, 60, 8, 2, 0},
		{256, 160, 8, 1, 1, 100, 6, 2, 1},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%dx%d_bd%d_%d%d_q%d_s%d_n%d", c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed, c.n)
		t.Run(name, func(t *testing.T) {
			var pics []*testPic
			for i := 0; i < c.n; i++ {
				pics = append(pics, screenPicture(c.w, c.h, c.bd, c.sx, c.sy, uint64(c.w), 2*i))
			}
			var onB, offB int
			var onP, offP float64
			withScreenMode(1, func() { onB, onP = encodeClip(t, pics, c.q, c.speed, c.tiles, true) })
			withScreenMode(-1, func() { offB, offP = encodeClip(t, pics, c.q, c.speed, c.tiles, false) })
			t.Logf("palette on: %d bytes %.2f dB; off: %d bytes %.2f dB (%.1f%% size)", onB, onP, offB, offP, 100*float64(onB)/float64(offB))
		})
	}
}

func TestPaletteNSAndColors(t *testing.T) {
	// round trip ns(n) through an adapting sink by checking bit counts.
	for n := 2; n <= 8; n++ {
		w := bitsNeeded(n)
		m := (1 << uint(w)) - n
		for v := 0; v < n; v++ {
			s := sink{counting: true}
			writeNS(&s, v, n)
			want := w - 1
			if v >= m {
				want = w
			}
			if s.cost != want*costOne {
				t.Fatalf("ns(%d) v=%d cost %d want %d bits", n, v, s.cost/costOne, want)
			}
		}
	}
}
