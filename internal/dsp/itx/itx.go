package itx

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

const (
	kindDCT = iota
	kindADST
	kindIdentity
)

// rowKind returns the 1D transform applied to rows (horizontal) for txType.
func rowKind(txType int) int {
	switch txType {
	case spec.DCT_DCT, spec.ADST_DCT, spec.FLIPADST_DCT, spec.H_DCT:
		return kindDCT
	case spec.DCT_ADST, spec.ADST_ADST, spec.DCT_FLIPADST, spec.FLIPADST_FLIPADST,
		spec.ADST_FLIPADST, spec.FLIPADST_ADST, spec.H_ADST, spec.H_FLIPADST:
		return kindADST
	}
	return kindIdentity
}

// colKind returns the 1D transform applied to columns (vertical) for txType.
func colKind(txType int) int {
	switch txType {
	case spec.DCT_DCT, spec.DCT_ADST, spec.DCT_FLIPADST, spec.V_DCT:
		return kindDCT
	case spec.ADST_DCT, spec.ADST_ADST, spec.FLIPADST_DCT, spec.FLIPADST_FLIPADST,
		spec.ADST_FLIPADST, spec.FLIPADST_ADST, spec.V_ADST, spec.V_FLIPADST:
		return kindADST
	}
	return kindIdentity
}

func flips(txType int) (flipUD, flipLR bool) {
	switch txType {
	case spec.FLIPADST_DCT, spec.FLIPADST_ADST, spec.V_FLIPADST:
		flipUD = true
	case spec.DCT_FLIPADST, spec.ADST_FLIPADST, spec.H_FLIPADST:
		flipLR = true
	case spec.FLIPADST_FLIPADST:
		flipUD, flipLR = true, true
	}
	return
}

// Valid reports whether txType is defined for txSz, i.e. every 1D transform
// it requires exists (ADST up to 16 points, identity up to 32 points).
func Valid(txSz, txType int) bool {
	ok := func(kind, log2n int) bool {
		switch kind {
		case kindADST:
			return log2n <= 4
		case kindIdentity:
			return log2n <= 5
		}
		return true
	}
	return ok(rowKind(txType), int(spec.Tx_Width_Log2[txSz])) &&
		ok(colKind(txType), int(spec.Tx_Height_Log2[txSz]))
}

// InvTxfmAdd inverse transforms the coefficients of one transform block and
// adds the residual to dst with clipping to bitDepth (Clip1), honouring the
// flipUD/flipLR of txType. See the package documentation for the coefficient
// layout; coeffs is zeroed on return.
//
// eob is the end of block (number of coefficients in scan order up to and
// including the last nonzero one); eob == 0 means no residual and eob == 1
// means only the DC coefficient may be nonzero. When lossless is set the
// block must be TX_4X4 and the Walsh-Hadamard transform is used.
func InvTxfmAdd[P pixel.Pixel](dst []P, stride int, coeffs []int32, txSz, txType, eob int, lossless bool, bitDepth int) {
	if eob <= 0 {
		return
	}
	if lossless {
		var res [16]int32
		inverseWHT(&res, coeffs, bitDepth)
		flipUD, flipLR := flips(txType)
		addResidual(dst, stride, res[:], 4, 4, flipUD, flipLR, bitDepth)
		return
	}
	if eob == 1 && txType == spec.DCT_DCT {
		dcOnly(dst, stride, coeffs, txSz, bitDepth)
		return
	}
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	flipUD, flipLR := flips(txType)
	switch n := w * h; {
	case n <= 64:
		var res [64]int32
		inverse2D(res[:n], coeffs, txSz, txType, bitDepth)
		addResidual(dst, stride, res[:n], w, h, flipUD, flipLR, bitDepth)
	case n <= 256:
		var res [256]int32
		inverse2D(res[:n], coeffs, txSz, txType, bitDepth)
		addResidual(dst, stride, res[:n], w, h, flipUD, flipLR, bitDepth)
	case n <= 1024:
		var res [1024]int32
		inverse2D(res[:n], coeffs, txSz, txType, bitDepth)
		addResidual(dst, stride, res[:n], w, h, flipUD, flipLR, bitDepth)
	default:
		var res [4096]int32
		inverse2D(res[:n], coeffs, txSz, txType, bitDepth)
		addResidual(dst, stride, res[:n], w, h, flipUD, flipLR, bitDepth)
	}
}

func round2(x int, n uint) int {
	return (x + (1 << n >> 1)) >> n
}

// dcOnly handles DCT_DCT blocks where only Dequant[0][0] is nonzero: every
// butterfly then only propagates the DC term, so the residual is constant.
func dcOnly[P pixel.Pixel](dst []P, stride int, coeffs []int32, txSz, bitDepth int) {
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	dc := int(coeffs[0])
	coeffs[0] = 0
	if log2W-log2H == 1 || log2H-log2W == 1 {
		dc = round2(dc*2896, 12)
	}
	rmax := 1<<(bitDepth+7) - 1
	cr := max(bitDepth+6, 16)
	cmax := 1<<(cr-1) - 1
	dc = min(max(round2(dc*2896, 12), -rmax-1), rmax)
	dc = min(max(round2(dc, uint(spec.Transform_Row_Shift[txSz])), -cmax-1), cmax)
	dc = min(max(round2(dc*2896, 12), -cmax-1), cmax)
	dc = round2(dc, 4)
	if dc == 0 {
		return
	}
	if dcAddSIMD(dst, stride, w, h, dc, bitDepth) {
		return
	}
	pmax := 1<<bitDepth - 1
	for y := range h {
		row := dst[y*stride : y*stride+w]
		for x := range row {
			row[x] = P(min(max(int(row[x])+dc, 0), pmax))
		}
	}
}

func addResidual[P pixel.Pixel](dst []P, stride int, res []int32, w, h int, flipUD, flipLR bool, bitDepth int) {
	if !flipLR && addResidualSIMD(dst, stride, res, w, h, flipUD, bitDepth) {
		return
	}
	pmax := 1<<bitDepth - 1
	for i := range h {
		yy := i
		if flipUD {
			yy = h - 1 - i
		}
		row := dst[yy*stride : yy*stride+w]
		r := res[i*w : i*w+w]
		if flipLR {
			for j, v := range r {
				p := &row[w-1-j]
				*p = P(min(max(int(*p)+int(v), 0), pmax))
			}
			continue
		}
		for j, v := range r {
			row[j] = P(min(max(int(row[j])+int(v), 0), pmax))
		}
	}
}

func inverseWHT(res *[16]int32, coeffs []int32, bitDepth int) {
	cmax := 1<<(max(bitDepth+6, 16)-1) - 1
	var tmp [16]int
	for i := range 4 {
		a := int(coeffs[i*4]) >> 2
		c := int(coeffs[i*4+1]) >> 2
		d := int(coeffs[i*4+2]) >> 2
		b := int(coeffs[i*4+3]) >> 2
		a += c
		d -= b
		e := (a - d) >> 1
		b = e - b
		c = e - c
		a -= b
		d += c
		tmp[i*4], tmp[i*4+1], tmp[i*4+2], tmp[i*4+3] = a, b, c, d
	}
	clear(coeffs[:16])
	for j := range 4 {
		a := min(max(tmp[j], -cmax-1), cmax)
		c := min(max(tmp[4+j], -cmax-1), cmax)
		d := min(max(tmp[8+j], -cmax-1), cmax)
		b := min(max(tmp[12+j], -cmax-1), cmax)
		a += c
		d -= b
		e := (a - d) >> 1
		b = e - b
		c = e - c
		a -= b
		d += c
		res[j], res[4+j], res[8+j], res[12+j] = int32(a), int32(b), int32(c), int32(d)
	}
}

// inverse2D runs the 2D inverse transform, writing Residual[i][j] to
// res[i*w+j] (res must be zeroed on entry).
func inverse2D(res []int32, coeffs []int32, txSz, txType, bitDepth int) {
	rk, ck := rowKind(txType), colKind(txType)
	if inverse2DSIMD(res, coeffs, txSz, rk, ck, bitDepth) {
		return
	}
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	tw, th := min(w, 32), min(h, 32)
	rowShift := uint(spec.Transform_Row_Shift[txSz])
	// Kernels are called through runKernel (a switch of direct calls)
	// rather than the kernels function table: an indirect call makes the
	// scratch array escape to the heap on every invocation.
	rmax := 1<<(bitDepth+7) - 1
	cr := max(bitDepth+6, 16)
	cmax := 1<<(cr-1) - 1
	rect := log2W-log2H == 1 || log2H-log2W == 1

	var t [64]int
	for i := range th {
		row := coeffs[i*tw : i*tw+tw]
		nz := false
		for _, v := range row {
			if v != 0 {
				nz = true
				break
			}
		}
		if !nz {
			continue
		}
		if rect {
			for j, v := range row {
				t[j] = round2(int(v)*2896, 12)
			}
		} else {
			for j, v := range row {
				t[j] = int(v)
			}
		}
		clear(row)
		clear(t[tw:w])
		runKernel(rk, log2W, &t, -rmax-1, rmax)
		out := res[i*w : i*w+w]
		for j := range out {
			out[j] = int32(min(max(round2(t[j], rowShift), -cmax-1), cmax))
		}
	}
	for j := range w {
		for i := range h {
			t[i] = int(res[i*w+j])
		}
		runKernel(ck, log2H, &t, -cmax-1, cmax)
		for i := range h {
			res[i*w+j] = int32(round2(t[i], 4))
		}
	}
}

// runKernel invokes kernels[kind][log2] with direct calls so that t does not
// escape.
func runKernel(kind, log2 int, t *[64]int, lo, hi int) {
	switch kind {
	case 0:
		switch log2 {
		case 2:
			dct4(t, lo, hi)
		case 3:
			dct8(t, lo, hi)
		case 4:
			dct16(t, lo, hi)
		case 5:
			dct32(t, lo, hi)
		default:
			dct64(t, lo, hi)
		}
	case 1:
		switch log2 {
		case 2:
			adst4(t, lo, hi)
		case 3:
			adst8(t, lo, hi)
		default:
			adst16(t, lo, hi)
		}
	default:
		switch log2 {
		case 2:
			identity4(t, lo, hi)
		case 3:
			identity8(t, lo, hi)
		case 4:
			identity16(t, lo, hi)
		default:
			identity32(t, lo, hi)
		}
	}
}
