package encoder

import (
	"math"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Motion modes (OBMC, LOCALWARP) and warped prediction helpers.

// motionSym values: which motion mode symbol the block codes.
const (
	motionSymNone = iota
	motionSymObmc // use_obmc
	motionSymFull // motion_mode
)

// motionTools is per-worker scratch/state of the motion mode tools.
type motionTools[P pixel.Pixel] struct {
	gmWarp   [spec.TOTAL_REFS_PER_FRAME]bool // global motion of ref warps (valid shear)
	ws       warpSamples
	lwParams [6]int // LocalWarpParams of the block being predicted
	obmcPred [128 * 32]int32
	obmcPix  [128 * 32]P
	lwPix    [64 * 64]P
}

// motionModeUsed counts coded motion modes (tests/stats).
var motionModeUsed [3]atomic.Int64

// motionToolSpeed sets the global/warped motion and OBMC speed features.
func motionToolSpeed(s *speedCfg, speed int) {
	switch {
	case speed <= 1:
		s.gmSearch, s.gmRefine, s.gmMaxSegs = 3, 5, 0
	case speed <= 3:
		s.gmSearch, s.gmRefine, s.gmMaxSegs = 2, 3, 512
	case speed <= 5:
		s.gmSearch, s.gmRefine, s.gmMaxSegs = 1, 2, 256
	case speed <= 7:
		s.gmSearch, s.gmRefine, s.gmMaxSegs = 1, 0, 128
	}
	s.obmc = speed <= 6
	s.localWarp = speed <= 7
	s.warpRefine = speed <= 4
	s.motionPrunePct = 100
	if speed >= 5 {
		s.motionPrunePct = 90
	}
}

// motionFlags returns is_motion_mode_switchable and allow_warped_motion.
func motionFlags(speed int) (bool, bool) {
	sp := speedPreset(speed)
	return sp.obmc || sp.localWarp, sp.localWarp
}

func isGlobalMode(m int) bool { return m == spec.GLOBALMV || m == spec.GLOBAL_GLOBALMV }

// motionSymFor mirrors read_motion_mode's gating; it leaves the block's warp
// samples in fe.mt.ws.
func (fe *frameEnc[P]) motionSymFor(blk *blockInfo) int {
	fp := fe.fp
	if blk.skipMode || !fp.motionSwitch || min(blockWidth(blk.miSize), blockHeight(blk.miSize)) < 8 {
		return motionSymNone
	}
	if !fp.forceIntMv && isGlobalMode(blk.yMode) && fe.mvp.gmType(blk.refFrame[0]) > spec.TRANSLATION {
		return motionSymNone
	}
	if blk.refFrame[1] != spec.NONE || blk.cmp.ii || !fe.mvp.hasOverlappableCandidates(blk.miRow, blk.miCol, blk.miSize) {
		return motionSymNone
	}
	fe.mvp.findWarpSamples(blk.miRow, blk.miCol, blk.miSize, blk.refFrame[0], blk.mv[0], &fe.mt.ws)
	if fp.forceIntMv || fe.mt.ws.numSamples == 0 || !fp.allowWarped || fp.errorRes || fe.refScaled(blk.refFrame[0]) {
		return motionSymObmc
	}
	return motionSymFull
}

// writeMotionMode codes read_motion_mode.
func writeMotionMode(s *sink, c *CDFContext, blk *blockInfo) {
	if !s.counting && blk.motionSym != motionSymNone {
		motionModeUsed[blk.motionMode].Add(1)
	}
	switch blk.motionSym {
	case motionSymObmc:
		s.symbol(b2i(blk.motionMode == spec.OBMC), c.UseObmc[blk.miSize][:])
	case motionSymFull:
		s.symbol(blk.motionMode, c.MotionMode[blk.miSize][:])
	}
}

// localWarp runs warp estimation for blk from fe.mt.ws.
func (fe *frameEnc[P]) localWarp(blk *blockInfo) ([6]int, bool) {
	ws := &fe.mt.ws
	p, ok := mc.WarpEstimation(ws.cands[:ws.numSamples], int(blk.mv[0][0]), int(blk.mv[0][1]), blk.miRow, blk.miCol,
		int(spec.Num_4x4_Blocks_Wide[blk.miSize]), int(spec.Num_4x4_Blocks_High[blk.miSize]))
	if ok {
		_, ok = mc.SetupShear(&p)
	}
	return p, ok
}

// setupMotionMode prepares blk for motion mode motion. It returns false if
// the mode is not available (or the local warp is invalid).
func (fe *frameEnc[P]) setupMotionMode(g *blockGeom, blk *blockInfo, motion int) bool {
	blk.motionMode = spec.SIMPLE
	blk.motionSym = fe.motionSymFor(blk)
	switch motion {
	case spec.SIMPLE:
		return true
	case spec.OBMC:
		if blk.motionSym == motionSymNone {
			return false
		}
	case spec.LOCALWARP:
		if blk.motionSym != motionSymFull {
			return false
		}
		if fe.sp.warpRefine && blk.yMode == spec.NEWMV {
			fe.refineWarpMv(g, blk)
		}
		p, ok := fe.localWarp(blk)
		if !ok {
			return false
		}
		fe.mt.lwParams = p
	}
	blk.motionMode = motion
	return true
}

// warpFor returns the warp parameters used to predict cand from refFrame
// (nil for translational prediction), as in 7.11.3.1.
func (fe *frameEnc[P]) warpFor(cand *miInfo, refFrame, w, h int) *[6]int {
	if w < 8 || h < 8 {
		return nil
	}
	if cand.motionMode == spec.LOCALWARP {
		return &fe.mt.lwParams
	}
	if isGlobalMode(int(cand.yMode)) && fe.mt.gmWarp[refFrame] {
		return &fe.fp.gm.params[refFrame]
	}
	return nil
}

// refineWarpMv refines a NEWMV vector for local warp (libaom
// av1_refine_warped_mv): small steps evaluated on the warped luma.
func (fe *frameEnc[P]) refineWarpMv(g *blockGeom, blk *blockInfo) {
	bw, bh := blockWidth(blk.miSize), blockHeight(blk.miSize)
	if bw*bh > len(fe.mt.lwPix) {
		return
	}
	x, y := blk.miCol*4, blk.miRow*4
	_, ref, refStride, lastX, lastY := fe.refPlane(blk.refFrame[0], 0)
	rnd := mc.RoundingVars(fe.bitDepth, false)
	pred := predMvFor(blk.stack, blk.yMode, blk.refMvIdx, 0)
	cost := func(m mv) int64 {
		if !mvValid(m) {
			return math.MaxInt64
		}
		save := blk.mv[0]
		blk.mv[0] = m
		defer func() { blk.mv[0] = save }()
		if fe.motionSymFor(blk) != motionSymFull {
			return math.MaxInt64
		}
		p, ok := fe.localWarp(blk)
		if !ok {
			return math.MaxInt64
		}
		mc.BlockWarp(fe.interPreds[1][:], mc.MaxBlock, ref, refStride, lastX, lastY, &p, x, y, bw, bh, 0, 0, rnd)
		mc.Put(fe.mt.lwPix[:], bw, fe.interPreds[1][:], mc.MaxBlock, bw, bh, fe.bitDepth)
		return fe.rd(fe.mvRate(m, pred), fe.sseClip(0, x, y, bw, bh, fe.mt.lwPix[:], bw))
	}
	best := blk.mv[0]
	bestJ := cost(best)
	steps := []int32{4, 2}
	if fe.fp.highPrecMv {
		steps = append(steps, 1)
	}
	for _, s := range steps {
		for range 4 {
			moved := false
			c := best
			for _, d := range [4][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
				m := mv{c[0] + d[0]*s, c[1] + d[1]*s}
				if j := cost(m); j < bestJ {
					best, bestJ, moved = m, j, true
				}
			}
			if !moved {
				break
			}
		}
	}
	blk.mv[0] = best
	blk.motionSym = fe.motionSymFor(blk)
}
