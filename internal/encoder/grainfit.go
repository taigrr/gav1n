package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/dsp/fg"
	"github.com/taigrr/gav1n/internal/spec"
)

const (
	grainLag     = 3
	grainNumPos  = 2 * grainLag * (grainLag + 1)
	grainMaxBlks = 64
)

// grainOffsets lists the AR neighbourhood in spec order.
var grainOffsets = func() (o [grainNumPos][2]int) {
	i := 0
	for dy := -grainLag; dy <= 0; dy++ {
		for dx := -grainLag; dx <= grainLag; dx++ {
			if dy == 0 && dx == 0 {
				return
			}
			o[i] = [2]int{dy, dx}
			i++
		}
	}
	return
}()

// gaussStd is the standard deviation of the spec Gaussian_Sequence.
var gaussStd = func() float64 {
	var s, ss float64
	for _, v := range spec.Gaussian_Sequence {
		s += float64(v)
		ss += float64(v) * float64(v)
	}
	n := float64(len(spec.Gaussian_Sequence))
	return math.Sqrt(ss/n - (s/n)*(s/n))
}()

// grainBlock is the analysed data of one flat block in one plane.
type grainBlock struct {
	res, lum []float64 // noise residual, co-located luma residual (chroma)
	key      []float64 // luma intensity (8-bit scale) per sample
	w, h     int
}

type strengthBins struct {
	sum, cnt []float64
}

func newBins(n int) strengthBins { return strengthBins{make([]float64, n), make([]float64, n)} }

func (b *strengthBins) add(key, e2 float64) {
	n := len(b.sum)
	i := min(max(int(key*float64(n)/256), 0), n-1)
	b.sum[i] += e2
	b.cnt[i]++
}

// fitAR solves for the AR coefficients of the blocks (plus the luma
// coefficient for chroma) and accumulates innovation strengths.
func fitAR(blks []grainBlock, chroma bool, bins *strengthBins) []float64 {
	n := grainNumPos
	if chroma {
		n++
	}
	a := make([]float64, n*n)
	b := make([]float64, n)
	f := make([]float64, n)
	feat := func(g *grainBlock, x, y int) {
		for k, o := range grainOffsets {
			f[k] = g.res[(y+o[0])*g.w+x+o[1]]
		}
		if chroma {
			f[grainNumPos] = g.lum[y*g.w+x]
		}
	}
	for bi := range blks {
		g := &blks[bi]
		for y := grainLag; y < g.h; y++ {
			for x := grainLag; x < g.w-grainLag; x++ {
				feat(g, x, y)
				t := g.res[y*g.w+x]
				for i := 0; i < n; i++ {
					for j := i; j < n; j++ {
						a[i*n+j] += f[i] * f[j]
					}
					b[i] += f[i] * t
				}
			}
		}
	}
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			a[i*n+j] = a[j*n+i]
		}
	}
	coef := solveLinear(a, b, n)
	for bi := range blks {
		g := &blks[bi]
		for y := grainLag; y < g.h; y++ {
			for x := grainLag; x < g.w-grainLag; x++ {
				feat(g, x, y)
				e := g.res[y*g.w+x]
				for k := 0; k < n; k++ {
					e -= coef[k] * f[k]
				}
				bins.add(g.key[y*g.w+x], e*e)
			}
		}
	}
	return coef
}

// binPoints converts strength bins (native units) to scaling points in
// the 8-bit domain (unscaled strengths) and returns the mean strength.
func binPoints(b *strengthBins, bd int, vals []uint8, str []float64) (int, float64) {
	div := float64(int(1) << uint(bd-8))
	n := 0
	var wsum, ssum float64
	for i := range b.sum {
		if b.cnt[i] < 128 {
			continue
		}
		s := math.Sqrt(b.sum[i]/b.cnt[i]) / div
		vals[n] = uint8(min((2*i+1)*256/(2*len(b.sum)), 255))
		str[n] = s
		n++
		wsum += b.cnt[i]
		ssum += s * b.cnt[i]
	}
	if wsum == 0 {
		return 0, 0
	}
	return n, ssum / wsum
}

// estimateGrain derives film grain parameters from the noise of the flat
// regions of planes (native sample values).
func estimateGrain(planes []noisePlane, subX, subY, bd int) *fg.Params {
	flat, floor := findFlatBlocks(&planes[0], bd, grainMaxBlks)
	div := float64(int(1) << uint(bd-8))
	if len(flat) == 0 || floor/(div*div) < 0.25 {
		return nil
	}
	bs := noiseBlk * noiseBlk
	luma := make([]grainBlock, len(flat))
	fit := make([]float64, bs)
	for i, fb := range flat {
		g := grainBlock{res: make([]float64, bs), key: make([]float64, bs), w: noiseBlk, h: noiseBlk}
		planeResidual(&planes[0], fb.x, fb.y, noiseBlk, noiseBlk, g.res, fit)
		for k := range fit {
			g.key[k] = fit[k] / div
		}
		luma[i] = g
	}
	p := &fg.Params{ArCoeffLag: grainLag, OverlapFlag: true}
	var str [3][14]float64
	var avg [3]float64
	yb := newBins(14)
	coefs := [3][]float64{fitAR(luma, false, &yb)}
	p.NumYPoints, avg[0] = binPoints(&yb, bd, p.PointYValue[:], str[0][:])
	if p.NumYPoints == 0 {
		return nil
	}
	if len(planes) == 3 {
		cw, ch := noiseBlk>>uint(subX), noiseBlk>>uint(subY)
		cfit := make([]float64, cw*ch)
		for c := 1; c < 3; c++ {
			blks := make([]grainBlock, len(flat))
			for i, fb := range flat {
				g := grainBlock{res: make([]float64, cw*ch), lum: make([]float64, cw*ch), key: make([]float64, cw*ch), w: cw, h: ch}
				planeResidual(&planes[c], fb.x>>uint(subX), fb.y>>uint(subY), cw, ch, g.res, cfit)
				l := &luma[i]
				for y := 0; y < ch; y++ {
					for x := 0; x < cw; x++ {
						var r, k float64
						for dy := 0; dy <= subY; dy++ {
							for dx := 0; dx <= subX; dx++ {
								o := ((y<<uint(subY))+dy)*noiseBlk + (x << uint(subX)) + dx
								r += l.res[o]
								k += l.key[o]
							}
						}
						cnt := float64((1 + subX) * (1 + subY))
						g.lum[y*cw+x] = r / cnt
						g.key[y*cw+x] = k / cnt
					}
				}
				blks[i] = g
			}
			cb := newBins(10)
			coefs[c] = fitAR(blks, true, &cb)
			vals := p.PointCbValue[:]
			if c == 2 {
				vals = p.PointCrValue[:]
			}
			np, a := binPoints(&cb, bd, vals, str[c][:])
			avg[c] = a
			if c == 1 {
				p.NumCbPoints = np
			} else {
				p.NumCrPoints = np
			}
		}
	}
	if subX == 1 && subY == 1 && (p.NumCbPoints == 0) != (p.NumCrPoints == 0) {
		p.NumCbPoints, p.NumCrPoints = 0, 0 // 4:2:0 requires grain on both or neither
	}
	// scaling functions
	maxS := 1e-4
	for c := 0; c < 3; c++ {
		for _, s := range str[c] {
			maxS = max(maxS, s)
		}
	}
	k := min(max(int(math.Floor(math.Log2(maxS)+1)), 2), 5)
	shift := 5 + (8 - k)
	p.GrainScalingMinus8 = shift - 8
	white := gaussStd / 16 // white grain std in 8-bit sample units
	scale := float64(int(1)<<uint(shift)) / white
	put := func(dst []uint8, s []float64, n int) {
		for i := 0; i < n; i++ {
			dst[i] = uint8(min(max(int(s[i]*scale+0.5), 0), 255))
		}
	}
	put(p.PointYScaling[:], str[0][:], p.NumYPoints)
	put(p.PointCbScaling[:], str[1][:], p.NumCbPoints)
	put(p.PointCrScaling[:], str[2][:], p.NumCrPoints)
	// AR coefficients
	maxC, minC := 1e-4, -1e-4
	var yCorr [2]float64
	for c := 0; c < 3; c++ {
		for i := 0; i < len(coefs[c]) && i < grainNumPos; i++ {
			maxC = max(maxC, coefs[c][i])
			minC = min(minC, coefs[c][i])
		}
		if c > 0 && coefs[c] != nil && avg[c] > 1e-6 {
			yCorr[c-1] = avg[0] * coefs[c][grainNumPos] / avg[c]
			maxC = max(maxC, yCorr[c-1])
			minC = min(minC, yCorr[c-1])
		}
	}
	arShift := min(max(7-int(max(1+math.Floor(math.Log2(maxC)), math.Ceil(math.Log2(-minC)))), 6), 9)
	p.ArCoeffShiftMinus6 = arShift - 6
	q := func(v float64) uint8 {
		return uint8(min(max(int(math.Round(v*float64(int(1)<<uint(arShift)))), -128), 127) + 128)
	}
	for i := 0; i < grainNumPos; i++ {
		p.ArCoeffsYPlus128[i] = q(coefs[0][i])
		p.ArCoeffsCbPlus128[i], p.ArCoeffsCrPlus128[i] = 128, 128
		if coefs[1] != nil {
			p.ArCoeffsCbPlus128[i] = q(coefs[1][i])
			p.ArCoeffsCrPlus128[i] = q(coefs[2][i])
		}
	}
	p.ArCoeffsCbPlus128[grainNumPos], p.ArCoeffsCrPlus128[grainNumPos] = q(yCorr[0]), q(yCorr[1])
	p.CbMult, p.CbLumaMult, p.CbOffset = 128, 192, 256
	p.CrMult, p.CrLumaMult, p.CrOffset = 128, 192, 256
	return p
}
