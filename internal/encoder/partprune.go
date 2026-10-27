package encoder

import "github.com/taigrr/gav1n/internal/spec"

type partState struct {
	bestP                            *int
	noneSkip, horzUseful, vertUseful *bool
	noneSSE                          *int64
	lastJ                            *[4]int64 // RD (or partial RD past the budget) of each tried partition
	noneBlk                          *blockInfo
}

// rectMotionUseful reports, for a single-reference inter NONE block,
// whether giving each half (horizontal / vertical split) its own full-pel
// motion lowers the luma prediction SSE by more than sp.rectMotionPct
// percent. Blocks with uniform motion rarely gain from rect partitions.
func (fe *frameEnc[P]) rectMotionUseful(r, c, bsize int, blk *blockInfo) (bool, bool) {
	if !blk.isInter || blk.refFrame[1] > spec.INTRA_FRAME || blk.motionMode != spec.SIMPLE || blk.cmp.ii {
		return true, true
	}
	ref, m := blk.refFrame[0], blk.mv[0]
	x, y := c*4, r*4
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	const rad = 2
	half := func(dx, dy, w, h int) (int64, int64) {
		base := fe.fullpelSSE(x+dx, y+dy, w, h, ref, m)
		best := base
		for oy := -rad; oy <= rad; oy++ {
			for ox := -rad; ox <= rad; ox++ {
				if ox == 0 && oy == 0 {
					continue
				}
				mm := mv{m[0] + int32(oy*8), m[1] + int32(ox*8)}
				if s := fe.fullpelSSE(x+dx, y+dy, w, h, ref, mm); s < best {
					best = s
				}
			}
		}
		return base, best
	}
	useful := func(a0, a1, b0, b1 int64) bool {
		base := a0 + b0
		return (base-(a1+b1))*100 > base*int64(fe.sp.rectMotionPct)
	}
	t0, t1 := half(0, 0, bw, bh/2)
	b0, b1 := half(0, bh/2, bw, bh/2)
	l0, l1 := half(0, 0, bw/2, bh)
	r0, r1 := half(bw/2, 0, bw/2, bh)
	return useful(t0, t1, b0, b1), useful(l0, l1, r0, r1)
}

// searchPartitionFast is the libaom style NONE -> SPLIT -> rect ordering
// used at the faster presets. SPLIT and rect are skipped when NONE codes as
// skip with a small distortion; rect partitions after a winning SPLIT are
// tried only where the split children were not split further.
func (fe *frameEnc[P]) searchPartitionFast(r, c, bsize int, try func(int), canSplit bool, st *partState) {
	noneOK := bsize <= fe.sp.maxBsize
	if noneOK {
		try(spec.PARTITION_NONE)
	}
	n := int64(blockWidth(bsize) * blockHeight(bsize))
	stepSq := float64(fe.lambda) / (16 * lambdaScale)
	term := false
	if noneOK && *st.noneSkip && fe.sp.skipSplitDiv > 0 && bsize <= fe.sp.skipSplitMax && !fe.fp.allowIntrabc {
		term = float64(*st.noneSSE*int64(fe.sp.skipSplitDiv)) < float64(n)*stepSq
	}
	if term || noneOK && *st.noneSkip && fe.sp.skipSplitIfSkip && bsize <= spec.BLOCK_32X32 {
		return
	}
	st.lastJ[spec.PARTITION_SPLIT] = 0
	if canSplit || *st.bestP < 0 {
		try(spec.PARTITION_SPLIT)
	}
	if !noneOK || !(fe.sp.rect || fe.sp.rectPrune && !*st.noneSkip) {
		return
	}
	if d := fe.sp.rectMinDiv; d > 0 && float64(*st.noneSSE*int64(d)) < float64(n)*stepSq {
		return
	}
	if t := fe.sp.rectSplitPct; t > 0 && *st.bestP == spec.PARTITION_NONE && canSplit {
		jn, js := st.lastJ[spec.PARTITION_NONE], st.lastJ[spec.PARTITION_SPLIT]
		if js > 0 && js > jn+jn*int64(t)/100 {
			return
		}
	}
	horz, vert := true, true
	if bsize == spec.BLOCK_8X8 {
		switch fe.sp.rect8 {
		case 1:
			return
		case 2:
			horz, vert = *st.horzUseful, *st.vertUseful
		case 3:
			if *st.noneSkip {
				return
			}
		case 4:
			if !fe.fp.frameIsIntra && fe.fp.showFrame {
				return
			}
		case 5:
			if fe.fp.refreshFlags == 0 {
				return
			}
		}
	} else if fe.sp.rectPrune {
		horz, vert = *st.horzUseful, *st.vertUseful
	}
	if *st.bestP == spec.PARTITION_SPLIT {
		switch fe.sp.rectAfterSplit {
		case 0:
			return
		case 1:
			sub := int(spec.Partition_Subsize[spec.PARTITION_SPLIT][bsize])
			lg := spec.Mi_Width_Log2[sub]
			h := int(spec.Num_4x4_Blocks_Wide[bsize]) >> 1
			leaf := func(dr, dc int) bool {
				rr, cc := r+dr, c+dc
				return rr >= fe.miRows || cc >= fe.miCols || fe.part[lg][rr*fe.miCols+cc] != spec.PARTITION_SPLIT
			}
			tl, tr, bl, br := leaf(0, 0), leaf(0, h), leaf(h, 0), leaf(h, h)
			horz = horz && (tl && tr || bl && br)
			vert = vert && (tl && bl || tr && br)
		}
	}
	if fe.sp.rectMotionPct > 0 && bsize <= fe.sp.rectMotionMax && (horz || vert) && !fe.fp.frameIsIntra {
		h, v := fe.rectMotionUseful(r, c, bsize, st.noneBlk)
		horz, vert = horz && h, vert && v
	}
	if horz {
		try(spec.PARTITION_HORZ)
	}
	if vert {
		try(spec.PARTITION_VERT)
	}
}
