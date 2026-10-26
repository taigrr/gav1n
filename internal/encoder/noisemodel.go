package encoder

import (
	"math"
	"sort"
)

// noisePlane is one plane of a picture converted for noise analysis.
type noisePlane struct {
	pix  []int32
	w, h int
}

func pictureToNoise(pic *Picture, p, w, h int, is8 bool) noisePlane {
	np := noisePlane{pix: make([]int32, w*h), w: w, h: h}
	st := pic.Stride[p]
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if is8 {
				np.pix[y*w+x] = int32(pic.Pix8[p][y*st+x])
			} else {
				np.pix[y*w+x] = int32(pic.Pix16[p][y*st+x])
			}
		}
	}
	return np
}

// planeResidual fits a quadratic surface to the bw x bh block at (x0, y0)
// and writes the fit residual to res and the fitted values to fit. It
// returns the residual variance.
func planeResidual(np *noisePlane, x0, y0, bw, bh int, res, fit []float64) float64 {
	const nb = 6
	cx, cy := float64(bw-1)/2, float64(bh-1)/2
	sx, sy := 2/float64(bw), 2/float64(bh)
	var a [nb * nb]float64
	var b [nb]float64
	var f [nb]float64
	basis := func(x, y int) {
		dx, dy := (float64(x)-cx)*sx, (float64(y)-cy)*sy
		f = [nb]float64{1, dx, dy, dx * dx, dx * dy, dy * dy}
	}
	for y := 0; y < bh; y++ {
		for x := 0; x < bw; x++ {
			v := float64(np.pix[(y0+y)*np.w+x0+x])
			basis(x, y)
			for i := 0; i < nb; i++ {
				for j := 0; j < nb; j++ {
					a[i*nb+j] += f[i] * f[j]
				}
				b[i] += f[i] * v
			}
		}
	}
	c := solveLinear(a[:], b[:], nb)
	var ss float64
	for y := 0; y < bh; y++ {
		for x := 0; x < bw; x++ {
			v := float64(np.pix[(y0+y)*np.w+x0+x])
			basis(x, y)
			var fv float64
			for i := 0; i < nb; i++ {
				fv += c[i] * f[i]
			}
			r := v - fv
			res[y*bw+x] = r
			fit[y*bw+x] = fv
			ss += r * r
		}
	}
	return ss / float64(bw*bh-nb)
}

const noiseBlk = 32

type flatBlock struct {
	x, y int
	v    float64
}

// findFlatBlocks returns the luma blocks dominated by noise, at most
// maxBlocks of them chosen evenly, plus the noise floor variance.
func findFlatBlocks(np *noisePlane, bd, maxBlocks int) ([]flatBlock, float64) {
	res := make([]float64, noiseBlk*noiseBlk)
	fit := make([]float64, noiseBlk*noiseBlk)
	margin := 4 << uint(bd-8)
	lo, hi := float64(margin), float64((1<<uint(bd))-1-margin)
	var all []flatBlock
	for y := 0; y+noiseBlk <= np.h; y += noiseBlk {
		for x := 0; x+noiseBlk <= np.w; x += noiseBlk {
			v := planeResidual(np, x, y, noiseBlk, noiseBlk, res, fit)
			mean := fit[noiseBlk*noiseBlk/2+noiseBlk/2]
			if mean < lo || mean > hi {
				continue
			}
			all = append(all, flatBlock{x, y, v})
		}
	}
	if len(all) == 0 {
		return nil, 0
	}
	sorted := append([]flatBlock(nil), all...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].v < sorted[j].v })
	floor := sorted[len(sorted)/10].v
	var flat []flatBlock
	for _, b := range all {
		if b.v <= 2.5*floor {
			flat = append(flat, b)
		}
	}
	if len(flat) > maxBlocks {
		step := float64(len(flat)) / float64(maxBlocks)
		sel := make([]flatBlock, 0, maxBlocks)
		for i := 0; i < maxBlocks; i++ {
			sel = append(sel, flat[int(float64(i)*step)])
		}
		flat = sel
	}
	return flat, floor
}

// solveLinear solves a x = b (n x n, row-major) in place by Gaussian
// elimination with partial pivoting and a small ridge term.
func solveLinear(a []float64, b []float64, n int) []float64 {
	for i := 0; i < n; i++ {
		a[i*n+i] += 1e-6 * (1 + a[i*n+i])
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(a[r*n+col]) > math.Abs(a[piv*n+col]) {
				piv = r
			}
		}
		if a[piv*n+col] == 0 {
			continue
		}
		if piv != col {
			for k := 0; k < n; k++ {
				a[col*n+k], a[piv*n+k] = a[piv*n+k], a[col*n+k]
			}
			b[col], b[piv] = b[piv], b[col]
		}
		for r := col + 1; r < n; r++ {
			f := a[r*n+col] / a[col*n+col]
			if f == 0 {
				continue
			}
			for k := col; k < n; k++ {
				a[r*n+k] -= f * a[col*n+k]
			}
			b[r] -= f * b[col]
		}
	}
	x := make([]float64, n)
	for r := n - 1; r >= 0; r-- {
		s := b[r]
		for k := r + 1; k < n; k++ {
			s -= a[r*n+k] * x[k]
		}
		if a[r*n+r] != 0 {
			x[r] = s / a[r*n+r]
		}
	}
	return x
}
