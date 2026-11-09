package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// vpNode accumulates the 8x8 mean differences of a variance tree node
// (libaom var_based_part.c).
type vpNode struct {
	sum, sse int64
	n        int64
}

func (v vpNode) variance() int64 {
	if v.n == 0 {
		return 0
	}
	return 256 * (v.sse - v.sum*v.sum/v.n) / v.n
}

// vbpThresholds returns the split thresholds of 64x64, 32x32 and 16x16
// nodes for inter frames (set_vbp_thresholds).
func (fe *frameEnc[P]) vbpThresholds() [3]int64 {
	base := int64(spec.Ac_Qlookup[(fe.bitDepth-8)>>1][fe.qIdx]) >> uint(fe.bitDepth-8)
	shift := 7
	if fe.sp.rtSpeed >= 9 {
		shift = 8
	}
	w, h := fe.visW[0], fe.visH[0]
	t := [3]int64{base, base, base << uint(shift)}
	switch {
	case w*h < 1280*720:
		t[1] = (5 * base) >> 2
	case w*h < 1920*1080:
		t[1] = base << 1
	default:
		t[1] = 6 * base
	}
	if w*h >= 1280*720 {
		t[2] <<= 1
	}
	return t
}

// sbMotion picks the full-pel LAST mv of a superblock among zero and the
// left / above neighbours' mvs by luma SSE.
func (fe *frameEnc[P]) sbMotion(r, c, size int) mv {
	x, y := c*4, r*4
	best := mv{}
	bestE := fe.fullpelSSE(x, y, size, size, spec.LAST_FRAME, best)
	try := func(rr, cc int) {
		if !fe.grid.inside(rr, cc) {
			return
		}
		mi := fe.grid.at(rr, cc)
		if !mi.isInter || int(mi.refFrame[0]) != spec.LAST_FRAME {
			return
		}
		m := mv{(mi.mv[0][0] + 4) &^ 7, (mi.mv[0][1] + 4) &^ 7}
		if m == best {
			return
		}
		if e := fe.fullpelSSE(x, y, size, size, spec.LAST_FRAME, m); e < bestE {
			best, bestE = m, e
		}
	}
	try(r, c-1)
	try(r-1, c)
	try(r-1, c+fe.sbSize4)
	return best
}

// varTree fills the 8x8 mean-difference leaves of the superblock at (r, c)
// against the LAST reference at full-pel mv m.
func (fe *frameEnc[P]) varTree(r, c, n8 int, m mv, leaves []vpNode) {
	rp := fe.refs[fe.fp.refFrameIdx[0]]
	pr := fe.mePad(rp)
	s := &fe.src[0]
	dx, dy := int(m[1]>>3), int(m[0]>>3)
	vw, vh := fe.visW[0], fe.visH[0]
	for by := 0; by < n8; by++ {
		for bx := 0; bx < n8; bx++ {
			x, y := c*4+bx*8, r*4+by*8
			w, h := min(8, vw-x), min(8, vh-y)
			lf := &leaves[by*n8+bx]
			*lf = vpNode{}
			if w <= 0 || h <= 0 {
				continue
			}
			ox := min(max(x+dx, -meBorder), vw+meBorder-w) + meBorder
			oy := min(max(y+dy, -meBorder), vh+meBorder-h) + meBorder
			var ss, sp int64
			for i := 0; i < h; i++ {
				sr := s.pix[(y+i)*s.stride+x:]
				prr := pr.pix[(oy+i)*pr.stride+ox:]
				for j := 0; j < w; j++ {
					ss += int64(sr[j])
					sp += int64(prr[j])
				}
			}
			np := int64(w * h)
			d := (ss+np/2)/np - (sp+np/2)/np
			*lf = vpNode{sum: d, sse: d * d, n: 1}
		}
	}
}

// nonrdPartition codes a superblock of an inter frame with variance based
// partitioning (choose_var_based_partitioning): a node is split while the
// variance of its 8x8 mean differences against the LAST prediction exceeds
// the level threshold.
func (fe *frameEnc[P]) nonrdPartition(r, c, bsize, depth int) int64 {
	n8 := int(spec.Num_4x4_Blocks_Wide[bsize]) / 2
	var buf [16 * 16]vpNode
	leaves := buf[:n8*n8]
	fe.varTree(r, c, n8, fe.sbMotion(r, c, blockWidth(bsize)), leaves)
	th := fe.vbpThresholds()
	return fe.nonrdNode(r, c, bsize, depth, leaves, n8, r, c, th)
}

func (fe *frameEnc[P]) nonrdNode(r, c, bsize, depth int, leaves []vpNode, n8, r0, c0 int, th [3]int64) int64 {
	if r >= fe.miRows || c >= fe.miCols {
		return 0
	}
	num4x4 := int(spec.Num_4x4_Blocks_Wide[bsize])
	half := num4x4 >> 1
	hasRows := r+half < fe.miRows
	hasCols := c+half < fe.miCols
	splitSize := int(spec.Partition_Subsize[spec.PARTITION_SPLIT][bsize])
	p := spec.PARTITION_SPLIT
	both := false
	switch {
	case bsize == spec.BLOCK_8X8 || splitSize < fe.sp.minBsize:
		p = spec.PARTITION_NONE
	case !hasRows || !hasCols:
	case bsize > fe.sp.maxBsize:
	default:
		var v vpNode
		w8 := num4x4 / 2
		ly, lx := (r-r0)/2, (c-c0)/2
		for y := ly; y < ly+w8 && y < n8; y++ {
			for x := lx; x < lx+w8 && x < n8; x++ {
				l := leaves[y*n8+x]
				v.sum += l.sum
				v.sse += l.sse
				v.n += l.n
			}
		}
		lvl := min(max(int(spec.Mi_Width_Log2[spec.BLOCK_64X64])-int(spec.Mi_Width_Log2[bsize]), 0), 2)
		va := v.variance()
		if va < th[lvl] {
			p = spec.PARTITION_NONE
		}
		// vpRD 1: RD-check both orders (the variance only picks the first
		// one); 2: trust a variance SPLIT. A NONE tried first that codes as
		// skip ends the search.
		both = fe.sp.vpRD == 1 || (fe.sp.vpRD == 2 && p == spec.PARTITION_NONE)
	}
	if p == spec.PARTITION_NONE && (!hasRows || !hasCols) {
		p = spec.PARTITION_SPLIT
	}
	if fe.numPlanes > 1 && spec.Subsampled_Size[spec.Partition_Subsize[p][bsize]][fe.subX][fe.subY] == spec.BLOCK_INVALID {
		p = spec.PARTITION_SPLIT
	}
	if fe.numPlanes > 1 && spec.Subsampled_Size[bsize][fe.subX][fe.subY] == spec.BLOCK_INVALID {
		both = false
	}
	ctx := fe.grid.partitionCtx(r, c, bsize)
	code := func(p int) int64 {
		cnt := fe.countSink()
		writePartition(&cnt, &fe.cdf, bsize, ctx, hasRows, hasCols, p)
		fe.setBlockLambda(r, c, bsize)
		j := fe.rd(cnt.cost, 0)
		if p == spec.PARTITION_NONE {
			return j + fe.searchBlockSeg(r, c, bsize, depth+1)
		}
		for _, o := range [4][2]int{{0, 0}, {0, half}, {half, 0}, {half, half}} {
			if bsize == spec.BLOCK_8X8 {
				j += fe.searchBlockSeg(r+o[0], c+o[1], splitSize, depth+1)
				continue
			}
			j += fe.nonrdNode(r+o[0], c+o[1], splitSize, depth+1, leaves, n8, r0, c0, th)
		}
		return j
	}
	var j int64
	if both {
		entry := &fe.snaps[depth][0]
		best := &fe.snaps[depth][1]
		entry.save(fe, r, c, bsize, 7, false, nil)
		j = code(p)
		if p == spec.PARTITION_NONE && fe.blocks[len(fe.blocks)-1].skip {
			fe.part[spec.Mi_Width_Log2[bsize]][r*fe.miCols+c] = uint8(p)
			return j
		}
		best.save(fe, r, c, bsize, 7, true, entry)
		entry.restore(fe)
		alt := spec.PARTITION_NONE + spec.PARTITION_SPLIT - p
		if ja := code(alt); ja < j {
			j, p = ja, alt
		} else {
			best.restore(fe)
		}
	} else {
		j = code(p)
	}
	fe.part[spec.Mi_Width_Log2[bsize]][r*fe.miCols+c] = uint8(p)
	if j < 0 {
		j = math.MaxInt64
	}
	return j
}
