package encoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// aqFrame is the per-frame segmentation, delta q / delta lf and quantizer
// matrix state (nil on frames that use none of them).
type aqFrame struct {
	segEnabled bool
	updateMap  bool
	temporal   bool
	updateData bool
	feat       [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool
	data       [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int
	preSkip    bool
	lastActive int
	lossless   [spec.MAX_SEGMENTS]bool

	dqPresent  bool
	dqRes      int
	dlfPresent bool
	dlfRes     int
	dlfMulti   bool

	qm             bool
	qmY, qmU, qmV  int
	want           []uint8 // desired segment per mi (nil: inherit the previous map)
	prev           []uint8 // previous segment ids (nil: zeros / unavailable)
	predFlag       []uint8 // seg_id_predicted per mi (temporal update contexts)
	miCols, miRows int
	sbShift        uint
	sbCols, sbRows int
	sbQ            []int    // per-SB target qindex (delta q)
	sbLF           [][4]int // per-SB target delta lf
	effLF          [][4]int // per-SB delta lf seen by the decoder
}

// aqRef is the segmentation state saved with a reference frame.
type aqRef struct {
	enabled bool
	feat    [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool
	data    [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int
	segMap  []uint8
}

// segScratch is per-worker search state for segmentation.
type segScratch[P interface{ ~uint8 | ~uint16 }] struct {
	snap  snapshot[P]
	force int
}

// aqWriter is the per-writer delta q / delta lf state.
type aqWriter struct {
	init       bool
	readDeltas bool
	curQ       int
	curLF      [4]int
}

func (a *aqFrame) active(seg, f int) bool { return a != nil && a.segEnabled && a.feat[seg][f] }

func (a *aqFrame) deriveSeg() {
	a.preSkip, a.lastActive = false, 0
	for i := 0; i < spec.MAX_SEGMENTS; i++ {
		for j := 0; j < spec.SEG_LVL_MAX; j++ {
			if !a.feat[i][j] {
				a.data[i][j] = 0
				continue
			}
			a.lastActive = i
			if j >= spec.SEG_LVL_REF_FRAME {
				a.preSkip = true
			}
		}
	}
}

// qindex implements get_qindex(ignoreDeltaQ, segmentId).
func (a *aqFrame) qindex(base, seg, cur int, ignoreDelta bool) int {
	if a.active(seg, spec.SEG_LVL_ALT_Q) {
		q := base + a.data[seg][spec.SEG_LVL_ALT_Q]
		if !ignoreDelta && a.dqPresent {
			q = cur + a.data[seg][spec.SEG_LVL_ALT_Q]
		}
		return min(max(q, 0), 255)
	}
	if !ignoreDelta && a.dqPresent {
		return cur
	}
	return base
}

func (a *aqFrame) sbIdx(r, c int) int { return (r>>a.sbShift)*a.sbCols + (c >> a.sbShift) }

// writeQMSegDelta writes using_qmatrix .. delta_lf_params of the frame header.
func (f *frameParams) writeQMSegDelta(w *bitio.Writer, s *seqParams) {
	a := f.aq
	if a == nil {
		w.Bit(0) // using_qmatrix
		w.Bit(0) // segmentation_enabled
		if f.baseQIdx > 0 {
			w.Bit(0) // delta_q_present
		}
		return
	}
	w.Bool(a.qm)
	if a.qm {
		w.F(a.qmY, 4)
		w.F(a.qmU, 4)
		if s.separateUVDQ {
			w.F(a.qmV, 4)
		}
	}
	w.Bool(a.segEnabled)
	if a.segEnabled {
		if f.primaryRef != spec.PRIMARY_REF_NONE {
			w.Bool(a.updateMap)
			if a.updateMap {
				w.Bool(a.temporal)
			}
			w.Bool(a.updateData)
		}
		if a.updateData {
			for i := 0; i < spec.MAX_SEGMENTS; i++ {
				for j := 0; j < spec.SEG_LVL_MAX; j++ {
					w.Bool(a.feat[i][j])
					if !a.feat[i][j] {
						continue
					}
					nb := int(spec.Segmentation_Feature_Bits[j])
					if spec.Segmentation_Feature_Signed[j] == 1 {
						w.SU(a.data[i][j], 1+nb)
					} else {
						w.F(a.data[i][j], nb)
					}
				}
			}
		}
	}
	if f.baseQIdx > 0 {
		w.Bool(a.dqPresent)
		if a.dqPresent {
			w.F(a.dqRes, 2)
		}
	}
	if a.dqPresent && !f.allowIntrabc {
		w.Bool(a.dlfPresent)
		if a.dlfPresent {
			w.F(a.dlfRes, 2)
			w.Bool(a.dlfMulti)
		}
	}
}

// applyQuant sets the block quantizer state for segment seg at SB qindex
// cur and returns the block lambda.
func (fe *frameEnc[P]) applyQuant(seg, cur int) int64 {
	a, fp := fe.fp.aq, fe.fp
	q := a.qindex(fp.baseQIdx, seg, cur, false)
	bdIdx := (fe.bitDepth - 8) >> 1
	dq := [3][2]int{{fp.dqYDc, 0}, {fp.dqUDc, fp.dqUAc}, {fp.dqVDc, fp.dqVAc}}
	for p := 0; p < 3; p++ {
		fe.dcQ[p] = int(spec.Dc_Qlookup[bdIdx][min(max(q+dq[p][0], 0), 255)])
		fe.acQ[p] = int(spec.Ac_Qlookup[bdIdx][min(max(q+dq[p][1], 0), 255)])
	}
	fe.qIdx = a.qindex(fp.baseQIdx, seg, cur, true)
	fe.lossless = a.lossless[seg]
	fe.cfg.lossless = fe.lossless
	fe.curSeg = seg
	fe.noResid = a.active(seg, spec.SEG_LVL_SKIP)
	l := lambdaFor(q, fe.bitDepth)
	if fp.lambdaPct > 0 {
		l = max(l*int64(fp.lambdaPct)/100, 1)
	}
	return l
}

func (fe *frameEnc[P]) sbTarget(r, c int) int {
	a := fe.fp.aq
	if !a.dqPresent {
		return fe.fp.baseQIdx
	}
	return a.sbQ[a.sbIdx(r, c)]
}

// setBlockQuant selects the segment and quantizer of the block at (r, c).
func (fe *frameEnc[P]) setBlockQuant(r, c, bsize int) int64 {
	seg := fe.blockSeg(r, c, bsize)
	if sc := fe.segScr; sc != nil && sc.force >= 0 {
		seg = sc.force
	}
	return fe.applyQuant(seg, fe.sbTarget(r, c))
}

// resetBlockQuant restores the frame-level quantizer state.
func (fe *frameEnc[P]) resetBlockQuant() {
	fp := fe.fp
	fe.qIdx = fp.baseQIdx
	bdIdx := (fe.bitDepth - 8) >> 1
	dq := [3][2]int{{fp.dqYDc, 0}, {fp.dqUDc, fp.dqUAc}, {fp.dqVDc, fp.dqVAc}}
	for p := 0; p < 3; p++ {
		fe.dcQ[p] = int(spec.Dc_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][0], 0), 255)])
		fe.acQ[p] = int(spec.Ac_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][1], 0), 255)])
	}
	fe.lossless = fp.codedLossless
	fe.cfg.lossless = fp.codedLossless
	fe.lambda = fe.frameLambda
	fe.noResid = false
	fe.curSeg = 0
	fe.curQM = nil
}

// finishAQSearch resolves the delta lf values the decoder will see and
// restores frame-level state after the search.
func (fe *frameEnc[P]) finishAQSearch() {
	if a := fe.fp.aq; a != nil {
		fe.resolveDeltas()
		fe.resetBlockQuant()
	}
}

func (fe *frameEnc[P]) resolveDeltas() {
	a, fp := fe.fp.aq, fe.fp
	if !a.dqPresent {
		return
	}
	a.effLF = make([][4]int, a.sbCols*a.sbRows)
	for tr := 0; tr < fp.tileRows; tr++ {
		for tc := 0; tc < fp.tileCols; tc++ {
			var cur [4]int
			for r := fp.miRowStarts[tr]; r < fp.miRowStarts[tr+1]; r += fe.sbSize4 {
				for c := fp.miColStarts[tc]; c < fp.miColStarts[tc+1]; c += fe.sbSize4 {
					mi := fe.grid.at(r, c)
					i := a.sbIdx(r, c)
					if !(int(mi.miSize) == fe.sbSize && mi.skip) && a.dlfPresent {
						cur = a.sbLF[i]
					}
					a.effLF[i] = cur
				}
			}
		}
	}
}

// aqLfParams returns delta lf and the segment alt lf feature for loop
// filter level i at (row, col).
func (fe *frameEnc[P]) aqLfParams(mi *miInfo, row, col, i int) (int, bool, int) {
	a := fe.fp.aq
	if a == nil {
		return 0, false, 0
	}
	seg := int(mi.segID)
	f := spec.SEG_LVL_ALT_LF_Y_V + i
	dlf := 0
	if a.dlfPresent && a.effLF != nil {
		e := a.effLF[a.sbIdx(row, col)]
		if a.dlfMulti {
			dlf = e[i]
		} else {
			dlf = e[0]
		}
	}
	return dlf, a.active(seg, f), a.data[seg][f]
}
