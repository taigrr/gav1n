package encoder

import (
	"slices"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/spec"
)

// lrFrameOK reports whether the frame's other tools permit loop restoration
// in this implementation (intrabc forbids it; superres is not searched).
func (fe *frameEnc[P]) lrFrameOK() bool {
	return !fe.fp.allowIntrabc && (fe.fp.superresDenom == 0 || fe.fp.fullPic != nil)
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

// lrPlaneChoice is the best frame restoration of one plane at one size.
type lrPlaneChoice struct {
	lp *lrPlane
	j  int64
}

// lrSearchPlanes searches every (plane, unit size) pair in jobs in one
// parallel pass and returns the RD-best frame type and units of each.
func (fe *frameEnc[P]) lrSearchPlanes(jobs [][2]int) []lrPlaneChoice {
	var geoms []lrUnitGeom
	lps := make([]*lrPlane, len(jobs))
	base := make([]int, len(jobs))
	for k, jb := range jobs {
		p := jb[0]
		lp := fe.lrNewPlane(p, jb[1])
		lps[k] = lp
		base[k] = len(geoms)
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
	out := make([]lrPlaneChoice, len(jobs))
	for k, jb := range jobs {
		p, lp := jb[0], lps[k]
		ps := stats[base[k] : base[k]+lp.rows*lp.cols]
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
		if bestT != spec.RESTORE_NONE {
			copy(lp.units, bestUnits)
		}
		out[k] = lrPlaneChoice{lp, bestJ}
	}
	return out
}

// lrShiftCandidates returns the lr_unit_shift and lr_uv_shift values
// searched at the current speed.
func (fe *frameEnc[P]) lrShiftCandidates() (shifts, uvShifts []int) {
	def := 1
	if fe.seq.width*fe.seq.height > 352*288 {
		def = 2
	}
	switch speed := fe.sp.cdefSpeed; {
	case speed <= 2:
		shifts = []int{0, 1, 2}
	case speed <= 4:
		shifts = []int{1, 2}
	default:
		shifts = []int{def}
	}
	if fe.seq.use128 {
		shifts = slices.DeleteFunc(shifts, func(s int) bool { return s == 0 })
		if len(shifts) == 0 {
			shifts = []int{1}
		}
	}
	uvShifts = []int{0}
	if fe.subX != 0 && fe.subY != 0 && fe.numPlanes > 1 {
		uvShifts = []int{1}
		if fe.sp.cdefSpeed <= 2 {
			uvShifts = []int{0, 1}
		}
	}
	return
}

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
	fe.lrSetupFrame()
	shifts, uvShifts := fe.lrShiftCandidates()
	var jobs [][2]int
	idx := map[[2]int]int{}
	add := func(p, size int) {
		if _, ok := idx[[2]int{p, size}]; !ok {
			idx[[2]int{p, size}] = len(jobs)
			jobs = append(jobs, [2]int{p, size})
		}
	}
	for _, sh := range shifts {
		add(0, 64<<uint(sh))
		for _, uv := range uvShifts {
			for p := 1; p < fe.numPlanes; p++ {
				add(p, (64<<uint(sh))>>uint(uv))
			}
		}
	}
	res := fe.lrSearchPlanes(jobs)
	bestJ := int64(-1)
	var bestSh, bestUV int
	for _, sh := range shifts {
		for _, uv := range uvShifts {
			j := res[idx[[2]int{0, 64 << uint(sh)}]].j
			for p := 1; p < fe.numPlanes; p++ {
				j += res[idx[[2]int{p, (64 << uint(sh)) >> uint(uv)}]].j
			}
			if bestJ < 0 || j < bestJ {
				bestJ, bestSh, bestUV = j, sh, uv
			}
		}
	}
	uses, chroma := false, false
	for p := 0; p < fe.numPlanes; p++ {
		size := 64 << uint(bestSh)
		if p > 0 {
			size >>= uint(bestUV)
		}
		lp := res[idx[[2]int{p, size}]].lp
		st.planes[p] = *lp
		fp.lrType[p] = lrCodedType[lp.frameType]
		if lp.frameType != spec.RESTORE_NONE {
			uses = true
			chroma = chroma || p > 0
		}
	}
	if !uses {
		return
	}
	if !chroma && bestUV != 0 {
		// lr_uv_shift is not coded without chroma restoration.
		for p := 1; p < fe.numPlanes; p++ {
			st.planes[p] = *fe.lrNewPlane(p, 64<<uint(bestSh))
		}
		bestUV = 0
	}
	fp.lrUnitShift = bestSh
	fp.lrUVShift = bestUV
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
