package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// blockSeg returns the segment the block at (r, c) is coded with before
// the skip-dependent prediction rule is applied.
func (fe *frameEnc[P]) blockSeg(r, c, bsize int) int {
	a := fe.fp.aq
	if a == nil || !a.segEnabled {
		return 0
	}
	if !a.updateMap {
		return fe.prevSegMin(r, c, bsize)
	}
	return int(a.want[r*fe.miCols+c])
}

// prevSegMin implements get_segment_id() over the previous segment map.
func (fe *frameEnc[P]) prevSegMin(r, c, bsize int) int {
	a := fe.fp.aq
	if a.prev == nil {
		return 0
	}
	h := min(int(spec.Num_4x4_Blocks_High[bsize]), fe.miRows-r)
	w := min(int(spec.Num_4x4_Blocks_Wide[bsize]), fe.miCols-c)
	seg := 7
	for y := 0; y < h; y++ {
		for _, v := range a.prev[(r+y)*fe.miCols+c : (r+y)*fe.miCols+c+w] {
			seg = min(seg, int(v))
		}
	}
	return seg
}

// spatialSegPred returns the spatially predicted segment id and its cdf
// context (read_segment_id).
func (fe *frameEnc[P]) spatialSegPred(r, c int) (int, int) {
	g := &fe.grid
	ul, u, l := -1, -1, -1
	availU, availL := g.inside(r-1, c), g.inside(r, c-1)
	if availU && availL {
		ul = int(g.at(r-1, c-1).segID)
	}
	if availU {
		u = int(g.at(r-1, c).segID)
	}
	if availL {
		l = int(g.at(r, c-1).segID)
	}
	pred := 0
	switch {
	case u == -1:
		if l != -1 {
			pred = l
		}
	case l == -1:
		pred = u
	case ul == u:
		pred = u
	default:
		pred = l
	}
	ctx := 0
	switch {
	case ul < 0:
	case ul == u && ul == l:
		ctx = 2
	case ul == u || ul == l || u == l:
		ctx = 1
	}
	return pred, ctx
}

func negInterleave(x, ref, mx int) int {
	diff := x - ref
	if ref == 0 {
		return x
	}
	if ref >= mx-1 {
		return -x + mx - 1
	}
	if 2*ref < mx {
		if abs(diff) <= ref {
			if diff > 0 {
				return (diff << 1) - 1
			}
			return (-diff) << 1
		}
		return x
	}
	if abs(diff) < mx-ref {
		if diff > 0 {
			return (diff << 1) - 1
		}
		return (-diff) << 1
	}
	return (mx - x) - 1
}

func (fe *frameEnc[P]) segScratch() *segScratch[P] {
	if fe.segScr == nil {
		fe.segScr = &segScratch[P]{force: -1}
	}
	return fe.segScr
}

func (fe *frameEnc[P]) setBlockSegID(r, c, bsize, seg int) {
	h := min(int(spec.Num_4x4_Blocks_High[bsize]), fe.miRows-r)
	w := min(int(spec.Num_4x4_Blocks_Wide[bsize]), fe.miCols-c)
	for y := 0; y < h; y++ {
		row := fe.grid.mi[(r+y)*fe.grid.stride+c:]
		for x := 0; x < w; x++ {
			row[x].segID = uint8(seg)
		}
	}
}

// searchBlockSeg searches a block under segmentation: it picks the
// segment, enforces segment features and the rule that skipped blocks
// take the predicted segment id.
func (fe *frameEnc[P]) searchBlockSeg(r, c, bsize, depth int) int64 {
	a := fe.fp.aq
	if a == nil || !a.segEnabled {
		return fe.searchBlock(r, c, bsize, depth)
	}
	sc := fe.segScratch()
	seg := fe.blockSeg(r, c, bsize)
	reSearch := a.updateMap && !a.preSkip
	if reSearch {
		sc.snap.save(fe, r, c, bsize, 7, false, nil)
	}
	j := fe.searchBlockForced(r, c, bsize, depth, seg)
	final := seg
	if reSearch && fe.blocks[len(fe.blocks)-1].skip {
		if p, _ := fe.spatialSegPred(r, c); p != seg {
			if a.lossless[p] != a.lossless[seg] {
				sc.snap.restore(fe)
				j = fe.searchBlockForced(r, c, bsize, depth, p)
			}
			final = p
		}
	}
	fe.setBlockSegID(r, c, bsize, final)
	cnt := fe.countSink()
	skip := fe.blocks[len(fe.blocks)-1].skip
	if fe.fp.frameIsIntra {
		fe.codeSpatialSeg(&cnt, &fe.cdf, r, c, final, skip && !a.preSkip)
	} else {
		fe.codeInterSeg(&cnt, &fe.cdf, r, c, bsize, skip && !a.preSkip, false)
	}
	return j + fe.lambda*int64(cnt.cost)
}

func (fe *frameEnc[P]) searchBlockForced(r, c, bsize, depth, seg int) int64 {
	sc := fe.segScratch()
	sc.force = seg
	defer func() { sc.force = -1 }()
	a := fe.fp.aq
	if !fe.fp.frameIsIntra {
		if a.active(seg, spec.SEG_LVL_REF_FRAME) && a.data[seg][spec.SEG_LVL_REF_FRAME] == spec.INTRA_FRAME {
			fe.setBlockLambda(r, c, bsize)
			return fe.searchIntraBlock(r, c, bsize, depth)
		}
		if a.active(seg, spec.SEG_LVL_REF_FRAME) || a.active(seg, spec.SEG_LVL_GLOBALMV) {
			fe.setBlockLambda(r, c, bsize)
			fe.interPredSSE = math.MaxInt64
			return fe.searchInterBlock(r, c, bsize, depth)
		}
	}
	return fe.searchBlock(r, c, bsize, depth)
}

// segFilterCands drops inter candidates the block's segment features forbid.
func (fe *frameEnc[P]) segFilterCands(cands []interCand) []interCand {
	a := fe.fp.aq
	seg := fe.curSeg
	if a == nil || !a.segEnabled {
		return cands
	}
	refOn := a.active(seg, spec.SEG_LVL_REF_FRAME)
	gmv := a.active(seg, spec.SEG_LVL_SKIP) || a.active(seg, spec.SEG_LVL_GLOBALMV)
	if !refOn && !gmv {
		return cands
	}
	ref := spec.LAST_FRAME
	if refOn {
		ref = a.data[seg][spec.SEG_LVL_REF_FRAME]
	}
	out := cands[:0]
	for _, cd := range cands {
		if cd.refs != [2]int{ref, spec.NONE} || (gmv && cd.mode != spec.GLOBALMV) {
			continue
		}
		out = append(out, cd)
	}
	return out
}

// lumaLosslessTx lists the luma 4x4 transform blocks of a lossless inter
// block: raster order within each 64x64 chunk (the decoder does not use
// transform_tree for lossless blocks).
func (fe *frameEnc[P]) lumaLosslessTx(g *blockGeom, fn func(x, y int)) {
	maxX := fe.miCols * spec.MI_SIZE
	maxY := fe.miRows * spec.MI_SIZE
	bw, bh := blockWidth(g.miSize), blockHeight(g.miSize)
	for cy := 0; cy < bh; cy += 64 {
		for cx := 0; cx < bw; cx += 64 {
			for y := cy; y < min(bh, cy+64); y += 4 {
				for x := cx; x < min(bw, cx+64); x += 4 {
					px, py := g.miCol*4+x, g.miRow*4+y
					if px < maxX && py < maxY {
						fn(px, py)
					}
				}
			}
		}
	}
}
