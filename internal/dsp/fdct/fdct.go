package fdct

import "github.com/taigrr/gav1n/internal/spec"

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

// flips mirrors libaom get_flip_cfg.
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

// fwdShift is libaom av1_fwd_txfm_shift_ls, indexed by TX_* size.
var fwdShift = [spec.TX_SIZES_ALL][3]int8{
	{2, 0, 0}, {2, -1, 0}, {2, -2, 0}, {2, -4, 0}, {0, -2, -2},
	{2, -1, 0}, {2, -1, 0}, {2, -2, 0}, {2, -2, 0}, {2, -4, 0},
	{2, -4, 0}, {0, -2, -2}, {2, -4, -2}, {2, -1, 0}, {2, -1, 0},
	{2, -2, 0}, {2, -2, 0}, {0, -2, 0}, {2, -4, 0},
}

// fwdCosBitCol and fwdCosBitRow are av1_fwd_cos_bit_col/row [txw_idx][txh_idx].
var fwdCosBitCol = [5][5]int8{
	{13, 13, 13, 0, 0},
	{13, 13, 13, 12, 0},
	{13, 13, 13, 12, 13},
	{0, 13, 13, 12, 13},
	{0, 0, 13, 12, 13},
}

var fwdCosBitRow = [5][5]int8{
	{13, 13, 12, 0, 0},
	{13, 13, 13, 12, 0},
	{13, 13, 12, 13, 12},
	{0, 12, 13, 12, 11},
	{0, 0, 12, 11, 10},
}

const (
	newSqrt2     = 5793
	newSqrt2Bits = 12
	cosBitMin    = 10
)

var cospiData = [4][64]int32{
	{1024, 1024, 1023, 1021, 1019, 1016, 1013, 1009, 1004, 999, 993, 987, 980,
		972, 964, 955, 946, 936, 926, 915, 903, 891, 878, 865, 851, 837,
		822, 807, 792, 775, 759, 742, 724, 706, 688, 669, 650, 630, 610,
		590, 569, 548, 526, 505, 483, 460, 438, 415, 392, 369, 345, 321,
		297, 273, 249, 224, 200, 175, 150, 125, 100, 75, 50, 25},
	{2048, 2047, 2046, 2042, 2038, 2033, 2026, 2018, 2009, 1998, 1987,
		1974, 1960, 1945, 1928, 1911, 1892, 1872, 1851, 1829, 1806, 1782,
		1757, 1730, 1703, 1674, 1645, 1615, 1583, 1551, 1517, 1483, 1448,
		1412, 1375, 1338, 1299, 1260, 1220, 1179, 1138, 1096, 1053, 1009,
		965, 921, 876, 830, 784, 737, 690, 642, 595, 546, 498,
		449, 400, 350, 301, 251, 201, 151, 100, 50},
	{4096, 4095, 4091, 4085, 4076, 4065, 4052, 4036, 4017, 3996, 3973,
		3948, 3920, 3889, 3857, 3822, 3784, 3745, 3703, 3659, 3612, 3564,
		3513, 3461, 3406, 3349, 3290, 3229, 3166, 3102, 3035, 2967, 2896,
		2824, 2751, 2675, 2598, 2520, 2440, 2359, 2276, 2191, 2106, 2019,
		1931, 1842, 1751, 1660, 1567, 1474, 1380, 1285, 1189, 1092, 995,
		897, 799, 700, 601, 501, 401, 301, 201, 101},
	{8192, 8190, 8182, 8170, 8153, 8130, 8103, 8071, 8035, 7993, 7946,
		7895, 7839, 7779, 7713, 7643, 7568, 7489, 7405, 7317, 7225, 7128,
		7027, 6921, 6811, 6698, 6580, 6458, 6333, 6203, 6070, 5933, 5793,
		5649, 5501, 5351, 5197, 5040, 4880, 4717, 4551, 4383, 4212, 4038,
		3862, 3683, 3503, 3320, 3135, 2948, 2760, 2570, 2378, 2185, 1990,
		1795, 1598, 1401, 1202, 1003, 803, 603, 402, 201},
}

var sinpiData = [4][5]int32{
	{0, 330, 621, 836, 951},
	{0, 660, 1241, 1672, 1901},
	{0, 1321, 2482, 3344, 3803},
	{0, 2642, 4964, 6689, 7606},
}

// halfBtf is libaom half_btf: the products wrap in 32 bits, the sum and
// rounding are 64-bit.
func halfBtf(w0, in0, w1, in1 int32, bit uint) int32 {
	return int32((int64(w0*in0) + int64(w1*in1) + int64(1)<<(bit-1)) >> bit)
}

func roundShift(v int64, bit uint) int32 {
	return int32((v + int64(1)<<(bit-1)) >> bit)
}

// shiftUp is av1_round_shift_array with a negative bit (saturating multiply).
func shiftUp(v int32, s uint) int32 {
	x := int64(v) << s
	return int32(min(max(x, -1<<31), 1<<31-1))
}

func fadst4(t *[4]int32, _ *[64]int32, bit uint) {
	sinpi := &sinpiData[bit-cosBitMin]
	x0, x1, x2, x3 := t[0], t[1], t[2], t[3]
	if x0|x1|x2|x3 == 0 {
		t[0], t[1], t[2], t[3] = 0, 0, 0, 0
		return
	}
	s0 := sinpi[1] * x0
	s1 := sinpi[4] * x0
	s2 := sinpi[2] * x1
	s3 := sinpi[1] * x1
	s4 := sinpi[3] * x2
	s5 := sinpi[4] * x3
	s6 := sinpi[2] * x3
	s7 := x0 + x1 - x3
	x0 = s0 + s2
	x1 = sinpi[3] * s7
	x2 = s1 - s3
	x3 = s4
	x0 += s5
	x2 += s6
	s0 = x0 + x3
	s1 = x1
	s2 = x2 - x3
	s3 = x2 - x0 + x3
	t[0] = roundShift(int64(s0), bit)
	t[1] = roundShift(int64(s1), bit)
	t[2] = roundShift(int64(s2), bit)
	t[3] = roundShift(int64(s3), bit)
}

func fidentity4(t *[4]int32, _ *[64]int32, _ uint) {
	for i := range 4 {
		t[i] = roundShift(int64(t[i])*newSqrt2, newSqrt2Bits)
	}
}

func fidentity8(t *[8]int32, _ *[64]int32, _ uint) {
	for i := range 8 {
		t[i] *= 2
	}
}

func fidentity16(t *[16]int32, _ *[64]int32, _ uint) {
	for i := range 16 {
		t[i] = roundShift(int64(t[i])*2*newSqrt2, newSqrt2Bits)
	}
}

func fidentity32(t *[32]int32, _ *[64]int32, _ uint) {
	for i := range 32 {
		t[i] *= 4
	}
}

// run1D applies the 1D transform kind of 2^log2n points to t in place.
// 64-point DCTs only produce their first 32 outputs.
func run1D(kind, log2n int, t []int32, c *[64]int32, bit uint) {
	switch kind<<3 | log2n {
	case kindDCT<<3 | 2:
		fdct4((*[4]int32)(t), c, bit)
	case kindDCT<<3 | 3:
		fdct8((*[8]int32)(t), c, bit)
	case kindDCT<<3 | 4:
		fdct16((*[16]int32)(t), c, bit)
	case kindDCT<<3 | 5:
		fdct32((*[32]int32)(t), c, bit)
	case kindDCT<<3 | 6:
		fdct64((*[64]int32)(t), c, bit)
	case kindADST<<3 | 2:
		fadst4((*[4]int32)(t), c, bit)
	case kindADST<<3 | 3:
		fadst8((*[8]int32)(t), c, bit)
	case kindADST<<3 | 4:
		fadst16((*[16]int32)(t), c, bit)
	case kindIdentity<<3 | 2:
		fidentity4((*[4]int32)(t), c, bit)
	case kindIdentity<<3 | 3:
		fidentity8((*[8]int32)(t), c, bit)
	case kindIdentity<<3 | 4:
		fidentity16((*[16]int32)(t), c, bit)
	case kindIdentity<<3 | 5:
		fidentity32((*[32]int32)(t), c, bit)
	default:
		panic("fdct: invalid transform")
	}
}

// Forward transforms the residual (row-major, stride in elements) of one
// transform block of size txSz and type txType, bit-exactly as libaom's
// av1_fwd_txfm2d_c. The output is laid out as itx.InvTxfmAdd consumes it:
// coeffs[i*tw+j] is row i (vertical frequency), column j, with
// tw = min(32, w) and th = min(32, h); the zeroed high half of 64-point
// transforms is not stored. Coefficients are at libaom's pre-quantization
// scale. Only the tw*th first entries of coeffs are written.
func Forward(coeffs []int32, residual []int16, stride int, txSz, txType, bitDepth int) {
	switch n := int(spec.Tx_Width[txSz]) * min(int(spec.Tx_Height[txSz]), 32); {
	case n <= 16:
		var buf [16]int32
		forwardBuf(buf[:], coeffs, residual, stride, txSz, txType, bitDepth)
	case n <= 64:
		var buf [64]int32
		forwardBuf(buf[:], coeffs, residual, stride, txSz, txType, bitDepth)
	case n <= 256:
		var buf [256]int32
		forwardBuf(buf[:], coeffs, residual, stride, txSz, txType, bitDepth)
	case n <= 1024:
		var buf [1024]int32
		forwardBuf(buf[:], coeffs, residual, stride, txSz, txType, bitDepth)
	default:
		var buf [2048]int32
		forwardBuf(buf[:], coeffs, residual, stride, txSz, txType, bitDepth)
	}
}

func forwardBuf(buf, coeffs []int32, residual []int16, stride int, txSz, txType, bitDepth int) {
	if forward2DSIMD(buf, coeffs, residual, stride, txSz, txType, bitDepth) {
		return
	}
	forward2D(buf, coeffs, residual, stride, txSz, txType)
}

// forward2D is fwd_txfm2d_c; buf is w*h scratch.
func forward2D(buf, coeffs []int32, residual []int16, stride int, txSz, txType int) {
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	tw, th := min(w, 32), min(h, 32)
	sh := &fwdShift[txSz]
	cosCol := uint(fwdCosBitCol[log2W-2][log2H-2])
	cosRow := uint(fwdCosBitRow[log2W-2][log2H-2])
	ck, rk := colKind(txType), rowKind(txType)
	cc := &cospiData[cosCol-cosBitMin]
	cr := &cospiData[cosRow-cosBitMin]
	flipUD, flipLR := flips(txType)
	s0 := uint(sh[0])
	s1 := uint(-sh[1])
	s2 := uint(-sh[2])
	rect := log2W-log2H == 1 || log2H-log2W == 1

	buf = buf[:w*th]
	var t [64]int32
	_ = residual[(h-1)*stride+w-1]
	for c := range w {
		sc := c
		if flipLR {
			sc = w - 1 - c
		}
		for r := range h {
			sr := r
			if flipUD {
				sr = h - 1 - r
			}
			t[r] = shiftUp(int32(residual[sr*stride+sc]), s0)
		}
		run1D(ck, log2H, t[:], cc, cosCol)
		if s1 > 0 {
			for r := range th {
				t[r] = roundShift(int64(t[r]), s1)
			}
		}
		for r := range th {
			buf[r*w+c] = t[r]
		}
	}
	_ = coeffs[th*tw-1]
	for r := range th {
		copy(t[:w], buf[r*w:r*w+w])
		run1D(rk, log2W, t[:], cr, cosRow)
		out := coeffs[r*tw : r*tw+tw]
		for c := range tw {
			v := t[c]
			if s2 > 0 {
				v = roundShift(int64(v), s2)
			}
			if rect {
				v = roundShift(int64(v)*newSqrt2, newSqrt2Bits)
			}
			out[c] = v
		}
	}
}

// ForwardWHT is the 4x4 Walsh-Hadamard transform of the lossless mode
// (libaom av1_fwht4x4_c), including its UNIT_QUANT_FACTOR scaling, with
// output in the same layout as Forward.
func ForwardWHT(coeffs []int32, residual []int16, stride int) {
	var tmp [16]int64
	_ = residual[3*stride+3]
	for i := range 4 {
		a1 := int64(residual[i])
		b1 := int64(residual[stride+i])
		c1 := int64(residual[2*stride+i])
		d1 := int64(residual[3*stride+i])
		a1 += b1
		d1 -= c1
		e1 := (a1 - d1) >> 1
		b1 = e1 - b1
		c1 = e1 - c1
		a1 -= c1
		d1 += b1
		tmp[i*4+0] = int64(int32(a1))
		tmp[i*4+1] = int64(int32(c1))
		tmp[i*4+2] = int64(int32(d1))
		tmp[i*4+3] = int64(int32(b1))
	}
	_ = coeffs[15]
	for k := range 4 {
		a1 := tmp[0*4+k]
		b1 := tmp[1*4+k]
		c1 := tmp[2*4+k]
		d1 := tmp[3*4+k]
		a1 += b1
		d1 -= c1
		e1 := (a1 - d1) >> 1
		b1 = e1 - b1
		c1 = e1 - c1
		a1 -= c1
		d1 += b1
		coeffs[k*4+0] = int32(a1 * unitQuantFactor)
		coeffs[k*4+1] = int32(c1 * unitQuantFactor)
		coeffs[k*4+2] = int32(d1 * unitQuantFactor)
		coeffs[k*4+3] = int32(b1 * unitQuantFactor)
	}
}

const unitQuantFactor = 4
