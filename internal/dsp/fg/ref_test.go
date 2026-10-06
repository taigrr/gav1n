package fg

import (
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// ---- Literal spec transcription (7.18.3) ----

func r2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << (n - 1))) >> n
}

func c3(lo, hi, x int) int { return min(max(x, lo), hi) }

type ref struct {
	p                     *Params
	BitDepth              int
	mono                  bool
	subsamplingX          int
	subsamplingY          int
	RandomRegister        int
	GrainCenter, GrainMin int
	GrainMax              int
	LumaGrain             [73][82]int
	CbGrain, CrGrain      [73][82]int
	ScalingLut            [3][256]int
	OutY, OutU, OutV      [][]int
}

func (f *ref) getRandomNumber(bits int) int {
	r := f.RandomRegister
	bit := ((r >> 0) ^ (r >> 1) ^ (r >> 3) ^ (r >> 12)) & 1
	r = (r >> 1) | (bit << 15)
	result := (r >> (16 - bits)) & ((1 << bits) - 1)
	f.RandomRegister = r
	return result
}

func (f *ref) generateGrain() {
	p := f.p
	shift := 12 - f.BitDepth + p.GrainScaleShift
	for y := 0; y < 73; y++ {
		for x := 0; x < 82; x++ {
			g := 0
			if p.NumYPoints > 0 {
				g = int(spec.Gaussian_Sequence[f.getRandomNumber(11)])
			}
			f.LumaGrain[y][x] = r2(g, shift)
		}
	}
	shift = p.ArCoeffShiftMinus6 + 6
	for y := 3; y < 73; y++ {
		for x := 3; x < 82-3; x++ {
			s := 0
			pos := 0
			for deltaRow := -p.ArCoeffLag; deltaRow <= 0; deltaRow++ {
				for deltaCol := -p.ArCoeffLag; deltaCol <= p.ArCoeffLag; deltaCol++ {
					if deltaRow == 0 && deltaCol == 0 {
						break
					}
					c := int(p.ArCoeffsYPlus128[pos]) - 128
					s += f.LumaGrain[y+deltaRow][x+deltaCol] * c
					pos++
				}
			}
			f.LumaGrain[y][x] = c3(f.GrainMin, f.GrainMax, f.LumaGrain[y][x]+r2(s, shift))
		}
	}
	if f.mono {
		return
	}
	chromaW := 82
	if f.subsamplingX != 0 {
		chromaW = 44
	}
	chromaH := 73
	if f.subsamplingY != 0 {
		chromaH = 38
	}
	shift = 12 - f.BitDepth + p.GrainScaleShift
	f.RandomRegister = int(p.GrainSeed) ^ 0xb524
	for y := 0; y < chromaH; y++ {
		for x := 0; x < chromaW; x++ {
			g := 0
			if p.NumCbPoints > 0 || p.ChromaScalingFromLuma {
				g = int(spec.Gaussian_Sequence[f.getRandomNumber(11)])
			}
			f.CbGrain[y][x] = r2(g, shift)
		}
	}
	f.RandomRegister = int(p.GrainSeed) ^ 0x49d8
	for y := 0; y < chromaH; y++ {
		for x := 0; x < chromaW; x++ {
			g := 0
			if p.NumCrPoints > 0 || p.ChromaScalingFromLuma {
				g = int(spec.Gaussian_Sequence[f.getRandomNumber(11)])
			}
			f.CrGrain[y][x] = r2(g, shift)
		}
	}
	shift = p.ArCoeffShiftMinus6 + 6
	for y := 3; y < chromaH; y++ {
		for x := 3; x < chromaW-3; x++ {
			s0 := 0
			s1 := 0
			pos := 0
			for deltaRow := -p.ArCoeffLag; deltaRow <= 0; deltaRow++ {
				for deltaCol := -p.ArCoeffLag; deltaCol <= p.ArCoeffLag; deltaCol++ {
					c0 := int(p.ArCoeffsCbPlus128[pos]) - 128
					c1 := int(p.ArCoeffsCrPlus128[pos]) - 128
					if deltaRow == 0 && deltaCol == 0 {
						if p.NumYPoints > 0 {
							luma := 0
							lumaX := ((x - 3) << f.subsamplingX) + 3
							lumaY := ((y - 3) << f.subsamplingY) + 3
							for i := 0; i <= f.subsamplingY; i++ {
								for j := 0; j <= f.subsamplingX; j++ {
									luma += f.LumaGrain[lumaY+i][lumaX+j]
								}
							}
							luma = r2(luma, f.subsamplingX+f.subsamplingY)
							s0 += luma * c0
							s1 += luma * c1
						}
						break
					}
					s0 += f.CbGrain[y+deltaRow][x+deltaCol] * c0
					s1 += f.CrGrain[y+deltaRow][x+deltaCol] * c1
					pos++
				}
			}
			f.CbGrain[y][x] = c3(f.GrainMin, f.GrainMax, f.CbGrain[y][x]+r2(s0, shift))
			f.CrGrain[y][x] = c3(f.GrainMin, f.GrainMax, f.CrGrain[y][x]+r2(s1, shift))
		}
	}
}

func (f *ref) getX(plane, i int) int {
	p := f.p
	if plane == 0 || p.ChromaScalingFromLuma {
		return int(p.PointYValue[i])
	} else if plane == 1 {
		return int(p.PointCbValue[i])
	}
	return int(p.PointCrValue[i])
}

func (f *ref) getY(plane, i int) int {
	p := f.p
	if plane == 0 || p.ChromaScalingFromLuma {
		return int(p.PointYScaling[i])
	} else if plane == 1 {
		return int(p.PointCbScaling[i])
	}
	return int(p.PointCrScaling[i])
}

func (f *ref) initScaling(numPlanes int) {
	p := f.p
	for plane := 0; plane < numPlanes; plane++ {
		var numPoints int
		if plane == 0 || p.ChromaScalingFromLuma {
			numPoints = p.NumYPoints
		} else if plane == 1 {
			numPoints = p.NumCbPoints
		} else {
			numPoints = p.NumCrPoints
		}
		if numPoints == 0 {
			for x := 0; x < 256; x++ {
				f.ScalingLut[plane][x] = 0
			}
		} else {
			for x := 0; x < f.getX(plane, 0); x++ {
				f.ScalingLut[plane][x] = f.getY(plane, 0)
			}
			for i := 0; i < numPoints-1; i++ {
				deltaY := f.getY(plane, i+1) - f.getY(plane, i)
				deltaX := f.getX(plane, i+1) - f.getX(plane, i)
				delta := deltaY * ((65536 + (deltaX >> 1)) / deltaX)
				for x := 0; x < deltaX; x++ {
					v := f.getY(plane, i) + ((x*delta + 32768) >> 16)
					f.ScalingLut[plane][f.getX(plane, i)+x] = v
				}
			}
			for x := f.getX(plane, numPoints-1); x < 256; x++ {
				f.ScalingLut[plane][x] = f.getY(plane, numPoints-1)
			}
		}
	}
}

func (f *ref) scaleLut(plane, index int) int {
	shift := f.BitDepth - 8
	x := index >> shift
	rem := index - (x << shift)
	if f.BitDepth == 8 || x == 255 {
		return f.ScalingLut[plane][x]
	}
	start := f.ScalingLut[plane][x]
	end := f.ScalingLut[plane][x+1]
	return start + r2((end-start)*rem, shift)
}

func (f *ref) clip1(v int) int { return c3(0, (1<<f.BitDepth)-1, v) }

func (f *ref) addNoise(w, h, subX, subY int, mcIdentity bool) {
	p := f.p
	numPlanes := 3
	if f.mono {
		numPlanes = 1
	}
	BitDepth := f.BitDepth
	nStripes := ((h+1)/2+15)/16 + 1
	noiseStripe := make([][3][][]int, nStripes)
	for i := range noiseStripe {
		for pl := range 3 {
			noiseStripe[i][pl] = make([][]int, 34)
			for r := range 34 {
				noiseStripe[i][pl][r] = make([]int, w+64)
			}
		}
	}
	lumaNum := 0
	for y := 0; y < (h+1)/2; y += 16 {
		f.RandomRegister = int(p.GrainSeed)
		f.RandomRegister ^= ((lumaNum*37 + 178) & 255) << 8
		f.RandomRegister ^= ((lumaNum*173 + 105) & 255)
		for x := 0; x < (w+1)/2; x += 16 {
			rand := f.getRandomNumber(8)
			offsetX := rand >> 4
			offsetY := rand & 15
			for plane := 0; plane < numPlanes; plane++ {
				planeSubX, planeSubY := 0, 0
				if plane > 0 {
					planeSubX, planeSubY = subX, subY
				}
				planeOffsetX := 9 + offsetX*2
				if planeSubX != 0 {
					planeOffsetX = 6 + offsetX
				}
				planeOffsetY := 9 + offsetY*2
				if planeSubY != 0 {
					planeOffsetY = 6 + offsetY
				}
				for i := 0; i < 34>>planeSubY; i++ {
					for j := 0; j < 34>>planeSubX; j++ {
						var g int
						if plane == 0 {
							g = f.LumaGrain[planeOffsetY+i][planeOffsetX+j]
						} else if plane == 1 {
							g = f.CbGrain[planeOffsetY+i][planeOffsetX+j]
						} else {
							g = f.CrGrain[planeOffsetY+i][planeOffsetX+j]
						}
						if planeSubX == 0 {
							if j < 2 && p.OverlapFlag && x > 0 {
								old := noiseStripe[lumaNum][plane][i][x*2+j]
								if j == 0 {
									g = old*27 + g*17
								} else {
									g = old*17 + g*27
								}
								g = c3(f.GrainMin, f.GrainMax, r2(g, 5))
							}
							noiseStripe[lumaNum][plane][i][x*2+j] = g
						} else {
							if j == 0 && p.OverlapFlag && x > 0 {
								old := noiseStripe[lumaNum][plane][i][x+j]
								g = old*23 + g*22
								g = c3(f.GrainMin, f.GrainMax, r2(g, 5))
							}
							noiseStripe[lumaNum][plane][i][x+j] = g
						}
					}
				}
			}
		}
		lumaNum++
	}
	var noiseImage [3][][]int
	for plane := 0; plane < numPlanes; plane++ {
		planeSubX, planeSubY := 0, 0
		if plane > 0 {
			planeSubX, planeSubY = subX, subY
		}
		noiseImage[plane] = make([][]int, (h+planeSubY)>>planeSubY)
		for y := 0; y < ((h + planeSubY) >> planeSubY); y++ {
			noiseImage[plane][y] = make([]int, (w+planeSubX)>>planeSubX)
			lumaNum := y >> (5 - planeSubY)
			i := y - (lumaNum << (5 - planeSubY))
			for x := 0; x < ((w + planeSubX) >> planeSubX); x++ {
				g := noiseStripe[lumaNum][plane][i][x]
				if planeSubY == 0 {
					if i < 2 && lumaNum > 0 && p.OverlapFlag {
						old := noiseStripe[lumaNum-1][plane][i+32][x]
						if i == 0 {
							g = old*27 + g*17
						} else {
							g = old*17 + g*27
						}
						g = c3(f.GrainMin, f.GrainMax, r2(g, 5))
					}
				} else {
					if i < 1 && lumaNum > 0 && p.OverlapFlag {
						old := noiseStripe[lumaNum-1][plane][i+16][x]
						g = old*23 + g*22
						g = c3(f.GrainMin, f.GrainMax, r2(g, 5))
					}
				}
				noiseImage[plane][y][x] = g
			}
		}
	}
	var minValue, maxLuma, maxChroma int
	if p.ClipToRestrictedRange {
		minValue = 16 << (BitDepth - 8)
		maxLuma = 235 << (BitDepth - 8)
		if mcIdentity {
			maxChroma = maxLuma
		} else {
			maxChroma = 240 << (BitDepth - 8)
		}
	} else {
		minValue = 0
		maxLuma = (256 << (BitDepth - 8)) - 1
		maxChroma = maxLuma
	}
	ScalingShift := p.GrainScalingMinus8 + 8
	if !f.mono {
		for y := 0; y < ((h + subY) >> subY); y++ {
			for x := 0; x < ((w + subX) >> subX); x++ {
				lumaX := x << subX
				lumaY := y << subY
				lumaNextX := min(lumaX+1, w-1)
				var averageLuma int
				if subX != 0 {
					averageLuma = r2(f.OutY[lumaY][lumaX]+f.OutY[lumaY][lumaNextX], 1)
				} else {
					averageLuma = f.OutY[lumaY][lumaX]
				}
				if p.NumCbPoints > 0 || p.ChromaScalingFromLuma {
					orig := f.OutU[y][x]
					var merged int
					if p.ChromaScalingFromLuma {
						merged = averageLuma
					} else {
						combined := averageLuma*(p.CbLumaMult-128) + orig*(p.CbMult-128)
						merged = f.clip1((combined >> 6) + ((p.CbOffset - 256) << (BitDepth - 8)))
					}
					noise := noiseImage[1][y][x]
					noise = r2(f.scaleLut(1, merged)*noise, ScalingShift)
					f.OutU[y][x] = c3(minValue, maxChroma, orig+noise)
				}
				if p.NumCrPoints > 0 || p.ChromaScalingFromLuma {
					orig := f.OutV[y][x]
					var merged int
					if p.ChromaScalingFromLuma {
						merged = averageLuma
					} else {
						combined := averageLuma*(p.CrLumaMult-128) + orig*(p.CrMult-128)
						merged = f.clip1((combined >> 6) + ((p.CrOffset - 256) << (BitDepth - 8)))
					}
					noise := noiseImage[2][y][x]
					noise = r2(f.scaleLut(2, merged)*noise, ScalingShift)
					f.OutV[y][x] = c3(minValue, maxChroma, orig+noise)
				}
			}
		}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			orig := f.OutY[y][x]
			noise := noiseImage[0][y][x]
			noise = r2(f.scaleLut(0, orig)*noise, ScalingShift)
			if p.NumYPoints > 0 {
				f.OutY[y][x] = c3(minValue, maxLuma, orig+noise)
			}
		}
	}
}

func refApply(p *Params, y, u, v [][]int, w, h, subX, subY, bd int, mono, mcIdentity bool) {
	f := &ref{p: p, BitDepth: bd, mono: mono, subsamplingX: subX, subsamplingY: subY, OutY: y, OutU: u, OutV: v}
	f.RandomRegister = int(p.GrainSeed)
	f.GrainCenter = 128 << (bd - 8)
	f.GrainMin = -f.GrainCenter
	f.GrainMax = (256 << (bd - 8)) - 1 - f.GrainCenter
	f.generateGrain()
	np := 3
	if mono {
		np = 1
	}
	f.initScaling(np)
	f.addNoise(w, h, subX, subY, mcIdentity)
}

// ---- Tests ----

func randPoints(rng *rand.Rand, maxN int, xs, ys []uint8) int {
	n := rng.IntN(maxN + 1)
	if rng.IntN(3) == 0 {
		n = 1 + rng.IntN(maxN)
	}
	perm := rng.Perm(256)[:n]
	slices.Sort(perm)
	for i, x := range perm {
		xs[i] = uint8(x)
		ys[i] = uint8(rng.IntN(256))
	}
	return n
}

func randParams(rng *rand.Rand, mono bool, subX, subY int) *Params {
	p := &Params{GrainSeed: uint16(rng.Uint32())}
	p.NumYPoints = randPoints(rng, 14, p.PointYValue[:], p.PointYScaling[:])
	if !mono {
		p.ChromaScalingFromLuma = rng.IntN(4) == 0
		if !p.ChromaScalingFromLuma {
			p.NumCbPoints = randPoints(rng, 10, p.PointCbValue[:], p.PointCbScaling[:])
			p.NumCrPoints = randPoints(rng, 10, p.PointCrValue[:], p.PointCrScaling[:])
		}
	}
	p.GrainScalingMinus8 = rng.IntN(4)
	p.ArCoeffLag = rng.IntN(4)
	for i := range p.ArCoeffsYPlus128 {
		p.ArCoeffsYPlus128[i] = uint8(rng.IntN(256))
	}
	for i := range p.ArCoeffsCbPlus128 {
		p.ArCoeffsCbPlus128[i] = uint8(rng.IntN(256))
		p.ArCoeffsCrPlus128[i] = uint8(rng.IntN(256))
	}
	p.ArCoeffShiftMinus6 = rng.IntN(4)
	p.GrainScaleShift = rng.IntN(4)
	p.CbMult, p.CbLumaMult, p.CbOffset = rng.IntN(256), rng.IntN(256), rng.IntN(512)
	p.CrMult, p.CrLumaMult, p.CrOffset = rng.IntN(256), rng.IntN(256), rng.IntN(512)
	p.OverlapFlag = rng.IntN(2) == 0
	p.ClipToRestrictedRange = rng.IntN(2) == 0
	return p
}

func randPlane(rng *rand.Rand, w, h, bd int) [][]int {
	o := make([][]int, h)
	for y := range o {
		o[y] = make([]int, w)
		for x := range o[y] {
			o[y][x] = rng.IntN(1 << bd)
		}
	}
	return o
}

func pack[P uint8 | uint16](a [][]int, stride int) []P {
	if len(a) == 0 {
		return nil
	}
	o := make([]P, stride*len(a))
	for y, r := range a {
		for x, v := range r {
			o[y*stride+x] = P(v)
		}
	}
	return o
}

func clone(a [][]int) [][]int {
	o := make([][]int, len(a))
	for i := range a {
		o[i] = slices.Clone(a[i])
	}
	return o
}

func cmp[P uint8 | uint16](t *testing.T, name string, got []P, stride int, want [][]int) {
	t.Helper()
	for y, r := range want {
		for x, v := range r {
			if int(got[y*stride+x]) != v {
				t.Fatalf("%s at %d,%d: got %d want %d", name, x, y, got[y*stride+x], v)
			}
		}
	}
}

func runCase[P uint8 | uint16](t *testing.T, rng *rand.Rand, s *Scratch, bd int, inPlace bool) {
	subs := [][3]int{{0, 0, 1}, {1, 1, 0}, {1, 0, 0}, {0, 0, 0}}
	sc := subs[rng.IntN(len(subs))]
	subX, subY, mono := sc[0], sc[1], sc[2] == 1
	w := 1 + rng.IntN(200)
	h := 1 + rng.IntN(150)
	cw, ch := (w+subX)>>subX, (h+subY)>>subY
	p := randParams(rng, mono, subX, subY)
	mcID := rng.IntN(2) == 0
	Y := randPlane(rng, w, h, bd)
	var U, V [][]int
	if !mono {
		U = randPlane(rng, cw, ch, bd)
		V = randPlane(rng, cw, ch, bd)
	}
	ys, cs := w+rng.IntN(8), cw+rng.IntN(8)
	srcY, srcU, srcV := pack[P](Y, ys), pack[P](U, cs), pack[P](V, cs)
	dstY, dstU, dstV := srcY, srcU, srcV
	if !inPlace {
		dstY, dstU, dstV = make([]P, len(srcY)), make([]P, len(srcU)), make([]P, len(srcV))
	}
	wy, wu, wv := clone(Y), clone(U), clone(V)
	refApply(p, wy, wu, wv, w, h, subX, subY, bd, mono, mcID)
	Apply(p, dstY, ys, dstU, dstV, cs, srcY, ys, srcU, srcV, cs, w, h, subX, subY, bd, mono, mcID, s)
	cmp(t, "Y", dstY, ys, wy)
	if !mono {
		cmp(t, "U", dstU, cs, wu)
		cmp(t, "V", dstV, cs, wv)
	}
}

func TestApply(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	var s Scratch
	for iter := 0; iter < 300; iter++ {
		runCase[uint8](t, rng, &s, 8, iter&1 == 0)
		runCase[uint16](t, rng, &s, 10, iter&1 == 0)
		runCase[uint16](t, rng, &s, 12, iter&1 == 1)
	}
}

func BenchmarkApply1080p10(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 1))
	p := randParams(rng, false, 1, 1)
	p.NumYPoints, p.NumCbPoints, p.NumCrPoints = 2, 2, 2
	p.PointYValue[0], p.PointYValue[1] = 0, 255
	p.PointCbValue[0], p.PointCbValue[1] = 0, 255
	p.PointCrValue[0], p.PointCrValue[1] = 0, 255
	p.ChromaScalingFromLuma = false
	w, h := 1920, 1080
	y := make([]uint16, w*h)
	u := make([]uint16, w*h/4)
	v := make([]uint16, w*h/4)
	var s Scratch
	for b.Loop() {
		Apply(p, y, w, u, v, w/2, y, w, u, v, w/2, w, h, 1, 1, 10, false, false, &s)
	}
}

func TestApplyStripesSplit(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 12))
	for iter := 0; iter < 50; iter++ {
		w, h := 1+rng.IntN(300), 1+rng.IntN(300)
		subX, subY := 1, 1
		p := randParams(rng, false, subX, subY)
		cw, ch := (w+1)>>1, (h+1)>>1
		Y, U, V := pack[uint16](randPlane(rng, w, h, 10), w), pack[uint16](randPlane(rng, cw, ch, 10), cw), pack[uint16](randPlane(rng, cw, ch, 10), cw)
		wy, wu, wv := slices.Clone(Y), slices.Clone(U), slices.Clone(V)
		Apply(p, wy, w, wu, wv, cw, Y, w, U, V, cw, w, h, subX, subY, 10, false, false, nil)
		var s Synth
		s.Init(p, w, h, subX, subY, 10, false, false)
		n := s.NumStripes()
		var wg sync.WaitGroup
		for ln := 0; ln < n; {
			k := 1 + rng.IntN(3)
			wg.Add(1)
			go func(a, b int) {
				defer wg.Done()
				var sc StripeScratch
				ApplyStripes(&s, &sc, Y, w, U, V, cw, Y, w, U, V, cw, a, b)
			}(ln, ln+k)
			ln += k
		}
		wg.Wait()
		if !slices.Equal(Y, wy) || !slices.Equal(U, wu) || !slices.Equal(V, wv) {
			t.Fatalf("split mismatch %dx%d", w, h)
		}
	}
}
