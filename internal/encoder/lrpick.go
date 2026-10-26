package encoder

import (
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/spec"
)

// lrFrameOK reports whether the frame's other tools permit loop restoration
// in this implementation (intrabc forbids it; superres is not searched).
func (fe *frameEnc[P]) lrFrameOK() bool {
	return !fe.fp.allowIntrabc && fe.fp.superresDenom == 0
}

// lrSymCosts are the unit-level flag rates from the default CDFs.
var lrSymCosts = func() (c struct {
	wiener, sgr [2]int
	sw          [3]int
}) {
	var cdf CDFContext
	cdf.InitNonCoeff()
	for v := range 2 {
		c.wiener[v] = symCost(cdf.UseWiener[:], v, 2)
		c.sgr[v] = symCost(cdf.UseSgrproj[:], v, 2)
	}
	for v := range 3 {
		c.sw[v] = symCost(cdf.RestorationType[:], v, 3)
	}
	return
}()

// lrFramesUsed counts frames coded with loop restoration (tests).
var lrFramesUsed atomic.Int64

// lrForceType, when not RESTORE_NONE, forces every plane to that frame
// restoration type with every unit restored (tests).
var lrForceType = spec.RESTORE_NONE

// lrCodedType maps FrameRestorationType to the coded lr_type.
var lrCodedType = [4]int{spec.RESTORE_NONE: 0, spec.RESTORE_SWITCHABLE: 1, spec.RESTORE_WIENER: 2, spec.RESTORE_SGRPROJ: 3}

// pickLR searches loop restoration on the CDEF output, records the frame
// and unit parameters and applies the filter to fe.rec.
func (fe *frameEnc[P]) pickLR() {
	fp := fe.fp
	fp.lrType = [3]int{}
	fp.lrUnitShift, fp.lrUVShift = 0, 0
	st := fe.lr
	if st == nil {
		return
	}
	st.active = false
	if !fe.lrAllowed() {
		return
	}
	shift := 1
	if fe.seq.width*fe.seq.height > 352*288 {
		shift = 2
	}
	uvShift := 0
	if fe.subX != 0 && fe.subY != 0 {
		uvShift = 1
	}
	var geoms []lrUnitGeom
	var base [3]int
	for p := 0; p < fe.numPlanes; p++ {
		size := 64 << uint(shift)
		if p > 0 {
			size >>= uint(uvShift)
		}
		fe.lrSetupPlane(p, size)
		lp := &st.planes[p]
		base[p] = len(geoms)
		for ur := range lp.rows {
			for uc := range lp.cols {
				x0, x1 := lp.unitX(uc)
				geoms = append(geoms, lrUnitGeom{p: p, x0: x0, w: x1 - x0, segs: lp.segs[ur]})
			}
		}
	}
	stats := make([]lrStats, len(geoms))
	lrParallel(fe.threads, len(geoms), func(ws *lrSearchWork[P], i int) {
		stats[i] = fe.lrSearchUnit(ws, &geoms[i])
	})
	uses := false
	for p := 0; p < fe.numPlanes; p++ {
		lp := &st.planes[p]
		ps := stats[base[p] : base[p]+lp.rows*lp.cols]
		var noneJ int64
		for i := range ps {
			noneJ += ps[i].sseNone << 13
		}
		bestT, bestJ := spec.RESTORE_NONE, noneJ
		var bestUnits []lrUnit
		for _, t := range [3]int{spec.RESTORE_WIENER, spec.RESTORE_SGRPROJ, spec.RESTORE_SWITCHABLE} {
			if lrForceType != spec.RESTORE_NONE && t != lrForceType {
				continue
			}
			units := make([]lrUnit, len(ps))
			j := fe.lrDecide(p, t, ps, units)
			if j < bestJ || lrForceType != spec.RESTORE_NONE {
				bestT, bestJ, bestUnits = t, j, units
			}
		}
		lp.frameType = bestT
		fp.lrType[p] = lrCodedType[bestT]
		if bestT != spec.RESTORE_NONE {
			copy(lp.units, bestUnits)
			uses = true
		}
	}
	if !uses {
		return
	}
	fp.lrUnitShift = shift
	fp.lrUVShift = uvShift
	st.active = true
	lrFramesUsed.Add(1)
	fe.lrApply()
}

// lrDecide picks the per-unit types for frame type t in raster order with
// reference-dependent coefficient rates and returns the total cost.
func (fe *frameEnc[P]) lrDecide(p, t int, ps []lrStats, units []lrUnit) int64 {
	var ref lrRefs
	ref.reset()
	lam := fe.lambda
	c := &lrSymCosts
	var total int64
	for i := range ps {
		s := &ps[i]
		var flagN, flagW, flagS int
		allowW, allowS := t != spec.RESTORE_SGRPROJ, t != spec.RESTORE_WIENER
		switch t {
		case spec.RESTORE_WIENER:
			flagN, flagW = c.wiener[0], c.wiener[1]
		case spec.RESTORE_SGRPROJ:
			flagN, flagS = c.sgr[0], c.sgr[1]
		default:
			flagN, flagW, flagS = c.sw[0], c.sw[1], c.sw[2]
		}
		u := lrUnit{typ: spec.RESTORE_NONE}
		best := s.sseNone<<13 + lam*int64(flagN)
		if lrForceType != spec.RESTORE_NONE && s.hasPix {
			best = 1 << 62
			if t == spec.RESTORE_SWITCHABLE {
				allowW, allowS = i%2 == 0, i%2 == 1
			}
		}
		if s.hasPix && allowW {
			j := s.sseWiener<<13 + lam*int64(flagW+wienerCoefBits(&ref.wiener[p], &s.wiener, p > 0))
			if j < best {
				best = j
				u = lrUnit{typ: spec.RESTORE_WIENER, wiener: s.wiener}
			}
		}
		if s.hasPix && allowS {
			j := s.sseSgr<<13 + lam*int64(flagS+sgrCoefBits(&ref.xqd[p], s.sgrSet, s.xqd))
			if j < best {
				best = j
				u = lrUnit{typ: spec.RESTORE_SGRPROJ, sgrSet: uint8(s.sgrSet), xqd: s.xqd}
			}
		}
		switch u.typ {
		case spec.RESTORE_WIENER:
			for pass := range 2 {
				for k := range 3 {
					ref.wiener[p][pass][k] = int(u.wiener[pass][k])
				}
			}
		case spec.RESTORE_SGRPROJ:
			ref.xqd[p] = [2]int{int(u.xqd[0]), int(u.xqd[1])}
		}
		units[i] = u
		total += best
	}
	return total + lam*int64(2*costOne)
}
