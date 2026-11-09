package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// searchPartition finds the best partitioning of the node at (r, c) of size
// bsize and leaves it coded. It returns the RD cost.
func (fe *frameEnc[P]) searchPartition(r, c, bsize, depth int) int64 {
	if r >= fe.miRows || c >= fe.miCols {
		return 0
	}
	if bsize < spec.BLOCK_8X8 {
		return fe.searchBlockSeg(r, c, bsize, depth+1)
	}
	if fe.sp.varPart && !fe.fp.frameIsIntra && bsize == fe.sbSize {
		return fe.nonrdPartition(r, c, bsize, depth)
	}
	num4x4 := int(spec.Num_4x4_Blocks_Wide[bsize])
	half := num4x4 >> 1
	hasRows := r+half < fe.miRows
	hasCols := c+half < fe.miCols
	ctx := fe.grid.partitionCtx(r, c, bsize)
	entry := &fe.snaps[depth][0]
	best := &fe.snaps[depth][1]
	entry.save(fe, r, c, bsize, 7, false, nil)
	bestJ := int64(math.MaxInt64)
	bestP := -1
	splitSize := int(spec.Partition_Subsize[spec.PARTITION_SPLIT][bsize])
	noneSkip, horzUseful, vertUseful := false, true, true
	var noneSSE int64
	var lastJ [4]int64
	var noneBlk blockInfo
	try := func(p int) {
		if fe.numPlanes > 1 && spec.Subsampled_Size[spec.Partition_Subsize[p][bsize]][fe.subX][fe.subY] == spec.BLOCK_INVALID {
			return
		}
		entry.restore(fe)
		fe.setBlockLambda(r, c, bsize)
		cnt := fe.countSink()
		writePartition(&cnt, &fe.cdf, bsize, ctx, hasRows, hasCols, p)
		j := fe.rd(cnt.cost, 0)
		if j >= bestJ {
			return
		}
		j += fe.evalPartition(r, c, bsize, p, half, hasRows, hasCols, depth+1, bestJ-j)
		lastJ[p] = j
		if p == spec.PARTITION_NONE && len(fe.blocks) > 0 {
			noneBlk = fe.blocks[len(fe.blocks)-1]
			noneSkip = noneBlk.skip
			if fe.sp.rectPrune || fe.sp.partOrder {
				x, y := c*4, r*4
				bw, bh := blockWidth(bsize), blockHeight(bsize)
				rp := &fe.rec[0]
				q := func(dx, dy, w, h int) int64 {
					return fe.sseClip(0, x+dx, y+dy, w, h, rp.pix[(y+dy)*rp.stride+x+dx:], rp.stride)
				}
				top, bot := q(0, 0, bw, bh/2), q(0, bh/2, bw, bh/2)
				left, right := q(0, 0, bw/2, bh), q(bw/2, 0, bw/2, bh)
				ratio := func(a, b int64) bool { return a > 2*b+64 || b > 2*a+64 }
				noneSSE = top + bot
				horzUseful, vertUseful = ratio(top, bot), ratio(left, right)
			}
		}
		if j < bestJ {
			bestJ, bestP = j, p
			best.save(fe, r, c, bsize, 7, true, entry)
		}
	}
	canSplit := splitSize >= fe.sp.minBsize || bsize == spec.BLOCK_8X8 && fe.sp.minBsize <= spec.BLOCK_4X4
	switch {
	case hasRows && hasCols && fe.sp.partOrder:
		fe.searchPartitionFast(r, c, bsize, try, canSplit, &partState{&bestP, &noneSkip, &horzUseful, &vertUseful, &noneSSE, &lastJ, &noneBlk})
	case hasRows && hasCols:
		if bsize <= fe.sp.maxBsize {
			try(spec.PARTITION_NONE)
			rectOK := fe.sp.rect || (fe.sp.rectPrune && !noneSkip)
			if rectOK && (!fe.sp.rectPrune || horzUseful) {
				try(spec.PARTITION_HORZ)
			}
			if rectOK && (!fe.sp.rectPrune || vertUseful) {
				try(spec.PARTITION_VERT)
			}
		}
		if (canSplit || bestP < 0) && !(fe.sp.skipSplitIfSkip && noneSkip && bestP == spec.PARTITION_NONE && bsize <= spec.BLOCK_32X32) {
			try(spec.PARTITION_SPLIT)
		}
	case hasCols:
		if bsize <= fe.sp.maxBsize {
			try(spec.PARTITION_HORZ)
		}
		try(spec.PARTITION_SPLIT)
	case hasRows:
		if bsize <= fe.sp.maxBsize {
			try(spec.PARTITION_VERT)
		}
		try(spec.PARTITION_SPLIT)
	default:
		try(spec.PARTITION_SPLIT)
	}
	best.restore(fe)
	fe.part[spec.Mi_Width_Log2[bsize]][r*fe.miCols+c] = uint8(bestP)
	return bestJ
}

func (fe *frameEnc[P]) evalPartition(r, c, bsize, p, half int, hasRows, hasCols bool, depth int, budget int64) int64 {
	subSize := int(spec.Partition_Subsize[p][bsize])
	var j int64
	switch p {
	case spec.PARTITION_NONE:
		j = fe.searchBlockSeg(r, c, subSize, depth)
	case spec.PARTITION_HORZ:
		j = fe.searchBlockSeg(r, c, subSize, depth)
		if hasRows && j < budget {
			j += fe.searchBlockSeg(r+half, c, subSize, depth)
		}
	case spec.PARTITION_VERT:
		j = fe.searchBlockSeg(r, c, subSize, depth)
		if hasCols && j < budget {
			j += fe.searchBlockSeg(r, c+half, subSize, depth)
		}
	case spec.PARTITION_SPLIT:
		j = fe.searchPartition(r, c, subSize, depth)
		for _, o := range [3][2]int{{0, half}, {half, 0}, {half, half}} {
			if j >= budget {
				break
			}
			j += fe.searchPartition(r+o[0], c+o[1], subSize, depth)
		}
	}
	return j
}
