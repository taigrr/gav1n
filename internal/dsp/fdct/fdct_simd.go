//go:build goexperiment.simd && (amd64 || arm64)

package fdct

import "github.com/taigrr/gav1n/internal/spec"

var simdEnabled = useSIMD()

// kvec holds the broadcast constants of one cos bit.
type kvec struct {
	p, n   [64]vec
	sinpi  [5]vec
	rnd    vec
	sh     shiftArg
	cosBit uint64
}

var kTab = func() (t [len(cospiData)]kvec) {
	for i := range t {
		bit := uint64(i + cosBitMin)
		k := &t[i]
		for j, c := range cospiData[i] {
			k.p[j], k.n[j] = broadcast(c), broadcast(-c)
		}
		for j, c := range sinpiData[i] {
			k.sinpi[j] = broadcast(c)
		}
		k.rnd = broadcast(int32(1) << (bit - 1))
		k.sh = mkShift(bit)
		k.cosBit = bit
	}
	return t
}()

var (
	kSqrt2V  = broadcast(newSqrt2)
	k2Sqrt2V = broadcast(2 * newSqrt2)
	kSqrtRnd = broadcast(1 << (newSqrt2Bits - 1))
	kSqrtSh  = mkShift(newSqrt2Bits)
)

func run1DV(kind, log2n int, t []vec, k *kvec) {
	switch kind<<3 | log2n {
	case kindDCT<<3 | 2:
		fdct4V((*[4]vec)(t), k)
	case kindDCT<<3 | 3:
		fdct8V((*[8]vec)(t), k)
	case kindDCT<<3 | 4:
		fdct16V((*[16]vec)(t), k)
	case kindDCT<<3 | 5:
		fdct32V((*[32]vec)(t), k)
	case kindDCT<<3 | 6:
		fdct64V((*[64]vec)(t), k)
	case kindADST<<3 | 2:
		fadst4V((*[4]vec)(t), k)
	case kindADST<<3 | 3:
		fadst8V((*[8]vec)(t), k)
	case kindADST<<3 | 4:
		fadst16V((*[16]vec)(t), k)
	case kindIdentity<<3 | 2:
		fidentity4V((*[4]vec)(t))
	case kindIdentity<<3 | 3:
		fidentity8V((*[8]vec)(t))
	case kindIdentity<<3 | 4:
		fidentity16V((*[16]vec)(t))
	case kindIdentity<<3 | 5:
		fidentity32V((*[32]vec)(t))
	default:
		panic("fdct: invalid transform")
	}
}

func fadst4V(t *[4]vec, k *kvec) {
	k1, k2, k3, k4 := k.sinpi[1], k.sinpi[2], k.sinpi[3], k.sinpi[4]
	rnd, sh := k.rnd, k.sh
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
	t[0] = sra(x0.Add(s4).Add(rnd), sh)
	t[1] = sra(x1.Add(rnd), sh)
	t[2] = sra(x2.Sub(s4).Add(rnd), sh)
	t[3] = sra(x2.Sub(x0).Add(s4).Add(rnd), sh)
}

func fidentity4V(t *[4]vec) {
	for i := range 4 {
		t[i] = sra(t[i].Mul(kSqrt2V).Add(kSqrtRnd), kSqrtSh)
	}
}

func fidentity8V(t *[8]vec) {
	for i := range 8 {
		t[i] = t[i].Add(t[i])
	}
}

func fidentity16V(t *[16]vec) {
	for i := range 16 {
		t[i] = sra(t[i].Mul(k2Sqrt2V).Add(kSqrtRnd), kSqrtSh)
	}
}

func fidentity32V(t *[32]vec) {
	for i := range 32 {
		t[i] = t[i].ShiftAllLeft(2)
	}
}

type params struct {
	w, h, tw, th, log2W, log2H int
	ck, rk                     int
	kc, kr                     *kvec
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
		kc: &kTab[fwdCosBitCol[log2W-2][log2H-2]-cosBitMin],
		kr: &kTab[fwdCosBitRow[log2W-2][log2H-2]-cosBitMin],
		s0: uint64(sh[0]), s1: uint64(-sh[1]), s2: uint64(-sh[2]),
		rect: log2W-log2H == 1 || log2H-log2W == 1,
	}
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
	p := &paramTab[txSz][txType]
	if lanes == 4 && p.w == 4 && p.h == 4 {
		forward4x4(p, coeffs, residual, stride)
		return true
	}
	if p.w < lanes || p.th < lanes {
		var t [64]vec
		forwardGather(p, t[:], buf, coeffs, residual, stride)
		return true
	}
	switch max(p.w, p.h) {
	case 4:
		var t [4]vec
		forwardBlocks(p, t[:], buf, coeffs, residual, stride)
	case 8:
		var t [8]vec
		forwardBlocks(p, t[:], buf, coeffs, residual, stride)
	case 16:
		var t [16]vec
		forwardBlocks(p, t[:], buf, coeffs, residual, stride)
	case 32:
		var t [32]vec
		forwardBlocks(p, t[:], buf, coeffs, residual, stride)
	default:
		var t [64]vec
		forwardBlocks(p, t[:], buf, coeffs, residual, stride)
	}
	return true
}

var paramTab = func() (t [spec.TX_SIZES_ALL][spec.TX_TYPES]params) {
	for sz := range t {
		for ty := range t[sz] {
			t[sz][ty] = newParams(sz, ty)
		}
	}
	return t
}()

// forwardBlocks needs w >= lanes and th >= lanes. The column pass works on
// lanes columns at a time and stores its output transposed (buf[c*th+r]),
// so the row pass loads lanes rows per vector directly; the row pass result
// is transposed back in lanes x lanes blocks. Only the th coded rows of the
// column pass are kept (64-point DCTs compute only their first 32 outputs).
func forwardBlocks(p *params, t []vec, buf, coeffs []int32, residual []int16, stride int) {
	w, h, th, tw := p.w, p.h, p.th, p.tw
	buf = buf[:w*th]
	_ = residual[(h-1)*stride+w-1]
	s1, s2 := p.s1, p.s2
	sh0 := mkShiftL(p.s0)
	r1, sh1 := broadcast(int32(1)<<s1>>1), mkShift(s1)
	tc := t[:h]
	rowStep, row0 := stride, 0
	if p.flipUD {
		rowStep, row0 = -stride, (h-1)*stride
	}
	for c0 := 0; c0 < w; c0 += lanes {
		off := row0 + c0
		for r := range tc {
			tc[r] = sla(loadRes(residual[off:off+w-c0]), sh0)
			off += rowStep
		}
		run1DV(p.ck, p.log2H, tc, p.kc)
		for r0 := 0; r0 < th; r0 += lanes {
			blk := (*[lanes]vec)(tc[r0 : r0+lanes])
			if s1 > 0 {
				for i := range blk {
					blk[i] = sra(blk[i].Add(r1), sh1)
				}
			}
			transposeBlock(blk[:])
			if p.flipLR {
				for i := range blk {
					c := w - 1 - c0 - i
					blk[i].Store(buf[c*th+r0 : c*th+r0+lanes])
				}
			} else {
				for i := range blk {
					c := c0 + i
					blk[i].Store(buf[c*th+r0 : c*th+r0+lanes])
				}
			}
		}
	}

	r2, sh2 := broadcast(int32(1)<<s2>>1), mkShift(s2)
	coeffs = coeffs[:th*tw]
	tr := t[:w]
	for r0 := 0; r0 < th; r0 += lanes {
		for c := range tr {
			tr[c] = loadSliceV(buf[c*th+r0 : c*th+r0+lanes])
		}
		run1DV(p.rk, p.log2W, tr, p.kr)
		for c0 := 0; c0 < tw; c0 += lanes {
			blk := (*[lanes]vec)(tr[c0 : c0+lanes])
			if s2 > 0 {
				for i := range blk {
					blk[i] = sra(blk[i].Add(r2), sh2)
				}
			}
			if p.rect {
				for i := range blk {
					blk[i] = sra(blk[i].Mul(kSqrt2V).Add(kSqrtRnd), kSqrtSh)
				}
			}
			transposeBlock(blk[:])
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
	r1, sh1 := broadcast(int32(1)<<s1>>1), mkShift(s1)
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
		run1DV(p.ck, p.log2H, t[:h], p.kc)
		for r := range th {
			v := t[r]
			if s1 > 0 {
				v = sra(v.Add(r1), sh1)
			}
			v.StoreArray(&tmp)
			copy(buf[r*w+c0:r*w+c0+n], tmp[:n])
		}
	}

	r2, sh2 := broadcast(int32(1)<<s2>>1), mkShift(s2)
	_ = coeffs[th*tw-1]
	for r0 := 0; r0 < th; r0 += lanes {
		n := min(lanes, th-r0)
		for c := range w {
			for l := range n {
				tmp[l] = buf[(r0+l)*w+c]
			}
			t[c] = loadArray(&tmp)
		}
		run1DV(p.rk, p.log2W, t[:w], p.kr)
		for c := range tw {
			v := t[c]
			if s2 > 0 {
				v = sra(v.Add(r2), sh2)
			}
			if p.rect {
				v = sra(v.Mul(kSqrt2V).Add(kSqrtRnd), kSqrtSh)
			}
			v.StoreArray(&tmp)
			for l := range n {
				coeffs[(r0+l)*tw+c] = tmp[l]
			}
		}
	}
}
