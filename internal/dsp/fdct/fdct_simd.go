//go:build goexperiment.simd && (amd64 || arm64)

package fdct

import "github.com/taigrr/gav1n/internal/spec"

var simdEnabled = useSIMD()

func run1DV(kind, log2n int, t []vec, c *[64]int32, bit uint64) {
	switch kind<<3 | log2n {
	case kindDCT<<3 | 2:
		fdct4V((*[4]vec)(t), c, bit)
	case kindDCT<<3 | 3:
		fdct8V((*[8]vec)(t), c, bit)
	case kindDCT<<3 | 4:
		fdct16V((*[16]vec)(t), c, bit)
	case kindDCT<<3 | 5:
		fdct32V((*[32]vec)(t), c, bit)
	case kindDCT<<3 | 6:
		fdct64V((*[64]vec)(t), c, bit)
	case kindADST<<3 | 2:
		fadst4V((*[4]vec)(t), c, bit)
	case kindADST<<3 | 3:
		fadst8V((*[8]vec)(t), c, bit)
	case kindADST<<3 | 4:
		fadst16V((*[16]vec)(t), c, bit)
	case kindIdentity<<3 | 2:
		fidentity4V((*[4]vec)(t), c, bit)
	case kindIdentity<<3 | 3:
		fidentity8V((*[8]vec)(t), c, bit)
	case kindIdentity<<3 | 4:
		fidentity16V((*[16]vec)(t), c, bit)
	case kindIdentity<<3 | 5:
		fidentity32V((*[32]vec)(t), c, bit)
	default:
		panic("fdct: invalid transform")
	}
}

func fadst4V(t *[4]vec, _ *[64]int32, bit uint64) {
	sinpi := &sinpiData[bit-cosBitMin]
	k1, k2 := broadcast(sinpi[1]), broadcast(sinpi[2])
	k3, k4 := broadcast(sinpi[3]), broadcast(sinpi[4])
	rnd := broadcast(int32(1) << (bit - 1))
	x0, x1, x2, x3 := t[0], t[1], t[2], t[3]
	s0 := x0.Mul(k1)
	s1 := x0.Mul(k4)
	s2 := x1.Mul(k2)
	s3 := x1.Mul(k1)
	s4 := x2.Mul(k3)
	s5 := x3.Mul(k4)
	s6 := x3.Mul(k2)
	s7 := x0.Add(x1).Sub(x3)
	x0 = s0.Add(s2).Add(s5)
	x1 = s7.Mul(k3)
	x2 = s1.Sub(s3).Add(s6)
	t[0] = x0.Add(s4).Add(rnd).ShiftAllRight(bit)
	t[1] = x1.Add(rnd).ShiftAllRight(bit)
	t[2] = x2.Sub(s4).Add(rnd).ShiftAllRight(bit)
	t[3] = x2.Sub(x0).Add(s4).Add(rnd).ShiftAllRight(bit)
}

func fidentity4V(t *[4]vec, _ *[64]int32, _ uint64) {
	k, rnd := broadcast(newSqrt2), broadcast(1<<(newSqrt2Bits-1))
	for i := range 4 {
		t[i] = t[i].Mul(k).Add(rnd).ShiftAllRight(newSqrt2Bits)
	}
}

func fidentity8V(t *[8]vec, _ *[64]int32, _ uint64) {
	for i := range 8 {
		t[i] = t[i].ShiftAllLeft(1)
	}
}

func fidentity16V(t *[16]vec, _ *[64]int32, _ uint64) {
	k, rnd := broadcast(2*newSqrt2), broadcast(1<<(newSqrt2Bits-1))
	for i := range 16 {
		t[i] = t[i].Mul(k).Add(rnd).ShiftAllRight(newSqrt2Bits)
	}
}

func fidentity32V(t *[32]vec, _ *[64]int32, _ uint64) {
	for i := range 32 {
		t[i] = t[i].ShiftAllLeft(2)
	}
}

type params struct {
	w, h, tw, th, log2W, log2H int
	ck, rk                     int
	cosCol, cosRow             uint64
	cc, cr                     *[64]int32
	flipUD, flipLR             bool
	s0, s1, s2                 uint64
	rect                       bool
}

func newParams(txSz, txType int) params {
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	sh := &fwdShift[txSz]
	p := params{
		w: w, h: h, tw: min(w, 32), th: min(h, 32), log2W: log2W, log2H: log2H,
		ck: colKind(txType), rk: rowKind(txType),
		cosCol: uint64(fwdCosBitCol[log2W-2][log2H-2]),
		cosRow: uint64(fwdCosBitRow[log2W-2][log2H-2]),
		s0:     uint64(sh[0]), s1: uint64(-sh[1]), s2: uint64(-sh[2]),
		rect: log2W-log2H == 1 || log2H-log2W == 1,
	}
	p.cc = &cospiData[p.cosCol-cosBitMin]
	p.cr = &cospiData[p.cosRow-cosBitMin]
	p.flipUD, p.flipLR = flips(txType)
	return p
}

// forward2DSIMD is the vectorized forward2D. It uses wrapping 32-bit lanes
// like libaom's SIMD paths, which is exact for residuals up to 10-bit;
// 12-bit uses the scalar path. buf holds w*th values.
func forward2DSIMD(buf, coeffs []int32, residual []int16, stride, txSz, txType, bitDepth int) bool {
	if !simdEnabled || bitDepth > 10 {
		return false
	}
	p := newParams(txSz, txType)
	if p.w < lanes || p.th < lanes {
		var t [64]vec
		forwardGather(&p, t[:], buf, coeffs, residual, stride)
		return true
	}
	switch max(p.w, p.h) {
	case 4:
		var t [4]vec
		forwardBlocks(&p, t[:], buf, coeffs, residual, stride)
	case 8:
		var t [8]vec
		forwardBlocks(&p, t[:], buf, coeffs, residual, stride)
	case 16:
		var t [16]vec
		forwardBlocks(&p, t[:], buf, coeffs, residual, stride)
	case 32:
		var t [32]vec
		forwardBlocks(&p, t[:], buf, coeffs, residual, stride)
	default:
		var t [64]vec
		forwardBlocks(&p, t[:], buf, coeffs, residual, stride)
	}
	return true
}

// forwardBlocks needs w >= lanes and th >= lanes. The column pass works on
// lanes columns at a time and stores its output transposed (buf[c*th+r]),
// so the row pass loads lanes rows per vector directly; the row pass result
// is transposed back in lanes x lanes blocks. Only the th coded rows of the
// column pass are kept (64-point DCTs compute only their first 32 outputs).
func forwardBlocks(p *params, t []vec, buf, coeffs []int32, residual []int16, stride int) {
	w, h, th, tw := p.w, p.h, p.th, p.tw
	buf = buf[:w*th]
	_ = residual[(h-1)*stride+w-1]
	s0, s1, s2 := p.s0, p.s1, p.s2
	r1 := broadcast(int32(1) << s1 >> 1)
	tc := t[:h]
	for c0 := 0; c0 < w; c0 += lanes {
		for r := range tc {
			sr := r
			if p.flipUD {
				sr = h - 1 - r
			}
			tc[r] = loadRes(residual[sr*stride+c0 : sr*stride+w]).ShiftAllLeft(s0)
		}
		run1DV(p.ck, p.log2H, tc, p.cc, p.cosCol)
		for r0 := 0; r0 < th; r0 += lanes {
			blk := tc[r0 : r0+lanes]
			if s1 > 0 {
				for i := range blk {
					blk[i] = blk[i].Add(r1).ShiftAllRight(s1)
				}
			}
			transposeBlock(blk)
			for i := range blk {
				c := c0 + i
				if p.flipLR {
					c = w - 1 - c
				}
				blk[i].Store(buf[c*th+r0 : c*th+r0+lanes])
			}
		}
	}

	r2 := broadcast(int32(1) << s2 >> 1)
	kSqrt2 := broadcast(newSqrt2)
	kRnd := broadcast(1 << (newSqrt2Bits - 1))
	coeffs = coeffs[:th*tw]
	tr := t[:w]
	for r0 := 0; r0 < th; r0 += lanes {
		for c := range tr {
			tr[c] = loadSliceV(buf[c*th+r0 : c*th+r0+lanes])
		}
		run1DV(p.rk, p.log2W, tr, p.cr, p.cosRow)
		for c0 := 0; c0 < tw; c0 += lanes {
			blk := tr[c0 : c0+lanes]
			for i := range blk {
				v := blk[i]
				if s2 > 0 {
					v = v.Add(r2).ShiftAllRight(s2)
				}
				if p.rect {
					v = v.Mul(kSqrt2).Add(kRnd).ShiftAllRight(newSqrt2Bits)
				}
				blk[i] = v
			}
			transposeBlock(blk)
			for l := range blk {
				o := (r0+l)*tw + c0
				blk[l].Store(coeffs[o : o+lanes])
			}
		}
	}
}

// forwardGather handles blocks narrower than lanes in either dimension by
// gathering lanes through a scalar staging array.
func forwardGather(p *params, t []vec, buf, coeffs []int32, residual []int16, stride int) {
	w, h, tw, th := p.w, p.h, p.tw, p.th
	buf = buf[:w*th]
	var tmp [lanes]int32
	_ = residual[(h-1)*stride+w-1]
	s0, s1, s2 := p.s0, p.s1, p.s2
	r1 := broadcast(int32(1) << s1 >> 1)
	for c0 := 0; c0 < w; c0 += lanes {
		n := min(lanes, w-c0)
		for r := range h {
			sr := r
			if p.flipUD {
				sr = h - 1 - r
			}
			row := residual[sr*stride : sr*stride+w]
			if p.flipLR {
				for l := range n {
					tmp[l] = int32(row[w-1-c0-l])
				}
			} else {
				for l := range n {
					tmp[l] = int32(row[c0+l])
				}
			}
			t[r] = loadArray(&tmp).ShiftAllLeft(s0)
		}
		run1DV(p.ck, p.log2H, t[:h], p.cc, p.cosCol)
		for r := range th {
			v := t[r]
			if s1 > 0 {
				v = v.Add(r1).ShiftAllRight(s1)
			}
			v.StoreArray(&tmp)
			copy(buf[r*w+c0:r*w+c0+n], tmp[:n])
		}
	}

	r2 := broadcast(int32(1) << s2 >> 1)
	kSqrt2 := broadcast(newSqrt2)
	kRnd := broadcast(1 << (newSqrt2Bits - 1))
	_ = coeffs[th*tw-1]
	for r0 := 0; r0 < th; r0 += lanes {
		n := min(lanes, th-r0)
		for c := range w {
			for l := range n {
				tmp[l] = buf[(r0+l)*w+c]
			}
			t[c] = loadArray(&tmp)
		}
		run1DV(p.rk, p.log2W, t[:w], p.cr, p.cosRow)
		for c := range tw {
			v := t[c]
			if s2 > 0 {
				v = v.Add(r2).ShiftAllRight(s2)
			}
			if p.rect {
				v = v.Mul(kSqrt2).Add(kRnd).ShiftAllRight(newSqrt2Bits)
			}
			v.StoreArray(&tmp)
			for l := range n {
				coeffs[(r0+l)*tw+c] = tmp[l]
			}
		}
	}
}
