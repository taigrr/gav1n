package itx

import (
	"github.com/taigrr/gav1n/internal/spec"
)

// refState is a literal transcription of the spec inverse transform
// (section 7.13) and the reconstruct step 3 (section 7.12.3). It uses
// unbounded (int64) arithmetic like the specification and records whether
// any bitstream-conformance range requirement was violated, so randomized
// tests can restrict comparisons to conformant inputs.
type refState struct {
	T        [64]int64
	violated bool
}

func refRound2(x int64, n int) int64 {
	if n == 0 {
		return x
	}
	return (x + (1 << (n - 1))) >> n
}

func refClip3(lo, hi, x int64) int64 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func (s *refState) check(x int64, r int) {
	if x < -(1<<(r-1)) || x > (1<<(r-1))-1 {
		s.violated = true
	}
}

func refBrev(numBits int, x int) int {
	t := 0
	for i := 0; i < numBits; i++ {
		bit := (x >> i) & 1
		t += bit << (numBits - 1 - i)
	}
	return t
}

func refCos128(angle int) int64 {
	angle2 := angle & 255
	if angle2 >= 0 && angle2 <= 64 {
		return int64(spec.Cos128_Lookup[angle2])
	}
	if angle2 > 64 && angle2 <= 128 {
		return int64(spec.Cos128_Lookup[128-angle2]) * -1
	}
	if angle2 > 128 && angle2 <= 192 {
		return int64(spec.Cos128_Lookup[angle2-128]) * -1
	}
	return int64(spec.Cos128_Lookup[256-angle2])
}

func refSin128(angle int) int64 { return refCos128(angle - 64) }

func (s *refState) B(a, b, angle, flip, r int) {
	x := s.T[a]*refCos128(angle) - s.T[b]*refSin128(angle)
	y := s.T[a]*refSin128(angle) + s.T[b]*refCos128(angle)
	s.T[a] = refRound2(x, 12)
	s.T[b] = refRound2(y, 12)
	s.check(s.T[a], r)
	s.check(s.T[b], r)
	if flip == 1 {
		s.T[a], s.T[b] = s.T[b], s.T[a]
	}
}

func (s *refState) H(a, b, flip, r int) {
	if flip == 1 {
		a, b = b, a
	}
	x := s.T[a]
	y := s.T[b]
	s.T[a] = refClip3(-(1 << (r - 1)), (1<<(r-1))-1, x+y)
	s.T[b] = refClip3(-(1 << (r - 1)), (1<<(r-1))-1, x-y)
}

func (s *refState) dctPermutation(n int) {
	copyT := s.T
	for i := 0; i < 1<<n; i++ {
		s.T[i] = copyT[refBrev(n, i)]
	}
}

func cond(c bool) int {
	if c {
		return 1
	}
	return 0
}

func (s *refState) inverseDCT(n, r int) {
	s.dctPermutation(n)
	if n == 6 {
		for i := 0; i < 16; i++ {
			s.B(32+i, 63-i, 63-4*refBrev(4, i), 0, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 8; i++ {
			s.B(16+i, 31-i, 6+(refBrev(3, 7-i)<<3), 0, r)
		}
	}
	if n == 6 {
		for i := 0; i < 16; i++ {
			s.H(32+i*2, 33+i*2, i&1, r)
		}
	}
	if n >= 4 {
		for i := 0; i < 4; i++ {
			s.B(8+i, 15-i, 12+(refBrev(2, 3-i)<<4), 0, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 8; i++ {
			s.H(16+2*i, 17+2*i, i&1, r)
		}
	}
	if n == 6 {
		for i := 0; i < 4; i++ {
			for j := 0; j < 2; j++ {
				s.B(62-i*4-j, 33+i*4+j, 60-16*refBrev(2, i)+64*j, 1, r)
			}
		}
	}
	if n >= 3 {
		for i := 0; i < 2; i++ {
			s.B(4+i, 7-i, 56-32*i, 0, r)
		}
	}
	if n >= 4 {
		for i := 0; i < 4; i++ {
			s.H(8+2*i, 9+2*i, i&1, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 2; i++ {
			for j := 0; j < 2; j++ {
				s.B(30-4*i-j, 17+4*i+j, 24+(j<<6)+((1-i)<<5), 1, r)
			}
		}
	}
	if n == 6 {
		for i := 0; i < 8; i++ {
			for j := 0; j < 2; j++ {
				s.H(32+i*4+j, 35+i*4-j, i&1, r)
			}
		}
	}
	for i := 0; i < 2; i++ {
		s.B(2*i, 2*i+1, 32+16*i, 1-i, r)
	}
	if n >= 3 {
		for i := 0; i < 2; i++ {
			s.H(4+2*i, 5+2*i, i, r)
		}
	}
	if n >= 4 {
		for i := 0; i < 2; i++ {
			s.B(14-i, 9+i, 48+64*i, 1, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 4; i++ {
			for j := 0; j < 2; j++ {
				s.H(16+4*i+j, 19+4*i-j, i&1, r)
			}
		}
	}
	if n == 6 {
		for i := 0; i < 2; i++ {
			for j := 0; j < 4; j++ {
				s.B(61-i*8-j, 34+i*8+j, 56-i*32+(j>>1)*64, 1, r)
			}
		}
	}
	for i := 0; i < 2; i++ {
		s.H(i, 3-i, 0, r)
	}
	if n >= 3 {
		s.B(6, 5, 32, 1, r)
	}
	if n >= 4 {
		for i := 0; i < 2; i++ {
			for j := 0; j < 2; j++ {
				s.H(8+4*i+j, 11+4*i-j, i, r)
			}
		}
	}
	if n >= 5 {
		for i := 0; i < 4; i++ {
			s.B(29-i, 18+i, 48+(i>>1)*64, 1, r)
		}
	}
	if n == 6 {
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				s.H(32+8*i+j, 39+8*i-j, i&1, r)
			}
		}
	}
	if n >= 3 {
		for i := 0; i < 4; i++ {
			s.H(i, 7-i, 0, r)
		}
	}
	if n >= 4 {
		for i := 0; i < 2; i++ {
			s.B(13-i, 10+i, 32, 1, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 2; i++ {
			for j := 0; j < 4; j++ {
				s.H(16+i*8+j, 23+i*8-j, i, r)
			}
		}
	}
	if n == 6 {
		for i := 0; i < 8; i++ {
			a := 112
			if i < 4 {
				a = 48
			}
			s.B(59-i, 36+i, a, 1, r)
		}
	}
	if n >= 4 {
		for i := 0; i < 8; i++ {
			s.H(i, 15-i, 0, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 4; i++ {
			s.B(27-i, 20+i, 32, 1, r)
		}
	}
	if n == 6 {
		for i := 0; i < 8; i++ {
			s.H(32+i, 47-i, 0, r)
			s.H(48+i, 63-i, 1, r)
		}
	}
	if n >= 5 {
		for i := 0; i < 16; i++ {
			s.H(i, 31-i, 0, r)
		}
	}
	if n == 6 {
		for i := 0; i < 8; i++ {
			s.B(55-i, 40+i, 32, 1, r)
		}
	}
	if n == 6 {
		for i := 0; i < 32; i++ {
			s.H(i, 63-i, 0, r)
		}
	}
}

func (s *refState) adstInputPermutation(n int) {
	n0 := 1 << n
	copyT := s.T
	for i := 0; i < n0; i++ {
		idx := n0 - i - 1
		if i&1 != 0 {
			idx = i - 1
		}
		s.T[i] = copyT[idx]
	}
}

func (s *refState) adstOutputPermutation(n int) {
	n0 := 1 << n
	copyT := s.T
	for i := 0; i < n0; i++ {
		a := (i >> 3) & 1
		b := ((i >> 2) & 1) ^ ((i >> 3) & 1)
		c := ((i >> 1) & 1) ^ ((i >> 2) & 1)
		d := (i & 1) ^ ((i >> 1) & 1)
		idx := ((d << 3) | (c << 2) | (b << 1) | a) >> (4 - n)
		if i&1 != 0 {
			s.T[i] = -copyT[idx]
		} else {
			s.T[i] = copyT[idx]
		}
	}
}

func (st *refState) inverseADST4(r int) {
	var s [7]int64
	var x [4]int64
	T := &st.T
	s[0] = spec.SINPI_1_9 * T[0]
	s[1] = spec.SINPI_2_9 * T[0]
	s[2] = spec.SINPI_3_9 * T[1]
	s[3] = spec.SINPI_4_9 * T[2]
	s[4] = spec.SINPI_1_9 * T[2]
	s[5] = spec.SINPI_2_9 * T[3]
	s[6] = spec.SINPI_4_9 * T[3]
	for _, v := range s {
		st.check(v, r+12)
	}
	a7 := T[0] - T[2]
	st.check(a7, r+1)
	b7 := a7 + T[3]
	st.check(b7, r)

	s[0] = s[0] + s[3]
	s[1] = s[1] - s[4]
	s[3] = s[2]
	s[2] = spec.SINPI_3_9 * b7

	s[0] = s[0] + s[5]
	s[1] = s[1] - s[6]
	for _, v := range s {
		st.check(v, r+12)
	}

	x[0] = s[0] + s[3]
	x[1] = s[1] + s[3]
	x[2] = s[2]
	x[3] = s[0] + s[1]
	st.check(x[3], r+12)

	x[3] = x[3] - s[3]
	for _, v := range x {
		st.check(v, r+12)
	}

	T[0] = refRound2(x[0], 12)
	T[1] = refRound2(x[1], 12)
	T[2] = refRound2(x[2], 12)
	T[3] = refRound2(x[3], 12)
}

func (s *refState) inverseADST8(r int) {
	s.adstInputPermutation(3)
	for i := 0; i < 4; i++ {
		s.B(2*i, 2*i+1, 60-16*i, 1, r)
	}
	for i := 0; i < 4; i++ {
		s.H(i, 4+i, 0, r)
	}
	for i := 0; i < 2; i++ {
		s.B(4+3*i, 5+i, 48-32*i, 1, r)
	}
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			s.H(4*j+i, 2+4*j+i, 0, r)
		}
	}
	for i := 0; i < 2; i++ {
		s.B(2+4*i, 3+4*i, 32, 1, r)
	}
	s.adstOutputPermutation(3)
}

func (s *refState) inverseADST16(r int) {
	s.adstInputPermutation(4)
	for i := 0; i < 8; i++ {
		s.B(2*i, 2*i+1, 62-8*i, 1, r)
	}
	for i := 0; i < 8; i++ {
		s.H(i, 8+i, 0, r)
	}
	for i := 0; i < 2; i++ {
		s.B(8+2*i, 9+2*i, 56-32*i, 1, r)
		s.B(13+2*i, 12+2*i, 8+32*i, 1, r)
	}
	for i := 0; i < 4; i++ {
		for j := 0; j < 2; j++ {
			s.H(8*j+i, 4+8*j+i, 0, r)
		}
	}
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			s.B(4+8*j+3*i, 5+8*j+i, 48-32*i, 1, r)
		}
	}
	for i := 0; i < 2; i++ {
		for j := 0; j < 4; j++ {
			s.H(4*j+i, 2+4*j+i, 0, r)
		}
	}
	for i := 0; i < 4; i++ {
		s.B(2+4*i, 3+4*i, 32, 1, r)
	}
	s.adstOutputPermutation(4)
}

func (s *refState) inverseADST(n, r int) {
	switch n {
	case 2:
		s.inverseADST4(r)
	case 3:
		s.inverseADST8(r)
	default:
		s.inverseADST16(r)
	}
}

func (s *refState) inverseWHT(shift int) {
	T := &s.T
	a := T[0] >> shift
	c := T[1] >> shift
	d := T[2] >> shift
	b := T[3] >> shift
	a += c
	d -= b
	e := (a - d) >> 1
	b = e - b
	c = e - c
	a -= b
	d += c
	T[0] = a
	T[1] = b
	T[2] = c
	T[3] = d
}

func (s *refState) inverseIdentity(n int) {
	for i := 0; i < 1<<n; i++ {
		switch n {
		case 2:
			s.T[i] = refRound2(s.T[i]*5793, 12)
		case 3:
			s.T[i] = s.T[i] * 2
		case 4:
			s.T[i] = refRound2(s.T[i]*11586, 12)
		default:
			s.T[i] = s.T[i] * 4
		}
	}
}

func in(v int, set ...int) bool {
	for _, x := range set {
		if v == x {
			return true
		}
	}
	return false
}

// ref2D is the 2D inverse transform block process. dequant is indexed
// [i][j] with i < 64 rows and j < 64 columns (only i, j < 32 are read).
func (s *refState) ref2D(dequant *[64][64]int64, txSz, planeTxType int, lossless bool, bitDepth int) [64][64]int64 {
	var residual [64][64]int64
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w := 1 << log2W
	h := 1 << log2H
	rowShift := int(spec.Transform_Row_Shift[txSz])
	colShift := 4
	if lossless {
		rowShift, colShift = 0, 0
	}
	rowClampRange := bitDepth + 8
	colClampRange := max(bitDepth+6, 16)
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			if i < 32 && j < 32 {
				s.T[j] = dequant[i][j]
			} else {
				s.T[j] = 0
			}
		}
		if log2W-log2H == 1 || log2H-log2W == 1 {
			for j := 0; j < w; j++ {
				s.T[j] = refRound2(s.T[j]*2896, 12)
			}
		}
		switch {
		case lossless:
			s.inverseWHT(2)
		case in(planeTxType, spec.DCT_DCT, spec.ADST_DCT, spec.FLIPADST_DCT, spec.H_DCT):
			s.inverseDCT(log2W, rowClampRange)
		case in(planeTxType, spec.DCT_ADST, spec.ADST_ADST, spec.DCT_FLIPADST, spec.FLIPADST_FLIPADST,
			spec.ADST_FLIPADST, spec.FLIPADST_ADST, spec.H_ADST, spec.H_FLIPADST):
			s.inverseADST(log2W, rowClampRange)
		default:
			s.inverseIdentity(log2W)
		}
		for j := 0; j < w; j++ {
			residual[i][j] = refRound2(s.T[j], rowShift)
		}
	}
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			residual[i][j] = refClip3(-(1 << (colClampRange - 1)), (1<<(colClampRange-1))-1, residual[i][j])
		}
	}
	for j := 0; j < w; j++ {
		for i := 0; i < h; i++ {
			s.T[i] = residual[i][j]
		}
		switch {
		case lossless:
			s.inverseWHT(0)
		case in(planeTxType, spec.DCT_DCT, spec.DCT_ADST, spec.DCT_FLIPADST, spec.V_DCT):
			s.inverseDCT(log2H, colClampRange)
		case in(planeTxType, spec.ADST_DCT, spec.ADST_ADST, spec.FLIPADST_DCT, spec.FLIPADST_FLIPADST,
			spec.ADST_FLIPADST, spec.FLIPADST_ADST, spec.V_ADST, spec.V_FLIPADST):
			s.inverseADST(log2H, colClampRange)
		default:
			s.inverseIdentity(log2H)
		}
		for i := 0; i < h; i++ {
			residual[i][j] = refRound2(s.T[i], colShift)
		}
	}
	return residual
}

// refReconstruct performs steps 2 and 3 of the reconstruct process on frame
// (row-major, given stride). It reports whether the input violated a
// conformance requirement.
func refReconstruct(frame []int, stride int, dequant *[64][64]int64, txSz, planeTxType int, lossless bool, bitDepth int) bool {
	var s refState
	residual := s.ref2D(dequant, txSz, planeTxType, lossless, bitDepth)
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	flipUD := in(planeTxType, spec.FLIPADST_DCT, spec.FLIPADST_ADST, spec.V_FLIPADST, spec.FLIPADST_FLIPADST)
	flipLR := in(planeTxType, spec.DCT_FLIPADST, spec.ADST_FLIPADST, spec.H_FLIPADST, spec.FLIPADST_FLIPADST)
	maxV := int64(1)<<bitDepth - 1
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			xx, yy := j, i
			if flipLR {
				xx = w - j - 1
			}
			if flipUD {
				yy = h - i - 1
			}
			p := &frame[yy*stride+xx]
			*p = int(refClip3(0, maxV, int64(*p)+residual[i][j]))
		}
	}
	return s.violated
}
