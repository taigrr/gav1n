package lr

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// ---- Literal spec transcription (7.16, 7.17) ----

func round2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << (n - 1))) >> n
}

func clip3(lo, hi, x int) int { return min(max(x, lo), hi) }

type refFrame struct {
	cdef, cur            [][]int
	planeEndX, planeEndY int
	stripeStartY         int
	stripeEndY           int
	bitDepth             int
}

func (f *refFrame) clip1(v int) int { return clip3(0, (1<<f.bitDepth)-1, v) }

func (f *refFrame) getSourceSample(x, y int) int {
	x = min(f.planeEndX, x)
	x = max(0, x)
	y = min(f.planeEndY, y)
	y = max(0, y)
	if y < f.stripeStartY {
		y = max(f.stripeStartY-2, y)
		return f.cur[y][x]
	} else if y > f.stripeEndY {
		y = min(f.stripeEndY+2, y)
		return f.cur[y][x]
	}
	return f.cdef[y][x]
}

func refUpscale(frame []int, downW, upW, miW, bitDepth int) []int {
	out := make([]int, upW)
	stepX := ((downW << spec.SUPERRES_SCALE_BITS) + (upW / 2)) / upW
	err := (upW * stepX) - (downW << spec.SUPERRES_SCALE_BITS)
	initialSubpelX := (-((upW-downW)<<(spec.SUPERRES_SCALE_BITS-1))+upW/2)/upW +
		(1 << (spec.SUPERRES_EXTRA_BITS - 1)) - err/2
	initialSubpelX &= spec.SUPERRES_SCALE_MASK
	minX := 0
	maxX := miW*4 - 1
	for x := 0; x < upW; x++ {
		srcX := -(1 << spec.SUPERRES_SCALE_BITS) + initialSubpelX + x*stepX
		srcXPx := srcX >> spec.SUPERRES_SCALE_BITS
		srcXSubpel := (srcX & spec.SUPERRES_SCALE_MASK) >> spec.SUPERRES_EXTRA_BITS
		sum := 0
		for k := 0; k < spec.SUPERRES_FILTER_TAPS; k++ {
			sampleX := clip3(minX, maxX, srcXPx+(k-spec.SUPERRES_FILTER_OFFSET))
			px := frame[sampleX]
			sum += px * int(spec.Upscale_Filter[srcXSubpel][k])
		}
		out[x] = clip3(0, (1<<bitDepth)-1, round2(sum, spec.FILTER_BITS))
	}
	return out
}

func refWienerCoeff(coeff [3]int) (filter [7]int) {
	filter[3] = 128
	for i := 0; i < 3; i++ {
		c := coeff[i]
		filter[i] = c
		filter[6-i] = c
		filter[3] -= 2 * c
	}
	return
}

func (f *refFrame) wiener(out [][]int, x, y, w, h int, vc, hc [3]int) {
	interRound0, interRound1 := 3, 11
	if f.bitDepth == 12 {
		interRound0 += 2
		interRound1 -= 2
	}
	vfilter := refWienerCoeff(vc)
	hfilter := refWienerCoeff(hc)
	offset := 1 << (f.bitDepth + spec.FILTER_BITS - interRound0 - 1)
	limit := (1 << (f.bitDepth + 1 + spec.FILTER_BITS - interRound0)) - 1
	intermediate := make([][]int, h+6)
	for r := 0; r < h+6; r++ {
		intermediate[r] = make([]int, w)
		for c := 0; c < w; c++ {
			s := 0
			for t := 0; t < 7; t++ {
				s += hfilter[t] * f.getSourceSample(x+c+t-3, y+r-3)
			}
			v := round2(s, interRound0)
			intermediate[r][c] = clip3(-offset, limit-offset, v)
		}
	}
	for r := 0; r < h; r++ {
		for c := 0; c < w; c++ {
			s := 0
			for t := 0; t < 7; t++ {
				s += vfilter[t] * intermediate[r+t][c]
			}
			v := round2(s, interRound1)
			out[r][c] = f.clip1(v)
		}
	}
}

func (f *refFrame) boxFilter(x, y, w, h, set, pass int) [][]int {
	r := int(spec.Sgr_Params[set][pass*2+0])
	if r == 0 {
		return nil
	}
	eps := int(spec.Sgr_Params[set][pass*2+1])
	A := make([][]int, h+2)
	B := make([][]int, h+2)
	for i := range A {
		A[i] = make([]int, w+2)
		B[i] = make([]int, w+2)
	}
	BitDepth := f.bitDepth
	n := (2*r + 1) * (2*r + 1)
	n2e := n * n * eps
	s := ((1 << spec.SGRPROJ_MTABLE_BITS) + n2e/2) / n2e
	for i := -1; i < h+1; i++ {
		for j := -1; j < w+1; j++ {
			a := 0
			b := 0
			for dy := -r; dy <= r; dy++ {
				for dx := -r; dx <= r; dx++ {
					c := f.getSourceSample(x+j+dx, y+i+dy)
					a += c * c
					b += c
				}
			}
			a = round2(a, 2*(BitDepth-8))
			d := round2(b, BitDepth-8)
			p := max(0, a*n-d*d)
			z := round2(p*s, spec.SGRPROJ_MTABLE_BITS)
			var a2 int
			if z >= 255 {
				a2 = 256
			} else if z == 0 {
				a2 = 1
			} else {
				a2 = ((z << spec.SGRPROJ_SGR_BITS) + (z / 2)) / (z + 1)
			}
			oneOverN := ((1 << spec.SGRPROJ_RECIP_BITS) + (n / 2)) / n
			b2 := ((1 << spec.SGRPROJ_SGR_BITS) - a2) * b * oneOverN
			A[i+1][j+1] = a2
			B[i+1][j+1] = round2(b2, spec.SGRPROJ_RECIP_BITS)
		}
	}
	F := make([][]int, h)
	for i := 0; i < h; i++ {
		F[i] = make([]int, w)
		shift := 5
		if pass == 0 && (i&1) != 0 {
			shift = 4
		}
		for j := 0; j < w; j++ {
			a := 0
			b := 0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					var weight int
					if pass == 0 {
						if ((i + dy) & 1) != 0 {
							if dx == 0 {
								weight = 6
							} else {
								weight = 5
							}
						} else {
							weight = 0
						}
					} else {
						if dx == 0 || dy == 0 {
							weight = 4
						} else {
							weight = 3
						}
					}
					a += weight * A[i+dy+1][j+dx+1]
					b += weight * B[i+dy+1][j+dx+1]
				}
			}
			v := a*f.cdef[y+i][x+j] + b
			F[i][j] = round2(v, spec.SGRPROJ_SGR_BITS+shift-spec.SGRPROJ_RST_BITS)
		}
	}
	return F
}

func (f *refFrame) selfGuided(out [][]int, x, y, w, h, set int, xqd [2]int) {
	flt0 := f.boxFilter(x, y, w, h, set, 0)
	flt1 := f.boxFilter(x, y, w, h, set, 1)
	w0 := xqd[0]
	w1 := xqd[1]
	w2 := (1 << spec.SGRPROJ_PRJ_BITS) - w0 - w1
	r0 := spec.Sgr_Params[set][0]
	r1 := spec.Sgr_Params[set][2]
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			u := f.cdef[y+i][x+j] << spec.SGRPROJ_RST_BITS
			v := w1 * u
			if r0 != 0 {
				v += w0 * flt0[i][j]
			} else {
				v += w0 * u
			}
			if r1 != 0 {
				v += w2 * flt1[i][j]
			} else {
				v += w2 * u
			}
			s := round2(v, spec.SGRPROJ_RST_BITS+spec.SGRPROJ_PRJ_BITS)
			out[i][j] = f.clip1(s)
		}
	}
}

// ---- Tests ----

var bitDepths = []int{8, 10, 12}

func randExtreme(rng *rand.Rand, bd int) int {
	m := 1<<bd - 1
	switch rng.IntN(8) {
	case 0:
		return 0
	case 1:
		return m
	}
	return rng.IntN(m + 1)
}

func TestUpscale(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, bd := range bitDepths {
		for iter := 0; iter < 300; iter++ {
			downW := 1 + rng.IntN(300)
			denom := 9 + rng.IntN(8)
			upW := (downW*denom + 4) / 8
			if upW <= downW {
				upW = downW + 1
			}
			miW := (downW + 3) / 4
			if rng.IntN(2) == 0 {
				miW += rng.IntN(2)
			}
			src := make([]int, miW*4)
			s16 := make([]uint16, len(src))
			s8 := make([]uint8, len(src))
			for i := range src {
				src[i] = randExtreme(rng, bd)
				s16[i] = uint16(src[i])
				s8[i] = uint8(src[i])
			}
			want := refUpscale(src, downW, upW, miW, bd)
			var sp *Scratch
			if iter&1 == 0 {
				sp = &Scratch{}
			}
			stepX, init := UpscaleParams(downW, upW)
			d16 := make([]uint16, upW)
			UpscaleRow(d16, s16, miW*4-1, stepX, init, bd, sp)
			for i := range want {
				if int(d16[i]) != want[i] {
					t.Fatalf("bd=%d down=%d up=%d x=%d got %d want %d", bd, downW, upW, i, d16[i], want[i])
				}
			}
			if bd == 8 {
				d8 := make([]uint8, upW)
				UpscaleRow(d8, s8, miW*4-1, stepX, init, bd, sp)
				for i := range want {
					if int(d8[i]) != want[i] {
						t.Fatalf("8bit x=%d", i)
					}
				}
			}
		}
	}
}

type lrCase struct {
	f          *refFrame
	x, y, w, h int
	src        []uint16
	stride     int
}

func newCase(rng *rand.Rand, bd int) *lrCase {
	pw := 8 + rng.IntN(120)
	ph := 8 + rng.IntN(100)
	f := &refFrame{bitDepth: bd, planeEndX: pw - 1, planeEndY: ph - 1}
	f.cdef = make([][]int, ph)
	f.cur = make([][]int, ph)
	for y := range ph {
		f.cdef[y] = make([]int, pw)
		f.cur[y] = make([]int, pw)
		for x := range pw {
			if rng.IntN(4) == 0 {
				f.cdef[y][x] = randExtreme(rng, bd)
			} else {
				f.cdef[y][x] = clip3(0, 1<<bd-1, 1<<(bd-1)+rng.IntN(1<<(bd-3))-1<<(bd-4))
			}
			f.cur[y][x] = randExtreme(rng, bd)
		}
	}
	subY := rng.IntN(2)
	stripeH := 64 >> subY
	stripeNum := rng.IntN((ph+(8>>subY))/stripeH + 1)
	f.stripeStartY = (-8 + stripeNum*64) >> subY
	f.stripeEndY = f.stripeStartY + stripeH - 1
	y0 := max(f.stripeStartY, 0)
	y1 := min(f.stripeEndY, f.planeEndY)
	if y0 > y1 {
		f.stripeStartY, f.stripeEndY = -8>>subY, -8>>subY+stripeH-1
		y0, y1 = 0, min(f.stripeEndY, f.planeEndY)
	}
	c := &lrCase{f: f}
	c.y = y0 + rng.IntN(y1-y0+1)
	c.h = 1 + rng.IntN(y1-c.y+1)
	c.x = rng.IntN(pw)
	c.w = 1 + rng.IntN(pw-c.x)
	c.stride = c.w + 2*Pad + rng.IntN(5)
	c.src = make([]uint16, c.stride*(c.h+2*Pad))
	sf := &SourceFrame[uint16]{
		Cdef: flat(f.cdef), CdefStride: pw, Cur: flat(f.cur), CurStride: pw,
		PlaneEndX: f.planeEndX, PlaneEndY: f.planeEndY,
		StripeStartY: f.stripeStartY, StripeEndY: f.stripeEndY,
	}
	BuildSource(c.src, c.stride, sf, c.x, c.y, c.w, c.h)
	return c
}

func flat(a [][]int) []uint16 {
	var o []uint16
	for _, r := range a {
		for _, v := range r {
			o = append(o, uint16(v))
		}
	}
	return o
}

func to8(s []uint16) []uint8 {
	o := make([]uint8, len(s))
	for i, v := range s {
		o[i] = uint8(v)
	}
	return o
}

func check(t *testing.T, name string, c *lrCase, want [][]int, got16 []uint16, got8 []uint8) {
	t.Helper()
	for i := 0; i < c.h; i++ {
		for j := 0; j < c.w; j++ {
			if int(got16[i*c.w+j]) != want[i][j] {
				t.Fatalf("%s bd=%d blk=%d,%d %dx%d at %d,%d: got %d want %d", name, c.f.bitDepth, c.x, c.y, c.w, c.h, j, i, got16[i*c.w+j], want[i][j])
			}
			if got8 != nil && int(got8[i*c.w+j]) != want[i][j] {
				t.Fatalf("%s 8-bit mismatch", name)
			}
		}
	}
}

func mk(h, w int) [][]int {
	o := make([][]int, h)
	for i := range o {
		o[i] = make([]int, w)
	}
	return o
}

func randWienerCoeff(rng *rand.Rand, chroma bool) (c [3]int) {
	for i := range 3 {
		c[i] = int(spec.Wiener_Taps_Min[i]) + rng.IntN(int(spec.Wiener_Taps_Max[i])-int(spec.Wiener_Taps_Min[i])+1)
	}
	if chroma {
		c[0] = 0
	}
	return
}

func TestWiener(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	var s Scratch
	for _, bd := range bitDepths {
		for iter := 0; iter < 400; iter++ {
			c := newCase(rng, bd)
			vc := randWienerCoeff(rng, iter&1 == 1)
			hc := randWienerCoeff(rng, iter&1 == 1)
			want := mk(c.h, c.w)
			c.f.wiener(want, c.x, c.y, c.w, c.h, vc, hc)
			got := make([]uint16, c.w*c.h)
			Wiener(got, c.w, c.src, c.stride, c.w, c.h, vc, hc, bd, &s)
			var got8 []uint8
			if bd == 8 {
				got8 = make([]uint8, c.w*c.h)
				Wiener(got8, c.w, to8(c.src), c.stride, c.w, c.h, vc, hc, bd, &s)
			}
			check(t, "wiener", c, want, got, got8)
		}
	}
}

func TestSelfGuided(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	var s Scratch
	for _, bd := range bitDepths {
		for iter := 0; iter < 400; iter++ {
			c := newCase(rng, bd)
			set := rng.IntN(16)
			xqd := [2]int{
				int(spec.Sgrproj_Xqd_Min[0]) + rng.IntN(int(spec.Sgrproj_Xqd_Max[0])-int(spec.Sgrproj_Xqd_Min[0])+1),
				int(spec.Sgrproj_Xqd_Min[1]) + rng.IntN(int(spec.Sgrproj_Xqd_Max[1])-int(spec.Sgrproj_Xqd_Min[1])+1),
			}
			want := mk(c.h, c.w)
			c.f.selfGuided(want, c.x, c.y, c.w, c.h, set, xqd)
			got := make([]uint16, c.w*c.h)
			SelfGuided(got, c.w, c.src, c.stride, c.w, c.h, set, xqd, bd, &s)
			var got8 []uint8
			if bd == 8 {
				got8 = make([]uint8, c.w*c.h)
				SelfGuided(got8, c.w, to8(c.src), c.stride, c.w, c.h, set, xqd, bd, &s)
			}
			check(t, "sgr", c, want, got, got8)
		}
	}
}

func benchSrc(w, h int) []uint16 {
	rng := rand.New(rand.NewPCG(9, 9))
	src := make([]uint16, (w+6)*(h+6))
	for i := range src {
		src[i] = uint16(rng.IntN(1024))
	}
	return src
}

func BenchmarkWiener64x64(b *testing.B) {
	src := benchSrc(64, 64)
	dst := make([]uint16, 64*64)
	var s Scratch
	for b.Loop() {
		Wiener(dst, 64, src, 70, 64, 64, [3]int{3, -7, 15}, [3]int{3, -7, 15}, 10, &s)
	}
}

func BenchmarkSelfGuided64x64(b *testing.B) {
	src := benchSrc(64, 64)
	dst := make([]uint16, 64*64)
	var s Scratch
	for b.Loop() {
		SelfGuided(dst, 64, src, 70, 64, 64, 3, [2]int{-32, 31}, 10, &s)
	}
}

func BenchmarkUpscaleRow(b *testing.B) {
	src := make([]uint16, 1280)
	dst := make([]uint16, 1920)
	stepX, init := UpscaleParams(1280, 1920)
	var s Scratch
	for b.Loop() {
		UpscaleRow(dst, src, 1279, stepX, init, 10, &s)
	}
}
