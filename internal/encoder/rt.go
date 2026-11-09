package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// presetFor returns the speed preset of cfg: the good-quality preset of
// cfg.Speed, or the real-time (non-RD) preset of cfg.RTSpeed.
func presetFor(cfg *Config) *speedCfg {
	if cfg.RTSpeed > 0 {
		return rtPreset(cfg.RTSpeed)
	}
	return speedPreset(cfg.Speed)
}

// rtPreset is the real-time preset of speed 5..10 (aomenc --rt --cpu-used):
// the fastest good-quality tool set, low delay without look-ahead, filter
// levels from q, variance based partitioning and model-RD mode decision
// (nonrd.go).
func rtPreset(speed int) *speedCfg {
	s := speedPreset(10)
	s.nonrd = true
	s.rtSpeed = speed
	s.lfFromQ = true
	s.cdefFromQ = true
	s.noLR = true
	s.noTPL = true
	s.noTF = true
	s.noKeyTPL = true
	s.compound = false
	s.compTypes = false
	s.interIntra = false
	s.obmc = false
	s.localWarp = false
	s.gmSearch = 0
	s.interpSearch = false
	s.interp = spec.EIGHTTAP
	s.rdoq = speed <= 7
	s.txTypes = 0
	s.rect = false
	s.minBsize = spec.BLOCK_8X8
	s.subpelSteps = 2
	s.meRange = 8
	s.nRefs = 2
	s.interFullRD = 1
	s.fullRDSmall = 1
	if speed >= 8 {
		s.subpelSteps = 1
		s.nRefs = 1
	}
	if speed >= 7 {
		s.varPart = true
		s.vpRD = 1
	}
	if speed >= 9 {
		s.meRange = 4
		s.vpRD = 2
	}
	if speed >= 10 {
		s.minBsize = spec.BLOCK_16X16
	}
	s.lumaModes = []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.SMOOTH_PRED, spec.PAETH_PRED}
	s.uvModes = []int{spec.DC_PRED, spec.UV_CFL_PRED}
	applySpeedOverrides(s, testSpeedOverrides)
	if speedTweak != nil {
		speedTweak(s)
	}
	return s
}

// lfLevelFromQ is libaom's LPF_PICK_FROM_Q level model (picklpf.c).
func lfLevelFromQ(qIdx, bitDepth int, key bool) int {
	q := int(spec.Ac_Qlookup[(bitDepth-8)>>1][qIdx])
	round := func(v, n int) int { return (v + (1 << (n - 1))) >> n }
	var l int
	switch bitDepth {
	case 8:
		if key {
			l = round(q*17563-421574, 18)
		} else {
			l = round(q*12034+650707, 18)
		}
	case 10:
		l = round(q*20723+4060632, 20)
	default:
		l = round(q*20723+16242526, 22)
	}
	if bitDepth != 8 && key {
		l -= 4
	}
	return min(max(l, 0), 63)
}

// pickLoopFilterFromQ sets the deblocking levels from q and filters.
func (fe *frameEnc[P]) pickLoopFilterFromQ() {
	fp := fe.fp
	fp.lfLevel = [4]int{}
	if fe.lossless || fe.sp.noLoopFilter || fp.allowIntrabc {
		return
	}
	l := lfLevelFromQ(fe.qIdx, fe.bitDepth, fp.frameIsIntra)
	if l == 0 {
		return
	}
	fe.buildLfTx()
	fp.lfLevel = [4]int{l, l}
	if fe.numPlanes > 1 {
		fp.lfLevel[2], fp.lfLevel[3] = l, l
	}
	lv := fp.lfLevel
	parFor(fe.numPlanes, fe.filterWorkers(), func(p int) {
		rp := &fe.rec[p]
		fe.deblockPlane(rp.pix, rp.stride, p, &lv, 3)
	})
}

// cdefFromQ is libaom's av1_pick_cdef_from_qp strength model (one strength
// per frame, no per-block signalling).
func cdefFromQ(qIdx, bitDepth int, intra bool) (y, uv [2]int) {
	q := float64(int(spec.Ac_Qlookup[(bitDepth-8)>>1][qIdx]) >> (bitDepth - 8))
	f := func(a, b, c float64, hi int) int {
		return min(max(int(math.Round(float64(float32(q*q*a+q*b+c)))), 0), hi)
	}
	var y1, y2, u1, u2 int
	if !intra {
		y1 = f(-0.0000023593946, 0.0068615186, 0.02709886, 15)
		y2 = f(-0.00000057629734, 0.0013993345, 0.03831067, 3)
		u1 = f(-0.0000007095069, 0.0034628846, 0.00887099, 15)
		u2 = f(0.00000023874085, 0.00028223585, 0.05576307, 3)
	} else {
		y1 = f(0.0000033731974, 0.008070594, 0.0187634, 15)
		y2 = f(0.0000029167343, 0.0027798624, 0.0079405, 3)
		u1 = f(-0.0000130790995, 0.012892405, -0.00748388, 15)
		u2 = f(0.0000032651783, 0.00035520183, 0.00228092, 3)
	}
	sec := func(v int) int { return v + b2i(v == 3) }
	return [2]int{y1, sec(y2)}, [2]int{u1, sec(u2)}
}

// pickCdefFromQ sets one CDEF strength from q and applies it.
func (fe *frameEnc[P]) pickCdefFromQ(in *cdefInput[P]) {
	fp := fe.fp
	y, uv := cdefFromQ(fe.qIdx, fe.bitDepth, fp.frameIsIntra)
	ctx := newCdefCtx(in)
	res := cdefResult{damping: 3 + (fe.qIdx >> 6), idx: make([]int8, len(ctx.blocks)), ctx: ctx}
	res.y[0], res.uv[0] = y, uv
	for fb, bl := range ctx.blocks {
		res.idx[fb] = -1
		if len(bl) > 0 {
			res.idx[fb] = 0
		}
	}
	fp.cdefDamping = res.damping
	fp.cdefBits = 0
	fp.cdefY = res.y
	fp.cdefUV = res.uv
	fe.cfg.cdefBits = 0
	copy(fe.cdefIdx, res.idx)
	if y == [2]int{} && uv == [2]int{} {
		return
	}
	cdefApply(in, &res)
}
