//go:build goexperiment.simd && (amd64 || arm64)

package fdct

import "github.com/taigrr/gav1n/internal/spec"

var simdEnabled = useSIMD()

func run1DV(kind, log2n int, t *[64]vec, c *[64]int32, bit uint64) {
	switch kind<<3 | log2n {
	case kindDCT<<3 | 2:
		fdct4V(t, c, bit)
	case kindDCT<<3 | 3:
		fdct8V(t, c, bit)
	case kindDCT<<3 | 4:
		fdct16V(t, c, bit)
	case kindDCT<<3 | 5:
		fdct32V(t, c, bit)
	case kindDCT<<3 | 6:
		fdct64V(t, c, bit)
	case kindADST<<3 | 2:
		fadst4V(t, c, bit)
	case kindADST<<3 | 3:
		fadst8V(t, c, bit)
	case kindADST<<3 | 4:
		fadst16V(t, c, bit)
	case kindIdentity<<3 | 2:
		fidentity4V(t, c, bit)
	case kindIdentity<<3 | 3:
		fidentity8V(t, c, bit)
	case kindIdentity<<3 | 4:
		fidentity16V(t, c, bit)
	case kindIdentity<<3 | 5:
		fidentity32V(t, c, bit)
	default:
		panic("fdct: invalid transform")
	}
}

func fadst4V(t *[64]vec, _ *[64]int32, bit uint64) {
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

func fidentity4V(t *[64]vec, _ *[64]int32, _ uint64) {
	k, rnd := broadcast(newSqrt2), broadcast(1<<(newSqrt2Bits-1))
	for i := range 4 {
		t[i] = t[i].Mul(k).Add(rnd).ShiftAllRight(newSqrt2Bits)
	}
}

func fidentity8V(t *[64]vec, _ *[64]int32, _ uint64) {
	for i := range 8 {
		t[i] = t[i].ShiftAllLeft(1)
	}
}

func fidentity16V(t *[64]vec, _ *[64]int32, _ uint64) {
	k, rnd := broadcast(2*newSqrt2), broadcast(1<<(newSqrt2Bits-1))
	for i := range 16 {
		t[i] = t[i].Mul(k).Add(rnd).ShiftAllRight(newSqrt2Bits)
	}
}

func fidentity32V(t *[64]vec, _ *[64]int32, _ uint64) {
	for i := range 32 {
		t[i] = t[i].ShiftAllLeft(2)
	}
}

// forward2DSIMD is the vectorized forward2D: the column pass transforms
// lanes columns at once (lane = column), the row pass lanes rows at once
// (lane = row). It uses wrapping 32-bit lanes like libaom's SIMD paths,
// which is exact for residuals up to 10-bit; 12-bit uses the scalar path.
func forward2DSIMD(buf, coeffs []int32, residual []int16, stride, txSz, txType, bitDepth int) bool {
	if !simdEnabled || bitDepth > 10 {
		return false
	}
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	tw, th := min(w, 32), min(h, 32)
	sh := &fwdShift[txSz]
	cosCol := uint64(fwdCosBitCol[log2W-2][log2H-2])
	cosRow := uint64(fwdCosBitRow[log2W-2][log2H-2])
	ck, rk := colKind(txType), rowKind(txType)
	cc := &cospiData[cosCol-cosBitMin]
	cr := &cospiData[cosRow-cosBitMin]
	flipUD, flipLR := flips(txType)
	s0 := uint64(sh[0])
	s1 := uint64(-sh[1])
	s2 := uint64(-sh[2])
	rect := log2W-log2H == 1 || log2H-log2W == 1

	buf = buf[:w*h]
	var t [64]vec
	var tmp [lanes]int32
	_ = residual[(h-1)*stride+w-1]
	r1 := broadcast(int32(1) << s1 >> 1)
	for c0 := 0; c0 < w; c0 += lanes {
		n := min(lanes, w-c0)
		for r := range h {
			sr := r
			if flipUD {
				sr = h - 1 - r
			}
			row := residual[sr*stride : sr*stride+w]
			if flipLR {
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
		run1DV(ck, log2H, &t, cc, cosCol)
		for r := range h {
			v := t[r]
			if s1 > 0 {
				v = v.Add(r1).ShiftAllRight(s1)
			}
			if n == lanes {
				v.Store(buf[r*w+c0:])
			} else {
				v.StoreArray(&tmp)
				copy(buf[r*w+c0:r*w+w], tmp[:n])
			}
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
		run1DV(rk, log2W, &t, cr, cosRow)
		for c := range tw {
			v := t[c]
			if s2 > 0 {
				v = v.Add(r2).ShiftAllRight(s2)
			}
			if rect {
				v = v.Mul(kSqrt2).Add(kRnd).ShiftAllRight(newSqrt2Bits)
			}
			v.StoreArray(&tmp)
			for l := range n {
				coeffs[(r0+l)*tw+c] = tmp[l]
			}
		}
	}
	return true
}
