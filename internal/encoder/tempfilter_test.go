package encoder

import (
	"fmt"
	"math/rand"
	"testing"
)

func synthFrame(w, h, dx, dy, t int) []uint8 {
	pix := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			X, Y := x+dx*t, y+dy*t
			v := 128 + 60*((X/8+Y/8)%2) - 30 + (X*3+Y*5)%40
			pix[y*w+x] = uint8(v)
		}
	}
	return pix
}

func mkPic(luma []uint8, w, h int, rng *rand.Rand, sigma float64) *Picture {
	cw, ch := (w+1)/2, (h+1)/2
	p := &Picture{Stride: [3]int{w, cw, cw}}
	p.Pix8[0] = make([]uint8, w*h)
	for i, v := range luma {
		n := float64(v) + rng.NormFloat64()*sigma
		p.Pix8[0][i] = uint8(min(max(n+0.5, 0), 255))
	}
	for c := 1; c < 3; c++ {
		p.Pix8[c] = make([]uint8, cw*ch)
		for i := range p.Pix8[c] {
			p.Pix8[c][i] = uint8(min(max(128+rng.NormFloat64()*sigma, 0), 255))
		}
	}
	return p
}

func mse8(a, b []uint8) float64 {
	var s float64
	for i := range a {
		d := float64(a[i]) - float64(b[i])
		s += d * d
	}
	return s / float64(len(a))
}

func TestTemporalFilterDenoises(t *testing.T) {
	const w, h = 96, 64
	rng := rand.New(rand.NewSource(1))
	for _, motion := range []int{0, 1} {
		var frames []*Picture
		var truth []uint8
		for i := 0; i < 7; i++ {
			l := synthFrame(w, h, motion, 0, i)
			if i == 3 {
				truth = l
			}
			frames = append(frames, mkPic(l, w, h, rng, 6))
		}
		out := temporalFilter(nil, frames, 3, w, h, 1, 1, 3, 8, 5, 128, 6)
		before := mse8(frames[3].Pix8[0], truth)
		after := mse8(out.Pix8[0], truth)
		t.Logf("motion %d: mse %.2f -> %.2f", motion, before, after)
		if lim := []float64{0.4, 0.7}[motion]; after > before*lim {
			t.Errorf("motion %d: insufficient denoise %.2f -> %.2f", motion, before, after)
		}
		id := temporalFilter(nil, frames, 3, w, h, 1, 1, 3, 8, 0, 128, 6)
		if mse8(id.Pix8[0], frames[3].Pix8[0]) != 0 {
			t.Error("strength 0 must copy center")
		}
	}
}

func TestTemporalFilter16(t *testing.T) {
	const w, h = 40, 24
	rng := rand.New(rand.NewSource(2))
	var frames []*Picture
	for i := 0; i < 3; i++ {
		p := mkPic(synthFrame(w, h, 0, 0, i), w, h, rng, 3)
		q := &Picture{Stride: p.Stride}
		for c := 0; c < 3; c++ {
			q.Pix16[c] = make([]uint16, len(p.Pix8[c]))
			for j, v := range p.Pix8[c] {
				q.Pix16[c][j] = uint16(v) << 2
			}
		}
		frames = append(frames, q)
	}
	out := temporalFilter(nil, frames, 1, w, h, 1, 1, 3, 10, 5, 100, 6)
	if len(out.Pix16[0]) != w*h || len(out.Pix8[0]) != 0 {
		t.Fatal("expected 16-bit output")
	}
}

func TestTPLStaticBoost(t *testing.T) {
	const w, h = 128, 64
	order := []tplFrame{
		{disp: 0, layer: 0},
		{disp: 8, refs: []int{0}, layer: 1},
		{disp: 4, refs: []int{0, 8}, layer: 2},
		{disp: 2, refs: []int{0, 4}, layer: 3},
		{disp: 1, refs: []int{0, 2}, layer: 4},
		{disp: 3, refs: []int{2, 4}, layer: 4},
		{disp: 6, refs: []int{4, 8}, layer: 3},
		{disp: 5, refs: []int{4, 6}, layer: 4},
		{disp: 7, refs: []int{6, 8}, layer: 4},
	}
	run := func(motion bool) tplResult {
		rng := rand.New(rand.NewSource(3))
		frames := make([]*Picture, 9)
		for i := range frames {
			var l []uint8
			if motion {
				l = make([]uint8, w*h)
				for j := range l {
					l[j] = uint8(rng.Intn(256))
				}
			} else {
				l = synthFrame(w, h, 0, 0, 0)
			}
			frames[i] = mkPic(l, w, h, rng, 2)
		}
		return tplAnalysis(nil, frames, order, w, h, 8, 128, 6, 0)
	}
	st, mo := run(false), run(true)
	t.Logf("static %v r0 %v", st.qDelta, st.r0)
	t.Logf("motion %v r0 %v", mo.qDelta, mo.r0)
	if st.qDelta[1] >= mo.qDelta[1] || st.qDelta[1] >= 0 {
		t.Errorf("ARF boost: static %d motion %d", st.qDelta[1], mo.qDelta[1])
	}
	if st.qDelta[4] != 0 {
		t.Errorf("leaf delta %d", st.qDelta[4])
	}
}

func benchFrames(n, w, h int) []*Picture {
	rng := rand.New(rand.NewSource(9))
	frames := make([]*Picture, n)
	for i := range frames {
		frames[i] = mkPic(synthFrame(w, h, 1, 1, i), w, h, rng, 4)
	}
	return frames
}

var benchOrder = []tplFrame{
	{disp: 0, layer: 0},
	{disp: 8, refs: []int{0}, layer: 1},
	{disp: 4, refs: []int{0, 8}, layer: 2},
	{disp: 2, refs: []int{0, 4}, layer: 3},
	{disp: 1, refs: []int{0, 2}, layer: 4},
	{disp: 3, refs: []int{2, 4}, layer: 4},
	{disp: 6, refs: []int{4, 8}, layer: 3},
	{disp: 5, refs: []int{4, 6}, layer: 4},
	{disp: 7, refs: []int{6, 8}, layer: 4},
}

func BenchmarkTemporalFilter(b *testing.B) {
	for _, speed := range []int{6, 8} {
		b.Run(fmt.Sprint("speed", speed), func(b *testing.B) { benchTF(b, speed) })
	}
}

func BenchmarkTPL(b *testing.B) {
	for _, speed := range []int{6, 8} {
		b.Run(fmt.Sprint("speed", speed), func(b *testing.B) { benchTPL(b, speed) })
	}
}

func benchTF(b *testing.B, speed int) {
	frames := benchFrames(7, 640, 360)
	for b.Loop() {
		temporalFilter(nil, frames, 6, 640, 360, 1, 1, 3, 8, 5, 128, speed)
	}
}

func benchTPL(b *testing.B, speed int) {
	frames := benchFrames(9, 640, 360)
	for b.Loop() {
		tplAnalysis(nil, frames, benchOrder, 640, 360, 8, 128, speed, 0)
	}
}

func TestTPLThreadsDeterministic(t *testing.T) {
	frames := benchFrames(9, 160, 96)
	for _, speed := range []int{2, 6, 8} {
		a := tplAnalysis(nil, frames, benchOrder, 160, 96, 8, 128, speed, 1)
		b := tplAnalysis(nil, frames, benchOrder, 160, 96, 8, 128, speed, 7)
		for i := range a.maps {
			if a.r0[i] != b.r0[i] || a.qDelta[i] != b.qDelta[i] {
				t.Fatalf("speed %d frame %d: r0 %v vs %v", speed, i, a.r0[i], b.r0[i])
			}
			for k := range a.maps[i].dep {
				if a.maps[i].dep[k] != b.maps[i].dep[k] {
					t.Fatalf("speed %d frame %d block %d differs", speed, i, k)
				}
			}
		}
	}
}
