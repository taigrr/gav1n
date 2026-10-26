package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// lrStats is the search result for one restoration unit.
type lrStats struct {
	sseNone, sseWiener, sseSgr int64
	wiener                     [2][3]int8
	sgrSet                     int
	xqd                        [2]int8
	hasPix                     bool
}

type lrSearchWork[P pixel.Pixel] struct {
	s      lr.Scratch
	src    []P   // padded sources of all segments, concatenated
	off    []int // per-segment offsets into src
	out    []P
	fl     []float64
	f0, f1 []int32
}

// lrUnitGeom is the geometry of one unit: column range and segments.
type lrUnitGeom struct {
	p, x0, w int
	segs     []lrSeg
}

func (fe *frameEnc[P]) lrLoadUnit(ws *lrSearchWork[P], g *lrUnitGeom) {
	ws.off = ws.off[:0]
	n := 0
	ss := g.w + 2*lr.Pad
	for _, sg := range g.segs {
		ws.off = append(ws.off, n)
		n += ss * (sg.y1 - sg.y0 + 2*lr.Pad)
	}
	if cap(ws.src) < n {
		ws.src = make([]P, n)
	}
	ws.src = ws.src[:n]
	for i, sg := range g.segs {
		fe.lrSource(ws.src[ws.off[i]:], g.p, sg, g.x0, g.w)
	}
}

// lrSSE returns the SSE of block buf (stride w) against the source.
func (fe *frameEnc[P]) lrSSE(buf []P, bs int, p, x0, y0, w, h int) int64 {
	src, st := fe.lr.frame[p].src, fe.lr.frame[p].srcStride
	var e int64
	for y := range h {
		sr := src[(y0+y)*st+x0 : (y0+y)*st+x0+w]
		br := buf[y*bs : y*bs+w]
		for x, v := range sr {
			d := int64(br[x]) - int64(v)
			e += d * d
		}
	}
	return e
}

func (fe *frameEnc[P]) lrSearchUnit(ws *lrSearchWork[P], g *lrUnitGeom) lrStats {
	var st lrStats
	if g.w <= 0 || len(g.segs) == 0 {
		return st
	}
	st.hasPix = true
	fe.lrLoadUnit(ws, g)
	ss := g.w + 2*lr.Pad
	for i, sg := range g.segs {
		h := sg.y1 - sg.y0
		st.sseNone += fe.lrSSE(ws.src[ws.off[i]+lr.Pad*ss+lr.Pad:], ss, g.p, g.x0, sg.y0, g.w, h)
	}
	fe.lrSearchWiener(ws, g, &st)
	fe.lrSearchSgr(ws, g, &st)
	return st
}

// lrWienerEval returns the SSE of filtering the unit with coefficients c.
func (fe *frameEnc[P]) lrWienerEval(ws *lrSearchWork[P], g *lrUnitGeom, c *[2][3]int8) int64 {
	ss := g.w + 2*lr.Pad
	v := [3]int{int(c[0][0]), int(c[0][1]), int(c[0][2])}
	hc := [3]int{int(c[1][0]), int(c[1][1]), int(c[1][2])}
	var e int64
	for i, sg := range g.segs {
		h := sg.y1 - sg.y0
		if cap(ws.out) < g.w*h {
			ws.out = make([]P, g.w*h)
		}
		lr.Wiener(ws.out, g.w, ws.src[ws.off[i]:], ss, g.w, h, v, hc, fe.bitDepth, &ws.s)
		e += fe.lrSSE(ws.out, g.w, g.p, g.x0, sg.y0, g.w, h)
	}
	return e
}

// lrSolveSym solves the folded symmetric least-squares problem for one
// pass of the separable Wiener filter. When vertical, taps are applied
// along rows of the horizontally filtered image (fixed is the horizontal
// filter), else the roles are swapped. Returns the taps (index 3 implied).
func (fe *frameEnc[P]) lrSolveSym(ws *lrSearchWork[P], g *lrUnitGeom, fixed *[7]float64, vertical bool, first int) ([3]float64, bool) {
	var A [3][3]float64
	var b [3]float64
	ss := g.w + 2*lr.Pad
	src, sst := fe.lr.frame[g.p].src, fe.lr.frame[g.p].srcStride
	w := g.w
	for si, sg := range g.segs {
		h := sg.y1 - sg.y0
		x := ws.src[ws.off[si]:]
		// tmp: vertical -> (h+6) x w rows filtered horizontally;
		// horizontal -> h x (w+6) filtered vertically.
		tw, th := w, h+2*lr.Pad
		if !vertical {
			tw, th = w+2*lr.Pad, h
		}
		if cap(ws.fl) < tw*th {
			ws.fl = make([]float64, tw*th)
		}
		t := ws.fl[:tw*th]
		for r := range th {
			for c := range tw {
				var acc float64
				if vertical {
					o := r*ss + c
					acc = fixed[3]*float64(x[o+3]) +
						fixed[0]*float64(int(x[o])+int(x[o+6])) +
						fixed[1]*float64(int(x[o+1])+int(x[o+5])) +
						fixed[2]*float64(int(x[o+2])+int(x[o+4]))
				} else {
					o := r*ss + c
					acc = fixed[3]*float64(x[o+3*ss]) +
						fixed[0]*float64(int(x[o])+int(x[o+6*ss])) +
						fixed[1]*float64(int(x[o+ss])+int(x[o+5*ss])) +
						fixed[2]*float64(int(x[o+2*ss])+int(x[o+4*ss]))
				}
				t[r*tw+c] = acc
			}
		}
		step := 1
		if vertical {
			step = tw
		}
		for r := range h {
			sr := src[(sg.y0+r)*sst+g.x0:]
			for c := range w {
				o := r*tw + c
				z3 := t[o+3*step]
				tgt := float64(sr[c]) - z3
				var f [3]float64
				for k := first; k < 3; k++ {
					f[k] = t[o+k*step] + t[o+(6-k)*step] - 2*z3
				}
				for k := first; k < 3; k++ {
					b[k] += f[k] * tgt
					for l := first; l <= k; l++ {
						A[k][l] += f[k] * f[l]
					}
				}
			}
		}
	}
	for k := first; k < 3; k++ {
		for l := first; l < k; l++ {
			A[l][k] = A[k][l]
		}
	}
	return solveClamped(&A, &b, first)
}

// solveClamped solves the folded system, then pins taps whose quantized
// value falls outside the coded range to the range limit and re-solves the
// remaining taps (constrained least squares).
func solveClamped(A *[3][3]float64, b *[3]float64, first int) ([3]float64, bool) {
	var pinned [3]bool
	var pv, last [3]float64
	for range 3 {
		a2, b2 := *A, *b
		for k := first; k < 3; k++ {
			if !pinned[k] {
				continue
			}
			for l := first; l < 3; l++ {
				b2[l] -= a2[l][k] * pv[k]
				a2[l][k] = 0
				a2[k][l] = 0
			}
			a2[k][k] = 1
			b2[k] = pv[k]
		}
		x, ok := solveSmall(&a2, &b2, first)
		if !ok {
			return last, last != [3]float64{}
		}
		last = x
		changed := false
		for k := first; k < 3; k++ {
			if pinned[k] {
				continue
			}
			lo := float64(spec.Wiener_Taps_Min[k]) / 128
			hi := float64(spec.Wiener_Taps_Max[k]) / 128
			if v := math.Round(x[k] * 128); v < float64(spec.Wiener_Taps_Min[k]) || v > float64(spec.Wiener_Taps_Max[k]) {
				pinned[k], pv[k] = true, min(max(x[k], lo), hi)
				changed = true
			}
		}
		if !changed {
			return x, true
		}
	}
	return last, true
}

// solveSmall solves A x = b over indices [first, 3) by Gaussian
// elimination with partial pivoting and a small ridge.
func solveSmall(A *[3][3]float64, b *[3]float64, first int) ([3]float64, bool) {
	var x [3]float64
	tr := 0.0
	for k := first; k < 3; k++ {
		tr += A[k][k]
	}
	if tr <= 0 {
		return x, false
	}
	for k := first; k < 3; k++ {
		A[k][k] += tr * 1e-9
	}
	for k := first; k < 3; k++ {
		piv := k
		for r := k + 1; r < 3; r++ {
			if math.Abs(A[r][k]) > math.Abs(A[piv][k]) {
				piv = r
			}
		}
		if math.Abs(A[piv][k]) < 1e-12 {
			return x, false
		}
		A[k], A[piv] = A[piv], A[k]
		b[k], b[piv] = b[piv], b[k]
		for r := k + 1; r < 3; r++ {
			m := A[r][k] / A[k][k]
			for c := k; c < 3; c++ {
				A[r][c] -= m * A[k][c]
			}
			b[r] -= m * b[k]
		}
	}
	for k := 2; k >= first; k-- {
		s := b[k]
		for c := k + 1; c < 3; c++ {
			s -= A[k][c] * x[c]
		}
		x[k] = s / A[k][k]
	}
	return x, true
}

func symTaps(v [3]float64) (f [7]float64) {
	f[3] = 1
	for k := range 3 {
		f[k], f[6-k] = v[k], v[k]
		f[3] -= 2 * v[k]
	}
	return
}

func quantWiener(v [3]float64, first int) (c [3]int8) {
	for k := first; k < 3; k++ {
		q := int(math.Round(v[k] * 128))
		c[k] = int8(min(max(q, int(spec.Wiener_Taps_Min[k])), int(spec.Wiener_Taps_Max[k])))
	}
	return
}

func (fe *frameEnc[P]) lrSearchWiener(ws *lrSearchWork[P], g *lrUnitGeom, st *lrStats) {
	first := 0
	if g.p > 0 {
		first = 1
	}
	speed := fe.sp.cdefSpeed
	iters := 2
	if speed <= 3 {
		iters = 3
	}
	hf := symTaps([3]float64{})
	var vsol, hsol [3]float64
	for range iters {
		v, ok := fe.lrSolveSym(ws, g, &hf, true, first)
		if !ok {
			break
		}
		vsol = v
		vf := symTaps(vsol)
		h, ok := fe.lrSolveSym(ws, g, &vf, false, first)
		if !ok {
			break
		}
		hsol = h
		hf = symTaps(hsol)
	}
	c := [2][3]int8{quantWiener(vsol, first), quantWiener(hsol, first)}
	best := fe.lrWienerEval(ws, g, &c)
	if speed <= 2 {
		mid := [2][3]int{}
		for pass := range 2 {
			for j := range 3 {
				mid[pass][j] = int(spec.Wiener_Taps_Mid[j])
			}
		}
		cost := func(sse int64, c *[2][3]int8) int64 {
			return sse<<13 + fe.lambda*int64(wienerCoefBits(&mid, c, g.p > 0))
		}
		bestJ := cost(best, &c)
		for pass := range 2 {
			for j := first; j < 3; j++ {
				for _, d := range [2]int8{-1, 1} {
					t := c
					t[pass][j] += d
					if int(t[pass][j]) < int(spec.Wiener_Taps_Min[j]) || int(t[pass][j]) > int(spec.Wiener_Taps_Max[j]) {
						continue
					}
					e := fe.lrWienerEval(ws, g, &t)
					if jj := cost(e, &t); jj < bestJ {
						bestJ, best, c = jj, e, t
						break
					}
				}
			}
		}
	}
	st.sseWiener = best
	st.wiener = c
}
