package encoder

import "github.com/taigrr/gav1n/internal/pixel"

// snapshot saves the encoder state of a block region so that RD candidates
// can be evaluated and rolled back.
type snapshot[P pixel.Pixel] struct {
	pix                    [3][]P
	geo                    [3][4]int // x, y, w, h per plane
	ctx                    [3][4][]uint8
	bd                     [3][bdStride * bdStride]bool // rows bdLo..bdHi saved
	bdLo, bdHi             [3]int
	mi                     []miInfo
	miGeo                  [4]int
	planes                 int // bitmask
	nBlocks, nTxbs, nCoefs int
	tail                   bool
	blocks                 []blockInfo
	txbs                   []txbInfo
	coefs                  []int32
}

func (fe *frameEnc[P]) planeRegion(plane, r, c, bsize int) (x, y, w, h int) {
	bw := blockWidth(bsize)
	bh := blockHeight(bsize)
	if plane == 0 {
		x, y, w, h = c*4, r*4, bw, bh
	} else {
		x = (c >> uint(fe.subX)) * 4
		y = (r >> uint(fe.subY)) * 4
		w = max(4, bw>>uint(fe.subX))
		h = max(4, bh>>uint(fe.subY))
	}
	pb := &fe.rec[plane]
	w = min(w, pb.w-x)
	h = min(h, pb.h-y)
	return
}

// save records the region state. planes is a bitmask of planes to save;
// when tail is set the block/txb/coef entries appended since base are saved.
func (s *snapshot[P]) save(fe *frameEnc[P], r, c, bsize, planes int, tail bool, base *snapshot[P]) {
	s.planes = planes
	s.tail = tail
	if tail {
		s.nBlocks, s.nTxbs, s.nCoefs = base.nBlocks, base.nTxbs, base.nCoefs
		s.blocks = append(s.blocks[:0], fe.blocks[s.nBlocks:]...)
		s.txbs = append(s.txbs[:0], fe.txbs[s.nTxbs:]...)
		s.coefs = append(s.coefs[:0], fe.coefs[s.nCoefs:]...)
	} else {
		s.nBlocks, s.nTxbs, s.nCoefs = len(fe.blocks), len(fe.txbs), len(fe.coefs)
	}
	for p := 0; p < fe.numPlanes; p++ {
		if planes&(1<<uint(p)) == 0 {
			continue
		}
		x, y, w, h := fe.planeRegion(p, r, c, bsize)
		s.geo[p] = [4]int{x, y, w, h}
		pb := &fe.rec[p]
		need := w * h
		if cap(s.pix[p]) < need {
			s.pix[p] = make([]P, need)
		}
		s.pix[p] = s.pix[p][:need]
		copyBlock(s.pix[p], w, pb.pix[y*pb.stride+x:], pb.stride, w, h)
		x4, y4, w4, h4 := x>>2, y>>2, (w+3)>>2, (h+3)>>2
		s.ctx[p][0] = append(s.ctx[p][0][:0], fe.cc.aboveLevel[p][x4:x4+w4]...)
		s.ctx[p][1] = append(s.ctx[p][1][:0], fe.cc.aboveDc[p][x4:x4+w4]...)
		s.ctx[p][2] = append(s.ctx[p][2][:0], fe.cc.leftLevel[p][y4:y4+h4]...)
		s.ctx[p][3] = append(s.ctx[p][3][:0], fe.cc.leftDc[p][y4:y4+h4]...)
		// markDecoded only touches transform blocks of this block, which
		// lie in its SB-relative rows; save those rows (plus a margin).
		subY := 0
		if p > 0 {
			subY = fe.subY
		}
		sbr := (r & fe.sbMask) >> uint(subY)
		h4b := max(1, (blockHeight(bsize)>>2)>>uint(subY))
		lo, hi := max(0, sbr), min(bdStride, sbr+h4b+2)
		s.bdLo[p], s.bdHi[p] = lo, hi
		copy(s.bd[p][lo*bdStride:hi*bdStride], fe.blockDecoded[p][lo*bdStride:hi*bdStride])
	}
	rows := min(blockHeight(bsize)>>2, fe.miRows-r)
	cols := min(blockWidth(bsize)>>2, fe.miCols-c)
	s.miGeo = [4]int{r, c, rows, cols}
	s.mi = s.mi[:0]
	for i := 0; i < rows; i++ {
		s.mi = append(s.mi, fe.grid.mi[(r+i)*fe.grid.stride+c:(r+i)*fe.grid.stride+c+cols]...)
	}
}

func (s *snapshot[P]) restore(fe *frameEnc[P]) {
	fe.blocks = fe.blocks[:s.nBlocks]
	fe.txbs = fe.txbs[:s.nTxbs]
	fe.coefs = fe.coefs[:s.nCoefs]
	if s.tail {
		fe.blocks = append(fe.blocks, s.blocks...)
		fe.txbs = append(fe.txbs, s.txbs...)
		fe.coefs = append(fe.coefs, s.coefs...)
	}
	for p := 0; p < fe.numPlanes; p++ {
		if s.planes&(1<<uint(p)) == 0 {
			continue
		}
		x, y, w, h := s.geo[p][0], s.geo[p][1], s.geo[p][2], s.geo[p][3]
		pb := &fe.rec[p]
		copyBlock(pb.pix[y*pb.stride+x:], pb.stride, s.pix[p], w, w, h)
		x4, y4 := x>>2, y>>2
		copy(fe.cc.aboveLevel[p][x4:], s.ctx[p][0])
		copy(fe.cc.aboveDc[p][x4:], s.ctx[p][1])
		copy(fe.cc.leftLevel[p][y4:], s.ctx[p][2])
		copy(fe.cc.leftDc[p][y4:], s.ctx[p][3])
		lo, hi := s.bdLo[p], s.bdHi[p]
		copy(fe.blockDecoded[p][lo*bdStride:hi*bdStride], s.bd[p][lo*bdStride:hi*bdStride])
	}
	r, c, rows, cols := s.miGeo[0], s.miGeo[1], s.miGeo[2], s.miGeo[3]
	for i := 0; i < rows; i++ {
		copy(fe.grid.mi[(r+i)*fe.grid.stride+c:], s.mi[i*cols:(i+1)*cols])
	}
}
