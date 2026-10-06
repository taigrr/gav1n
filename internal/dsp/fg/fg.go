package fg

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

const (
	lumaW   = 82
	lumaH   = 73
	stripeH = 34
)

// Scratch holds per-frame working memory. The zero value is ready to use;
// reusing a Scratch across frames avoids allocation.
type Scratch struct {
	Synth
	StripeScratch
}

// Synth holds the per-frame grain templates, scaling tables and derived
// constants. After Init it is read-only and may be shared by concurrent
// ApplyStripes calls.
type Synth struct {
	grain [3][lumaW * lumaH]int32
	lut   [3][4096]int32 // scale_lut(plane, index) for every index

	p                       *Params
	w, h, subX, subY        int
	bitDepth                int
	numPlanes               int
	active                  [3]bool
	gmin, gmax              int32
	minV, maxLuma, maxChrom int32
	scalingShift            uint
	nbx, nstripes           int
	gws, sws                [3]int
	mults                   [3][3]int32
}

// StripeScratch is per-goroutine working memory for ApplyStripes.
type StripeScratch struct {
	stripe [3][2][]int32 // current/previous noise stripes
	offs   []uint8
	noise  []int32
	scale  []int32
	orig   []int32
	out    []int32
}

type rng struct{ r uint16 }

func (g *rng) next(bits uint) int {
	r := g.r
	bit := (r ^ r>>1 ^ r>>3 ^ r>>12) & 1
	r = r>>1 | bit<<15
	g.r = r
	return int(r>>(16-bits)) & (1<<bits - 1)
}

func round2(x int32, n uint) int32 {
	if n == 0 {
		return x
	}
	return (x + 1<<(n-1)) >> n
}

func clamp(v, lo, hi int32) int32 { return min(max(v, lo), hi) }

func growI(s []int32, n int) []int32 {
	if cap(s) < n {
		return make([]int32, n)
	}
	return s[:n]
}

func (s *Synth) generate(p *Params, bitDepth, subX, subY int, mono bool) {
	gc := int32(128) << uint(bitDepth-8)
	gmin, gmax := -gc, int32(256)<<uint(bitDepth-8)-1-gc
	shift := uint(12 - bitDepth + p.GrainScaleShift)
	arShift := uint(p.ArCoeffShiftMinus6 + 6)
	lag := p.ArCoeffLag

	luma := &s.grain[0]
	if p.NumYPoints > 0 {
		g := rng{p.GrainSeed}
		for i := range luma {
			luma[i] = round2(int32(spec.Gaussian_Sequence[g.next(11)]), shift)
		}
		var co [24]int32
		var off [24]int
		n := 0
		for dr := -lag; dr <= 0; dr++ {
			for dc := -lag; dc <= lag; dc++ {
				if dr == 0 && dc == 0 {
					break
				}
				co[n] = int32(p.ArCoeffsYPlus128[n]) - 128
				off[n] = dr*lumaW + dc
				n++
			}
		}
		for y := 3; y < lumaH; y++ {
			for x := 3; x < lumaW-3; x++ {
				i := y*lumaW + x
				var sum int32
				for k := 0; k < n; k++ {
					sum += luma[i+off[k]] * co[k]
				}
				luma[i] = clamp(luma[i]+round2(sum, arShift), gmin, gmax)
			}
		}
	}
	if mono {
		return
	}
	cw, ch := lumaW, lumaH
	if subX != 0 {
		cw = 44
	}
	if subY != 0 {
		ch = 38
	}
	var co [2][25]int32
	var off [25]int
	n := 0
	for dr := -lag; dr <= 0; dr++ {
		for dc := -lag; dc <= lag; dc++ {
			co[0][n] = int32(p.ArCoeffsCbPlus128[n]) - 128
			co[1][n] = int32(p.ArCoeffsCrPlus128[n]) - 128
			if dr == 0 && dc == 0 {
				break
			}
			off[n] = dr*cw + dc
			n++
		}
	}
	nums := [2]int{p.NumCbPoints, p.NumCrPoints}
	seeds := [2]uint16{0xb524, 0x49d8}
	for c := range 2 {
		gr := &s.grain[1+c]
		if nums[c] == 0 && !p.ChromaScalingFromLuma {
			continue
		}
		g := rng{p.GrainSeed ^ seeds[c]}
		for i := 0; i < cw*ch; i++ {
			gr[i] = round2(int32(spec.Gaussian_Sequence[g.next(11)]), shift)
		}
		cl := co[c][n]
		for y := 3; y < ch; y++ {
			for x := 3; x < cw-3; x++ {
				i := y*cw + x
				var sum int32
				for k := 0; k < n; k++ {
					sum += gr[i+off[k]] * co[c][k]
				}
				if p.NumYPoints > 0 {
					lx := (x-3)<<uint(subX) + 3
					ly := (y-3)<<uint(subY) + 3
					li := ly*lumaW + lx
					l := luma[li]
					if subX != 0 {
						l += luma[li+1]
					}
					if subY != 0 {
						l += luma[li+lumaW]
						if subX != 0 {
							l += luma[li+lumaW+1]
						}
					}
					sum += round2(l, uint(subX+subY)) * cl
				}
				gr[i] = clamp(gr[i]+round2(sum, arShift), gmin, gmax)
			}
		}
	}
}

func (s *Synth) initLUT(p *Params, plane, bitDepth int) {
	var xs, ys []uint8
	switch {
	case plane == 0 || p.ChromaScalingFromLuma:
		xs, ys = p.PointYValue[:p.NumYPoints], p.PointYScaling[:p.NumYPoints]
	case plane == 1:
		xs, ys = p.PointCbValue[:p.NumCbPoints], p.PointCbScaling[:p.NumCbPoints]
	default:
		xs, ys = p.PointCrValue[:p.NumCrPoints], p.PointCrScaling[:p.NumCrPoints]
	}
	var lut [256]int32
	if n := len(xs); n > 0 {
		for x := 0; x < int(xs[0]); x++ {
			lut[x] = int32(ys[0])
		}
		for i := 0; i < n-1; i++ {
			dy := int32(ys[i+1]) - int32(ys[i])
			dx := int32(xs[i+1]) - int32(xs[i])
			delta := dy * ((65536 + dx>>1) / dx)
			for x := int32(0); x < dx; x++ {
				lut[int32(xs[i])+x] = int32(ys[i]) + (x*delta+32768)>>16
			}
		}
		for x := int(xs[n-1]); x < 256; x++ {
			lut[x] = int32(ys[n-1])
		}
	}
	full := &s.lut[plane]
	if bitDepth == 8 {
		copy(full[:], lut[:])
		return
	}
	sh := uint(bitDepth - 8)
	for idx := 0; idx < 1<<uint(bitDepth); idx++ {
		x := idx >> sh
		if x == 255 {
			full[idx] = lut[255]
			continue
		}
		rem := int32(idx - x<<sh)
		start, end := lut[x], lut[x+1]
		full[idx] = start + round2((end-start)*rem, sh)
	}
}

// buildStripe constructs noiseStripe[lumaNum][plane] (spec 7.18.3.5) into
// dst (row stride sw) using the per-block offsets offs.
func buildStripe(dst []int32, sw int, grain []int32, gw int, offs []uint8, psx, psy int, overlap bool, gmin, gmax int32) {
	rows := stripeH >> uint(psy)
	cols := stripeH >> uint(psx)
	for b, r := range offs {
		ox, oy := int(r>>4), int(r&15)
		px := 9 + ox*2
		if psx != 0 {
			px = 6 + ox
		}
		py := 9 + oy*2
		if psy != 0 {
			py = 6 + oy
		}
		base := b * (32 >> uint(psx))
		for i := 0; i < rows; i++ {
			g := grain[(py+i)*gw+px : (py+i)*gw+px+cols]
			d := dst[i*sw+base : i*sw+base+cols]
			j0 := 0
			if overlap && b > 0 {
				if psx == 0 {
					d[0] = clamp(round2(d[0]*27+g[0]*17, 5), gmin, gmax)
					d[1] = clamp(round2(d[1]*17+g[1]*27, 5), gmin, gmax)
					j0 = 2
				} else {
					d[0] = clamp(round2(d[0]*23+g[0]*22, 5), gmin, gmax)
					j0 = 1
				}
			}
			copy(d[j0:], g[j0:])
		}
	}
}

// Apply adds film grain to a frame (spec 7.18.3). w and h are the luma
// dimensions. For monochrome streams (mono true) the chroma slices are
// ignored. dst planes may alias the corresponding src planes. s may be nil.
func Apply[P pixel.Pixel](p *Params,
	dstY []P, dstYStride int, dstU, dstV []P, dstUVStride int,
	srcY []P, srcYStride int, srcU, srcV []P, srcUVStride int,
	w, h, subX, subY, bitDepth int, mono, mcIdentity bool, s *Scratch) {
	if s == nil {
		s = new(Scratch)
	}
	s.Init(p, w, h, subX, subY, bitDepth, mono, mcIdentity)
	ApplyStripes(&s.Synth, &s.StripeScratch, dstY, dstYStride, dstU, dstV, dstUVStride,
		srcY, srcYStride, srcU, srcV, srcUVStride, 0, s.NumStripes())
}

// Init prepares s for a frame: generates grain templates (7.18.3.3) and
// scaling tables (7.18.3.4).
func (s *Synth) Init(p *Params, w, h, subX, subY, bitDepth int, mono, mcIdentity bool) {
	s.p, s.w, s.h, s.subX, s.subY, s.bitDepth = p, w, h, subX, subY, bitDepth
	s.numPlanes = 3
	if mono {
		s.numPlanes = 1
	}
	s.generate(p, bitDepth, subX, subY, mono)
	for pl := range s.numPlanes {
		s.initLUT(p, pl, bitDepth)
	}
	gc := int32(128) << uint(bitDepth-8)
	s.gmin, s.gmax = -gc, int32(256)<<uint(bitDepth-8)-1-gc
	bd := uint(bitDepth - 8)
	s.minV, s.maxLuma = 0, int32(256)<<bd-1
	s.maxChrom = s.maxLuma
	if p.ClipToRestrictedRange {
		s.minV, s.maxLuma = 16<<bd, 235<<bd
		s.maxChrom = s.maxLuma
		if !mcIdentity {
			s.maxChrom = 240 << bd
		}
	}
	s.scalingShift = uint(p.GrainScalingMinus8 + 8)
	s.nbx = ((w+1)/2 + 15) / 16
	s.nstripes = ((h+1)/2 + 15) / 16
	s.gws = [3]int{lumaW, lumaW, lumaW}
	if subX != 0 {
		s.gws[1], s.gws[2] = 44, 44
	}
	s.active = [3]bool{p.NumYPoints > 0, false, false}
	if !mono {
		s.active[1] = p.NumCbPoints > 0 || p.ChromaScalingFromLuma
		s.active[2] = p.NumCrPoints > 0 || p.ChromaScalingFromLuma
	}
	for pl := range s.numPlanes {
		psx := 0
		if pl > 0 {
			psx = subX
		}
		s.sws[pl] = s.nbx*(32>>uint(psx)) + 2
	}
	s.mults = [3][3]int32{{}, {int32(p.CbLumaMult - 128), int32(p.CbMult - 128), int32(p.CbOffset-256) << bd},
		{int32(p.CrLumaMult - 128), int32(p.CrMult - 128), int32(p.CrOffset-256) << bd}}
}

// NumStripes returns the number of 32-luma-row noise stripes.
func (s *Synth) NumStripes() int { return s.nstripes }

func (s *Synth) makeStripe(sc *StripeScratch, ln int) {
	g := rng{s.p.GrainSeed}
	g.r ^= uint16(((ln*37 + 178) & 255) << 8)
	g.r ^= uint16((ln*173 + 105) & 255)
	offs := sc.offs[:s.nbx]
	for b := range offs {
		offs[b] = uint8(g.next(8))
	}
	for pl := range s.numPlanes {
		if !s.active[pl] {
			continue
		}
		psx, psy := 0, 0
		if pl > 0 {
			psx, psy = s.subX, s.subY
		}
		st := &sc.stripe[pl]
		st[0], st[1] = st[1], st[0]
		buildStripe(st[0], s.sws[pl], s.grain[pl][:], s.gws[pl], offs, psx, psy, s.p.OverlapFlag, s.gmin, s.gmax)
	}
}

// ApplyStripes applies grain to the output rows of noise stripes
// [ln0, ln1) (luma rows [32*ln0, 32*ln1) and the co-located chroma rows).
// Disjoint stripe ranges may run concurrently with separate StripeScratch,
// including in place (dst aliasing src).
func ApplyStripes[P pixel.Pixel](s *Synth, sc *StripeScratch,
	dstY []P, dstYStride int, dstU, dstV []P, dstUVStride int,
	srcY []P, srcYStride int, srcU, srcV []P, srcUVStride int, ln0, ln1 int) {
	p := s.p
	w, h, subX, subY := s.w, s.h, s.subX, s.subY
	numPlanes := s.numPlanes
	pmax := int32(1)<<uint(s.bitDepth) - 1
	cw := (w + subX) >> uint(subX)
	chh := (h + subY) >> uint(subY)
	for pl := range numPlanes {
		if s.active[pl] {
			for k := range 2 {
				sc.stripe[pl][k] = growI(sc.stripe[pl][k], s.sws[pl]*stripeH)
			}
		}
	}
	if cap(sc.offs) < s.nbx {
		sc.offs = make([]uint8, s.nbx)
	}
	rowN := max(w, 1)
	sc.noise = growI(sc.noise, rowN)
	sc.scale = growI(sc.scale, rowN)
	sc.orig = growI(sc.orig, rowN)
	sc.out = growI(sc.out, rowN)

	dsts := [3][]P{dstY, dstU, dstV}
	srcs := [3][]P{srcY, srcU, srcV}
	dstStr := [3]int{dstYStride, dstUVStride, dstUVStride}
	srcStr := [3]int{srcYStride, srcUVStride, srcUVStride}
	ln1 = min(ln1, s.nstripes)
	if ln0 > 0 && ln0 < ln1 && p.OverlapFlag {
		s.makeStripe(sc, ln0-1)
	}
	for ln := ln0; ln < ln1; ln++ {
		s.makeStripe(sc, ln)
		// Chroma first: it reads unmodified luma of this stripe.
		for pl := numPlanes - 1; pl >= 0; pl-- {
			psy := 0
			pw, ph := w, h
			if pl > 0 {
				psy = subY
				pw, ph = cw, chh
			}
			sh := uint(5 - psy)
			y0 := ln << sh
			y1 := min(y0+1<<sh, ph)
			for y := y0; y < y1; y++ {
				d := dsts[pl][y*dstStr[pl] : y*dstStr[pl]+pw]
				sr := srcs[pl][y*srcStr[pl] : y*srcStr[pl]+pw]
				if !s.active[pl] {
					if &d[0] != &sr[0] {
						copy(d, sr)
					}
					continue
				}
				i := y - y0
				sw := s.sws[pl]
				cur := sc.stripe[pl][0][i*sw : i*sw+pw]
				noise := sc.noise[:pw]
				switch {
				case p.OverlapFlag && ln > 0 && psy == 0 && i < 2:
					prev := sc.stripe[pl][1][(i+32)*sw : (i+32)*sw+pw]
					a, c := int32(27), int32(17)
					if i == 1 {
						a, c = 17, 27
					}
					blendRow(noise, prev, cur, a, c, s.gmin, s.gmax)
				case p.OverlapFlag && ln > 0 && psy != 0 && i == 0:
					prev := sc.stripe[pl][1][16*sw : 16*sw+pw]
					blendRow(noise, prev, cur, 23, 22, s.gmin, s.gmax)
				default:
					noise = cur
				}
				orig := sc.orig[:pw]
				scale := sc.scale[:pw]
				lut := &s.lut[pl]
				for x, v := range sr {
					orig[x] = int32(v)
				}
				var lo, hi int32
				if pl == 0 {
					lo, hi = s.minV, s.maxLuma
					for x, v := range orig {
						scale[x] = lut[v&4095]
					}
				} else {
					lo, hi = s.minV, s.maxChrom
					ly := y << uint(subY)
					lrow := srcs[0][ly*srcYStride : ly*srcYStride+w]
					m := s.mults[pl]
					switch {
					case subX != 0 && p.ChromaScalingFromLuma:
						for x := range scale {
							lx := x << 1
							avg := (int32(lrow[lx]) + int32(lrow[min(lx+1, w-1)]) + 1) >> 1
							scale[x] = lut[avg&4095]
						}
					case subX == 0 && p.ChromaScalingFromLuma:
						for x := range scale {
							scale[x] = lut[int32(lrow[x])&4095]
						}
					default:
						avg := sc.out[:pw]
						if subX != 0 {
							for x := range avg {
								lx := x << 1
								avg[x] = (int32(lrow[lx]) + int32(lrow[min(lx+1, w-1)]) + 1) >> 1
							}
						} else {
							for x := range avg {
								avg[x] = int32(lrow[x])
							}
						}
						chromaMerge(scale, avg, orig, m[0], m[1], m[2], pmax)
						for x, v := range scale {
							scale[x] = lut[v&4095]
						}
					}
				}
				out := sc.out[:pw]
				addNoise(out, orig, scale, noise, s.scalingShift, lo, hi)
				storeRow(d, out)
			}
		}
	}
}

func storeRow[P pixel.Pixel](d []P, v []int32) {
	v = v[:len(d)]
	for x, c := range v {
		d[x] = P(c)
	}
}

func blendRowScalar(dst, prev, cur []int32, a, c, lo, hi int32) {
	for x := range dst {
		dst[x] = clamp((prev[x]*a+cur[x]*c+16)>>5, lo, hi)
	}
}

func addNoiseScalar(out, orig, scale, noise []int32, sh uint, lo, hi int32) {
	rnd := int32(1) << (sh - 1)
	for x := range out {
		out[x] = clamp(orig[x]+(scale[x]*noise[x]+rnd)>>sh, lo, hi)
	}
}

func chromaMergeScalar(merged, avg, orig []int32, m0, m1, m2, pmax int32) {
	avg = avg[:len(merged)]
	orig = orig[:len(merged)]
	for x := range merged {
		merged[x] = clamp((avg[x]*m0+orig[x]*m1)>>6+m2, 0, pmax)
	}
}
