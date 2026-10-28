package encoder

import (
	"slices"

	"github.com/taigrr/gav1n/internal/spec"
)

// Adaptive quantization modes (Config.AQMode).
const (
	AQNone       = iota
	AQVariance   // libaom aq-mode=1: segments by block variance
	AQComplexity // libaom aq-mode=2: boost low-complexity SBs of anchor frames
	AQCyclic     // libaom aq-mode=3: cyclic refresh (CBR)
	AQDeltaQ     // libaom deltaq-mode=1: TPL-driven per-SB delta q

	// test-only modes exercising the syntax
	aqTestSeg      = 90 // alt q / alt lf segments, temporal and inherited maps
	aqTestLossless = 91 // lossless segments mixed with lossy ones
	aqTestFeatures = 92 // ref frame / skip / globalmv features (preskip)
	aqTestDelta    = 93 // per-SB delta q and multi delta lf plus segments
)

// aqPlan is the AQ configuration decided at planning time.
type aqPlan struct {
	mode        int
	kind        rcFrameKind
	deltaLF     int // 0 off, 1 single, 2 multi
	qm          bool
	frame       int
	cyclicStart int
	cyclicCount int
	tpl         *tplMap
}

// aqEncState is encoder-level AQ state carried across frames.
type aqEncState struct {
	frames    int
	cyclicPos int
}

func (e *Encoder) planAQ(fp *frameParams, kind rcFrameKind) {
	p := aqPlan{mode: e.cfg.AQMode, kind: kind, deltaLF: e.cfg.DeltaLF, qm: e.cfg.QM, frame: e.aqs.frames}
	e.aqs.frames++
	if p.mode == AQCyclic {
		sb4 := 16
		if e.seq.use128 {
			sb4 = 32
		}
		n := ((fp.miCols + sb4 - 1) / sb4) * ((fp.miRows + sb4 - 1) / sb4)
		if kind == rcKey {
			e.aqs.cyclicPos = 0
		} else {
			p.cyclicCount = max((n*cyclicPercent+99)/100, 1)
			p.cyclicStart = e.aqs.cyclicPos
			e.aqs.cyclicPos = (e.aqs.cyclicPos + p.cyclicCount) % n
		}
	}
	p.tpl = e.tplMapCur
	fp.aqp = p
}

const cyclicPercent = 10

// qDeltaForRatio returns the qindex delta that scales the quantizer step by
// 1/ratio (bits are modelled as inversely proportional to the step).
func qDeltaForRatio(base int, ratio float64, bitDepth int) int {
	bd := (bitDepth - 8) >> 1
	target := float64(spec.Ac_Qlookup[bd][base]) / ratio
	best, bestD := base, 1e18
	for q := 1; q < 256; q++ {
		d := float64(spec.Ac_Qlookup[bd][q]) - target
		if d < 0 {
			d = -d
		}
		if d < bestD {
			best, bestD = q, d
		}
	}
	return best - base
}

// setupAQ decides segmentation, delta q / lf and quantizer matrices of the
// frame.
func (fe *frameEnc[P]) setupAQ(fp *frameParams) {
	fp.aq = nil
	p := &fp.aqp
	if fp.codedLossless || fp.baseQIdx == 0 || fp.superresDenom != 0 || fp.upW != 0 || fp.frameH != 0 || (p.mode == AQNone && !p.qm) {
		return
	}
	a := &aqFrame{miCols: fe.miCols, miRows: fe.miRows}
	a.sbShift = 4
	if fe.seq.use128 {
		a.sbShift = 5
	}
	a.sbCols = (fe.miCols + fe.sbSize4 - 1) / fe.sbSize4
	a.sbRows = (fe.miRows + fe.sbSize4 - 1) / fe.sbSize4
	inherit := false
	switch p.mode {
	case AQVariance:
		if p.kind == rcKey || p.kind == rcAltref || p.kind == rcGolden {
			fe.aqVariance(a)
		} else {
			inherit = true
		}
	case AQComplexity:
		if p.kind == rcKey || p.kind == rcAltref || p.kind == rcGolden {
			fe.aqComplexity(a)
		} else {
			inherit = true
		}
	case AQCyclic:
		fe.aqCyclic(a)
	case AQDeltaQ:
		if p.kind == rcKey || p.kind == rcAltref {
			fe.aqTPL(a)
		}
	case aqTestSeg, aqTestLossless, aqTestFeatures, aqTestDelta:
		fe.aqTest(a)
	}
	if p.qm {
		lvl := qmFirst + fp.baseQIdx*(qmLast+1-qmFirst)/256
		a.qm, a.qmY, a.qmU, a.qmV = true, lvl, lvl, lvl
	}
	if a.dqPresent && p.deltaLF > 0 && a.sbLF == nil {
		a.dlfPresent, a.dlfRes, a.dlfMulti = true, 1, p.deltaLF > 1
		a.sbLF = make([][4]int, len(a.sbQ))
		for i, q := range a.sbQ {
			d := ((q-fp.baseQIdx)/4 + 1) &^ 1
			d = min(max(d, -62), 62)
			a.sbLF[i] = [4]int{d, d, d, d}
		}
	}
	if fp.allowIntrabc {
		a.dlfPresent, a.sbLF = false, nil
	}
	fe.aqSegFinish(a, fp, inherit)
	if !a.segEnabled && !a.dqPresent && !a.qm {
		return
	}
	fp.aq = a
}

func (fe *frameEnc[P]) aqSegFinish(a *aqFrame, fp *frameParams, inherit bool) {
	var ref *aqRef
	if fp.primaryRef != spec.PRIMARY_REF_NONE {
		if r := fe.refs[fp.refFrameIdx[fp.primaryRef]]; r != nil {
			ref = r.aq
		}
	}
	if inherit {
		if ref == nil || !ref.enabled {
			return
		}
		a.segEnabled, a.feat, a.data = true, ref.feat, ref.data
	}
	if !a.segEnabled {
		return
	}
	if !slices.Contains(fp.activeRefs, spec.LAST_FRAME) && !fp.frameIsIntra {
		for i := range a.feat {
			a.feat[i][spec.SEG_LVL_REF_FRAME] = false
			a.feat[i][spec.SEG_LVL_SKIP] = false
			a.feat[i][spec.SEG_LVL_GLOBALMV] = false
		}
	}
	a.deriveSeg()
	for i, v := range a.want {
		if int(v) > a.lastActive {
			a.want[i] = 0
		}
	}
	a.updateMap, a.temporal, a.updateData = true, false, true
	if ref != nil && len(ref.segMap) != fe.miRows*fe.miCols {
		ref = nil
	}
	if ref != nil && ref.enabled && ref.segMap != nil {
		a.prev = ref.segMap
		a.updateData = ref.feat != a.feat || ref.data != a.data
		switch {
		case a.want == nil || slices.Equal(a.want, a.prev):
			a.updateMap = false
		default:
			same := 0
			for i := range a.want {
				same += b2i(a.want[i] == a.prev[i])
			}
			a.temporal = !fp.frameIsIntra && 2*same >= len(a.want)
		}
	} else if a.want == nil {
		a.segEnabled = false
		return
	} else if ref != nil && ref.enabled {
		a.updateData = ref.feat != a.feat || ref.data != a.data
	}
	if fp.primaryRef == spec.PRIMARY_REF_NONE {
		a.updateMap, a.temporal, a.updateData = true, false, true
		a.prev = nil
	}
	if !a.updateMap && a.want == nil {
		a.want = nil
	}
	a.predFlag = make([]uint8, fe.miRows*fe.miCols)
	for s := 0; s < spec.MAX_SEGMENTS; s++ {
		a.lossless[s] = a.qindex(fp.baseQIdx, s, 0, true) == 0 && fp.dqYDc == 0 && fp.dqUDc == 0 &&
			fp.dqUAc == 0 && fp.dqVDc == 0 && fp.dqVAc == 0
	}
	for s := 0; s <= a.lastActive; s++ {
		if a.feat[s][spec.SEG_LVL_REF_FRAME] || a.feat[s][spec.SEG_LVL_SKIP] || a.feat[s][spec.SEG_LVL_GLOBALMV] {
			fp.skipModePres = false
		}
	}
}
