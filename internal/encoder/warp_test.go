package encoder

import (
	"bytes"
	"fmt"
	"math"
	"path/filepath"

	"github.com/taigrr/gav1n/internal/bitio"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// warpedPicture resamples tp about its centre by rotation ang (radians) and
// zoom (bilinear, edge clamped).
func warpedPicture(tp *testPic, ang, zoom, dx, dy float64) *testPic {
	out := *tp
	out.pic = Picture{}
	for p := 0; p < 3; p++ {
		pw, ph := tp.w, tp.h
		sc := 1.0
		if p > 0 {
			pw, ph = (tp.w+tp.subX)>>uint(tp.subX), (tp.h+tp.subY)>>uint(tp.subY)
			sc = float64(pw) / float64(tp.w)
		}
		cx, cy := float64(pw)/2, float64(ph)/2
		ca, sa := math.Cos(ang)/zoom, math.Sin(ang)/zoom
		get := func(x, y int) int {
			x, y = min(max(x, 0), pw-1), min(max(y, 0), ph-1)
			if tp.bd == 8 {
				return int(tp.pic.Pix8[p][y*pw+x])
			}
			return int(tp.pic.Pix16[p][y*pw+x])
		}
		vals := make([]int, pw*ph)
		for y := range ph {
			for x := range pw {
				u, v := float64(x)-cx-dx*sc, float64(y)-cy-dy*sc
				sx := ca*u - sa*v + cx
				sy := sa*u + ca*v + cy
				ix, iy := int(math.Floor(sx)), int(math.Floor(sy))
				fx, fy := sx-float64(ix), sy-float64(iy)
				a := float64(get(ix, iy))*(1-fx) + float64(get(ix+1, iy))*fx
				b := float64(get(ix, iy+1))*(1-fx) + float64(get(ix+1, iy+1))*fx
				vals[y*pw+x] = int(a*(1-fy) + b*fy + 0.5)
			}
		}
		out.pic.Stride[p] = pw
		if tp.bd == 8 {
			b := make([]uint8, len(vals))
			for i, v := range vals {
				b[i] = uint8(v)
			}
			out.pic.Pix8[p] = b
		} else {
			b := make([]uint16, len(vals))
			for i, v := range vals {
				b[i] = uint16(v)
			}
			out.pic.Pix16[p] = b
		}
	}
	return &out
}

func runWarpCase(t *testing.T, w, h, bd, q, speed, frames, threads int) ([][]byte, int64) {
	base := synthPicture(w, h, bd, 1, 1, false, uint64(w*7+h))
	enc, err := New(Config{Width: w, Height: h, BitDepth: bd, SubX: 1, SubY: 1, Speed: speed, QIndex: q, Threads: threads})
	if err != nil {
		t.Fatal(err)
	}
	gm0 := gmUsed.Load()
	var tus [][]byte
	var recons [][][]uint16
	var raw bytes.Buffer
	for i := range frames {
		tp := warpedPicture(base, 0.012*float64(i), 1+0.015*float64(i), 1.5*float64(i), 0.5*float64(i))
		tu, err := enc.EncodeFrame(&tp.pic)
		if err != nil {
			t.Fatal(err)
		}
		tus = append(tus, tu)
		var rp [][]uint16
		for p := range 3 {
			rec, _, _ := enc.Recon(p)
			rp = append(rp, rec)
		}
		recons = append(recons, rp)
		raw.Write(rawRecon(enc, 3, bd))
	}
	dec := decodeOurs(t, tus)
	if len(dec) != frames {
		t.Fatalf("decoded %d frames, want %d", len(dec), frames)
	}
	for i := range dec {
		for p := range 3 {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
		}
	}
	path := filepath.Join(t.TempDir(), "out.ivf")
	writeIVF(t, path, w, h, tus)
	checkExternal(t, path, raw.Bytes(), false)
	return tus, gmUsed.Load() - gm0
}

func TestWarpedMotion(t *testing.T) {
	cases := []struct{ w, h, bd, q, speed, n int }{
		{192, 128, 8, 80, 2, 4},
		{160, 96, 10, 100, 4, 3},
		{128, 96, 8, 120, 6, 3},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_bd%d_s%d", c.w, c.h, c.bd, c.speed), func(t *testing.T) {
			_, used := runWarpCase(t, c.w, c.h, c.bd, c.q, c.speed, c.n, 1)
			t.Logf("frames with global motion: %d, motion modes %d/%d/%d", used, motionModeUsed[0].Load(), motionModeUsed[1].Load(), motionModeUsed[2].Load())
		})
	}
}

func TestWarpedMotionDeterministic(t *testing.T) {
	a, _ := runWarpCase(t, 192, 128, 8, 90, 3, 3, 1)
	b, _ := runWarpCase(t, 192, 128, 8, 90, 3, 3, 4)
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			t.Fatalf("frame %d differs between 1 and 4 threads", i)
		}
	}
}

// TestGlobalMotionForced codes every gm type (and the PrevGmParams
// prediction) with forced parameters.
func TestGlobalMotionForced(t *testing.T) {
	frame := 0
	gmTestOverride = func(ref int) (int, [6]int, bool) {
		k := frame + ref
		switch k % 4 {
		case 1:
			return spec.TRANSLATION, [6]int{(k%5 - 2) << 13, 3 << 14, gmOne, 0, 0, gmOne}, true
		case 2:
			p := [6]int{(k * 37 % 200) << gmTransPrecDiff, -(k * 11 % 90) << gmTransPrecDiff, gmOne + (k*13%60)<<gmAlphaPrecDiff, (k%7 - 3) << 4, 0, 0}
			gmForceType(&p, spec.ROTZOOM)
			return spec.ROTZOOM, p, true
		case 3:
			return spec.AFFINE, [6]int{-5 << gmTransPrecDiff, 9 << gmTransPrecDiff, gmOne - 200, 64, -90, gmOne + 300}, true
		}
		return spec.IDENTITY, gmDefault, false
	}
	defer func() { gmTestOverride = nil }()
	base := synthPicture(96, 64, 8, 1, 1, false, 5)
	enc, err := New(Config{Width: 96, Height: 64, BitDepth: 8, SubX: 1, SubY: 1, Speed: 5, QIndex: 90})
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	var recons [][][]uint16
	for i := range 5 {
		frame = i
		tp := warpedPicture(base, 0.01*float64(i), 1, float64(i), 0)
		tu, err := enc.EncodeFrame(&tp.pic)
		if err != nil {
			t.Fatal(err)
		}
		tus = append(tus, tu)
		var rp [][]uint16
		for p := range 3 {
			rec, _, _ := enc.Recon(p)
			rp = append(rp, rec)
		}
		recons = append(recons, rp)
	}
	dec := decodeOurs(t, tus)
	for i := range dec {
		for p := range 3 {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
		}
	}
}

func TestGmSubexpRoundTrip(t *testing.T) {
	for _, hp := range []bool{false, true} {
		for typ := spec.TRANSLATION; typ <= spec.AFFINE; typ++ {
			for idx := range 6 {
				absBits, precBits := gmParamBits(typ, idx, hp)
				mx := 1 << uint(absBits)
				for _, v := range []int{-mx, -mx + 1, -3, 0, 1, 77, mx - 1, mx} {
					for _, pv := range []int{-mx, -17, 0, 5, mx} {
						prec := spec.WARPEDMODEL_PREC_BITS - precBits
						round := 0
						if idx%3 == 2 {
							round = gmOne
						}
						got := gmSubexpDecode(t, typ, idx, hp, (pv<<uint(prec))+round, (v<<uint(prec))+round)
						if got != (v<<uint(prec))+round {
							t.Fatalf("typ %d idx %d hp %v v %d prev %d: got %d", typ, idx, hp, v, pv, got)
						}
					}
				}
			}
		}
	}
}

// gmSubexpDecode writes one param and reads it back like the decoder.
func gmSubexpDecode(t *testing.T, typ, idx int, hp bool, prev, val int) int {
	t.Helper()
	w := bitio.NewWriter()
	writeGmParam(w, typ, idx, hp, prev, val)
	w.ByteAlign()
	r := bitio.NewReader(append(w.Bytes(), 0, 0, 0, 0))
	absBits, precBits := gmParamBits(typ, idx, hp)
	precDiff := spec.WARPEDMODEL_PREC_BITS - precBits
	round, sub := 0, 0
	if idx%3 == 2 {
		round, sub = gmOne, 1<<uint(precBits)
	}
	mx := 1 << uint(absBits)
	ref := (prev >> uint(precDiff)) - sub
	low, high := -mx, mx+1
	n, rr := high-low, ref-low
	decSub := func(numSyms int) int {
		i, mk, k := 0, 0, 3
		for {
			b2 := k
			if i != 0 {
				b2 = k + i - 1
			}
			a := 1 << uint(b2)
			if numSyms <= mk+3*a {
				return r.NS(numSyms-mk) + mk
			}
			if r.Bool() {
				i++
				mk += a
			} else {
				return r.F(b2) + mk
			}
		}
	}
	inv := func(rc, v int) int {
		switch {
		case v > 2*rc:
			return v
		case v&1 != 0:
			return rc - ((v + 1) >> 1)
		}
		return rc + (v >> 1)
	}
	v := decSub(n)
	var x int
	if rr<<1 <= n {
		x = inv(rr, v)
	} else {
		x = n - 1 - inv(n-1-rr, v)
	}
	return ((x + low) << uint(precDiff)) + round
}
