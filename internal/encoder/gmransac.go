package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// Robust model fitting of global motion correspondences. Models are
// [tx, ty, m2, m3, m4, m5] with ref = (m2*x + m3*y + tx, m4*x + m5*y + ty).

const (
	gmInlierThresh = 1.25
	gmRansacIters  = 256
)

func gmMinPts(typ int) int {
	switch typ {
	case spec.TRANSLATION:
		return 1
	case spec.ROTZOOM:
		return 2
	}
	return 3
}

// gmFit is a least squares fit of typ over pts[idx] (all points if idx is nil).
func gmFit(typ int, pts []gmCorr, idx []int) ([6]float64, bool) {
	n := len(idx)
	if idx == nil {
		n = len(pts)
	}
	at := func(i int) *gmCorr {
		if idx == nil {
			return &pts[i]
		}
		return &pts[idx[i]]
	}
	var m [6]float64
	if n == 0 {
		return m, false
	}
	var cx, cy, crx, cry float64
	for i := range n {
		p := at(i)
		cx += p.x
		cy += p.y
		crx += p.rx
		cry += p.ry
	}
	fn := float64(n)
	cx, cy, crx, cry = cx/fn, cy/fn, crx/fn, cry/fn
	var suu, suv, svv, suu2, svu2, suv2, svv2 float64
	for i := range n {
		p := at(i)
		u, v := p.x-cx, p.y-cy
		u2, v2 := p.rx-crx, p.ry-cry
		suu += u * u
		suv += u * v
		svv += v * v
		suu2 += u * u2
		svu2 += v * u2
		suv2 += u * v2
		svv2 += v * v2
	}
	switch typ {
	case spec.TRANSLATION:
		m[2], m[5] = 1, 1
	case spec.ROTZOOM:
		s := suu + svv
		if s < 1e-6 {
			return m, false
		}
		a := (suu2 + svv2) / s
		c := (svu2 - suv2) / s
		m[2], m[3], m[4], m[5] = a, c, -c, a
	default:
		det := suu*svv - suv*suv
		if math.Abs(det) < 1e-6*(suu*svv+1) {
			return m, false
		}
		m[2] = (svv*suu2 - suv*svu2) / det
		m[3] = (suu*svu2 - suv*suu2) / det
		m[4] = (svv*suv2 - suv*svv2) / det
		m[5] = (suu*svv2 - suv*suv2) / det
	}
	m[0] = crx - (m[2]*cx + m[3]*cy)
	m[1] = cry - (m[4]*cx + m[5]*cy)
	return m, true
}

func gmErr2(m *[6]float64, p *gmCorr) float64 {
	dx := m[2]*p.x + m[3]*p.y + m[0] - p.rx
	dy := m[4]*p.x + m[5]*p.y + m[1] - p.ry
	return dx*dx + dy*dy
}

func gmScore(m *[6]float64, pts []gmCorr) (int, float64) {
	const t2 = gmInlierThresh * gmInlierThresh
	n, e := 0, 0.0
	for i := range pts {
		if d := gmErr2(m, &pts[i]); d < t2 {
			n++
			e += d
		}
	}
	return n, e
}

func gmSane(m *[6]float64) bool {
	return math.Abs(m[2]-1) < 0.5 && math.Abs(m[5]-1) < 0.5 && math.Abs(m[3]) < 0.5 && math.Abs(m[4]) < 0.5
}

// gmRansac fits typ robustly; it returns the model and the inlier flags.
func gmRansac(typ int, pts []gmCorr, seed uint64) ([6]float64, []bool, bool) {
	k := gmMinPts(typ)
	var best [6]float64
	if len(pts) < max(3*k, 6) {
		return best, nil, false
	}
	rng := seed*0x9E3779B97F4A7C15 + 1
	next := func(n int) int {
		rng ^= rng << 13
		rng ^= rng >> 7
		rng ^= rng << 17
		return int(rng % uint64(n))
	}
	bestN, bestE := 0, 0.0
	var idx [3]int
	for range gmRansacIters {
		for i := 0; i < k; i++ {
		again:
			idx[i] = next(len(pts))
			for j := 0; j < i; j++ {
				if idx[j] == idx[i] {
					goto again
				}
			}
		}
		m, ok := gmFit(typ, pts, idx[:k])
		if !ok || !gmSane(&m) {
			continue
		}
		if n, e := gmScore(&m, pts); n > bestN || (n == bestN && e < bestE) {
			best, bestN, bestE = m, n, e
		}
	}
	if bestN < max(k+3, len(pts)/10) {
		return best, nil, false
	}
	const t2 = gmInlierThresh * gmInlierThresh
	var sel []int
	for range 2 {
		sel = sel[:0]
		for i := range pts {
			if gmErr2(&best, &pts[i]) < t2 {
				sel = append(sel, i)
			}
		}
		m, ok := gmFit(typ, pts, sel)
		if !ok || !gmSane(&m) {
			break
		}
		best = m
	}
	inl := make([]bool, len(pts))
	cnt := 0
	for i := range pts {
		if gmErr2(&best, &pts[i]) < t2 {
			inl[i] = true
			cnt++
		}
	}
	if cnt < max(k+3, len(pts)/10) {
		return best, nil, false
	}
	return best, inl, true
}
