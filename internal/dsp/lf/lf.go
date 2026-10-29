package lf

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Limits derives limit, blimit and thresh from a filter level and
// loop_filter_sharpness (end of spec 7.14.4).
func Limits(lvl, sharpness int) (limit, blimit, thresh int) {
	shift := 0
	if sharpness > 4 {
		shift = 2
	} else if sharpness > 0 {
		shift = 1
	}
	limit = lvl >> shift
	if sharpness > 0 {
		limit = min(max(limit, 1), 9-sharpness)
	} else {
		limit = max(1, limit)
	}
	blimit = 2*(lvl+2) + limit
	thresh = lvl >> 4
	return
}

// FilterSize implements the filter size process (7.14.3). txSz and prevTxSz
// are TX_* sizes, pass is 0 for vertical edges and 1 for horizontal ones.
func FilterSize(txSz, prevTxSz, pass, plane int) int {
	var base int
	if pass == 0 {
		base = int(min(spec.Tx_Width[prevTxSz], spec.Tx_Width[txSz]))
	} else {
		base = int(min(spec.Tx_Height[prevTxSz], spec.Tx_Height[txSz]))
	}
	if plane == 0 {
		return min(16, base)
	}
	return min(8, base)
}

// FilterLen maps (filterSize, plane) to the spec's filterLen (7.14.6.2).
func FilterLen(filterSize, plane int) int {
	switch {
	case filterSize == 4:
		return 4
	case plane != 0:
		return 6
	case filterSize == 8:
		return 8
	}
	return 16
}

// Level implements the adaptive filter strength selection process (7.14.5).
// baseLevel is loop_filter_level[i], segActive/segData describe the
// SEG_LVL_ALT_LF_Y_V+i feature, refDelta is loop_filter_ref_deltas[ref] and
// modeDelta is loop_filter_mode_deltas[modeType] (ignored for intra).
func Level(baseLevel, deltaLF int, segActive bool, segData int, deltaEnabled bool, ref, refDelta, modeDelta int) int {
	lvl := clip3(0, spec.MAX_LOOP_FILTER, deltaLF+baseLevel)
	if segActive {
		lvl = clip3(0, spec.MAX_LOOP_FILTER, lvl+segData)
	}
	if deltaEnabled {
		nShift := lvl >> 5
		if ref == spec.INTRA_FRAME {
			lvl += refDelta << nShift
		} else {
			lvl += (refDelta << nShift) + (modeDelta << nShift)
		}
		lvl = clip3(0, spec.MAX_LOOP_FILTER, lvl)
	}
	return lvl
}

func clip3(lo, hi, v int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FilterEdge filters n samples along one edge (7.14.6) with level lvl
// (must be > 0 to have an effect). See the package doc for addressing.
func FilterEdge[P pixel.Pixel](buf []P, off, step, pitch, n, filterLen, lvl, sharpness, bitDepth int) {
	if lvl <= 0 || n <= 0 {
		return
	}
	limit, blimit, thresh := Limits(lvl, sharpness)
	FilterEdgeLimits(buf, off, step, pitch, n, filterLen, limit, blimit, thresh, bitDepth)
}

// FilterEdgeLimits is FilterEdge with explicit limit/blimit/thresh.
func FilterEdgeLimits[P pixel.Pixel](buf []P, off, step, pitch, n, filterLen, limit, blimit, thresh, bitDepth int) {
	sh := uint(bitDepth - 8)
	lim, blim, thr := limit<<sh, blimit<<sh, thresh<<sh
	if useSIMD && step == 1 {
		for n >= 8 {
			filterEdge8(buf, off, pitch, filterLen, lim, blim, thr, bitDepth)
			off += 8 * step
			n -= 8
		}
	}
	if useSIMD && pitch == 1 && step > 1 {
		// vertical edge: 8 rows per transposed SIMD block
		for n >= 8 {
			filterEdge8T(buf, off, step, filterLen, lim, blim, thr, bitDepth)
			off += 8 * step
			n -= 8
		}
	}
	for ; n > 0; n-- {
		filterSample(buf, off, pitch, filterLen, lim, blim, thr, bitDepth)
		off += step
	}
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// wideCoef[v][i][k]: weight of tap k (position k-7) in output i (position
// i-6) for v = 0 (filterLen 6), 1 (filterLen 8), 2 (filterLen 16). Built
// from the 7.14.6.4 loop.
var wideCoef = func() (c [3][12][14]int) {
	for v, cfg := range [3][2]int{{2, 1}, {3, 0}, {6, 1}} {
		n, n2 := cfg[0], cfg[1]
		for i := -n; i < n; i++ {
			for j := -n; j <= n; j++ {
				p := clip3(-(n + 1), n, i+j)
				tap := 1
				if iabs(j) <= n2 {
					tap = 2
				}
				c[v][i+6][p+7] += tap
			}
		}
	}
	return
}()

func filterSample[P pixel.Pixel](buf []P, o, pitch, fl, lim, blim, thr, bd int) {
	p0 := int(buf[o-pitch])
	p1 := int(buf[o-2*pitch])
	q0 := int(buf[o])
	q1 := int(buf[o+pitch])
	ap := iabs(p1 - p0)
	aq := iabs(q1 - q0)
	if ap > lim || aq > lim || iabs(p0-q0)*2+iabs(p1-q1)/2 > blim {
		return
	}
	hev := ap > thr || aq > thr
	if fl == 4 {
		narrow(buf, o, pitch, p1, p0, q0, q1, hev, bd)
		return
	}
	p2 := int(buf[o-3*pitch])
	q2 := int(buf[o+2*pitch])
	if iabs(p2-p1) > lim || iabs(q2-q1) > lim {
		return
	}
	one := 1 << uint(bd-8)
	flat := ap <= one && aq <= one && iabs(p2-p0) <= one && iabs(q2-q0) <= one
	if fl == 6 {
		if !flat {
			narrow(buf, o, pitch, p1, p0, q0, q1, hev, bd)
			return
		}
		buf[o-2*pitch] = P((3*p2 + 2*p1 + 2*p0 + q0 + 4) >> 3)
		buf[o-pitch] = P((p2 + 2*p1 + 2*p0 + 2*q0 + q1 + 4) >> 3)
		buf[o] = P((p1 + 2*p0 + 2*q0 + 2*q1 + q2 + 4) >> 3)
		buf[o+pitch] = P((p0 + 2*q0 + 2*q1 + 3*q2 + 4) >> 3)
		return
	}
	p3 := int(buf[o-4*pitch])
	q3 := int(buf[o+3*pitch])
	if iabs(p3-p2) > lim || iabs(q3-q2) > lim {
		return
	}
	flat = flat && iabs(p3-p0) <= one && iabs(q3-q0) <= one
	if !flat {
		narrow(buf, o, pitch, p1, p0, q0, q1, hev, bd)
		return
	}
	if fl == 16 {
		p4, p5, p6 := int(buf[o-5*pitch]), int(buf[o-6*pitch]), int(buf[o-7*pitch])
		q4, q5, q6 := int(buf[o+4*pitch]), int(buf[o+5*pitch]), int(buf[o+6*pitch])
		if iabs(p6-p0) <= one && iabs(q6-q0) <= one && iabs(p5-p0) <= one &&
			iabs(q5-q0) <= one && iabs(p4-p0) <= one && iabs(q4-q0) <= one {
			v := [14]int{p6, p5, p4, p3, p2, p1, p0, q0, q1, q2, q3, q4, q5, q6}
			t := 7*p6 + 2*p5 + 2*p4 + p3 + p2 + p1 + p0 + q0 + 8
			var f [12]int
			for i := -6; i < 6; i++ {
				f[i+6] = t >> 4
				if i < 5 {
					t += v[i+9] + v[min(i+14, 13)] - v[max(i+1, 0)] - v[i+6]
				}
			}
			for i := range 12 {
				buf[o+(i-6)*pitch] = P(f[i])
			}
			return
		}
	}
	buf[o-3*pitch] = P((3*p3 + 2*p2 + p1 + p0 + q0 + 4) >> 3)
	buf[o-2*pitch] = P((2*p3 + p2 + 2*p1 + p0 + q0 + q1 + 4) >> 3)
	buf[o-pitch] = P((p3 + p2 + p1 + 2*p0 + q0 + q1 + q2 + 4) >> 3)
	buf[o] = P((p2 + p1 + p0 + 2*q0 + q1 + q2 + q3 + 4) >> 3)
	buf[o+pitch] = P((p1 + p0 + q0 + 2*q1 + q2 + 2*q3 + 4) >> 3)
	buf[o+2*pitch] = P((p0 + q0 + q1 + 2*q2 + 3*q3 + 4) >> 3)
}

func narrow[P pixel.Pixel](buf []P, o, pitch, p1, p0, q0, q1 int, hev bool, bd int) {
	off := 0x80 << uint(bd-8)
	lo, hi := -(1 << uint(bd-1)), (1<<uint(bd-1))-1
	ps1, ps0, qs0, qs1 := p1-off, p0-off, q0-off, q1-off
	f := 0
	if hev {
		f = clip3(lo, hi, ps1-qs1)
	}
	f = clip3(lo, hi, f+3*(qs0-ps0))
	f1 := clip3(lo, hi, f+4) >> 3
	f2 := clip3(lo, hi, f+3) >> 3
	buf[o] = P(clip3(lo, hi, qs0-f1) + off)
	buf[o-pitch] = P(clip3(lo, hi, ps0+f2) + off)
	if !hev {
		f = (f1 + 1) >> 1
		buf[o+pitch] = P(clip3(lo, hi, qs1-f) + off)
		buf[o-2*pitch] = P(clip3(lo, hi, ps1+f) + off)
	}
}
