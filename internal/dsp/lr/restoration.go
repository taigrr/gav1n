package lr

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Pad is the number of border samples required around a restoration block
// in the source buffer (see package documentation).
const Pad = 3

// Scratch holds reusable intermediate buffers for the restoration filters.
// The zero value is ready to use.
type Scratch struct {
	row    []int32
	inter  []int32
	a, b   []int32
	f0     []int32
	f1     []int32
	sum    []int32
	sq     []int32
	hs, hq []int32
	z      []int32
	rows   []int32
}

func grow(s []int32, n int) []int32 {
	if cap(s) < n {
		return make([]int32, n)
	}
	return s[:n]
}

// SourceFrame describes the inputs to the get source sample process.
type SourceFrame[P pixel.Pixel] struct {
	Cdef         []P // UpscaledCdefFrame plane
	CdefStride   int
	Cur          []P // UpscaledCurrFrame plane (deblocked, pre-CDEF)
	CurStride    int
	PlaneEndX    int
	PlaneEndY    int
	StripeStartY int
	StripeEndY   int
}

// BuildSource fills dst (stride dstStride, (w+6) x (h+6) samples) with the
// get source sample values for the w x h block at (x, y).
func BuildSource[P pixel.Pixel](dst []P, dstStride int, f *SourceFrame[P], x, y, w, h int) {
	for r := 0; r < h+2*Pad; r++ {
		sy := min(max(y+r-Pad, 0), f.PlaneEndY)
		var row []P
		switch {
		case sy < f.StripeStartY:
			sy = max(f.StripeStartY-2, sy)
			row = f.Cur[sy*f.CurStride:]
		case sy > f.StripeEndY:
			sy = min(f.StripeEndY+2, sy)
			row = f.Cur[sy*f.CurStride:]
		default:
			row = f.Cdef[sy*f.CdefStride:]
		}
		d := dst[r*dstStride : r*dstStride+w+2*Pad]
		x0 := x - Pad
		if x0 >= 0 && x0+len(d)-1 <= f.PlaneEndX {
			copy(d, row[x0:])
			continue
		}
		for c := range d {
			d[c] = row[min(max(x0+c, 0), f.PlaneEndX)]
		}
	}
}

// WienerTaps expands three coded Wiener coefficients into the 7-tap filter
// (spec 7.17.5).
func WienerTaps(coeff [3]int) (f [7]int32) {
	f[3] = 128
	for i, c := range coeff {
		f[i] = int32(c)
		f[6-i] = int32(c)
		f[3] -= 2 * int32(c)
	}
	return
}

// Wiener applies the Wiener filter (spec 7.17.4) to a w x h block. vCoeff
// and hCoeff are LrWiener[plane][unitRow][unitCol][0] and [1].
func Wiener[P pixel.Pixel](dst []P, dstStride int, src []P, srcStride int, w, h int,
	vCoeff, hCoeff [3]int, bitDepth int, s *Scratch) {
	round0, round1 := 3, 11
	if bitDepth == 12 {
		round0, round1 = 5, 9
	}
	hf := WienerTaps(hCoeff)
	vf := WienerTaps(vCoeff)
	offset := int32(1) << uint(bitDepth+spec.FILTER_BITS-round0-1)
	limit := int32(1)<<uint(bitDepth+1+spec.FILTER_BITS-round0) - 1
	s.row = grow(s.row, w+2*Pad)
	s.inter = grow(s.inter, w*(h+6))
	row, inter := s.row, s.inter
	for r := 0; r < h+6; r++ {
		sr := src[r*srcStride : r*srcStride+w+2*Pad]
		for i, v := range sr {
			row[i] = int32(v)
		}
		wienerH(inter[r*w:(r+1)*w], row, &hf, uint(round0), -offset, limit-offset)
	}
	pmax := int32(1)<<uint(bitDepth) - 1
	out := s.row[:w]
	for r := 0; r < h; r++ {
		wienerV(out, inter[r*w:], w, &vf, uint(round1), pmax)
		d := dst[r*dstStride : r*dstStride+w]
		for i, v := range out {
			d[i] = P(v)
		}
	}
}

func wienerHScalar(dst, src []int32, f *[7]int32, sh uint, lo, hi int32) {
	rnd := int32(1) << (sh - 1)
	for c := range dst {
		s := src[c : c+7 : c+7]
		v := f[0]*s[0] + f[1]*s[1] + f[2]*s[2] + f[3]*s[3] + f[4]*s[4] + f[5]*s[5] + f[6]*s[6]
		dst[c] = min(max((v+rnd)>>sh, lo), hi)
	}
}

// wienerVScalar filters 7 rows of inter (row stride w) starting at inter[0].
func wienerVScalar(dst, inter []int32, w int, f *[7]int32, sh uint, pmax int32) {
	rnd := int32(1) << (sh - 1)
	for c := range dst {
		v := f[0]*inter[c] + f[1]*inter[c+w] + f[2]*inter[c+2*w] + f[3]*inter[c+3*w] +
			f[4]*inter[c+4*w] + f[5]*inter[c+5*w] + f[6]*inter[c+6*w]
		dst[c] = min(max((v+rnd)>>sh, 0), pmax)
	}
}

// xByXPlus1 maps z (0..255) to the a2 value of the box filter process.
var xByXPlus1 = func() (t [256]int32) {
	t[0] = 1
	for z := 1; z < 255; z++ {
		t[z] = int32(((z << spec.SGRPROJ_SGR_BITS) + z/2) / (z + 1))
	}
	t[255] = 256
	return
}()

// boxAB computes the A and B arrays (spec 7.17.3) for rows i in
// [-1, h] (step 1 or 2 starting at -1) and columns j in [-1, w]. Results are
// stored in a/b with row stride w+2, at index (i+1)*(w+2) + j+1. rows holds
// the source block converted to int32 with row stride w+6.
func boxAB(a, b, rows []int32, w, h, r, eps, bitDepth, step int, s *Scratch) {
	n := (2*r + 1) * (2*r + 1)
	n2e := n * n * eps
	sc := int32(((1 << spec.SGRPROJ_MTABLE_BITS) + n2e/2) / n2e)
	oneOverN := int32(((1 << spec.SGRPROJ_RECIP_BITS) + n/2) / n)
	bw := w + 2
	rs := w + 2*Pad
	s.sum = grow(s.sum, rs)
	s.sq = grow(s.sq, rs)
	s.hs = grow(s.hs, bw)
	s.hq = grow(s.hq, bw)
	s.z = grow(s.z, bw)
	vs, vq := s.sum, s.sq
	sha := uint(2 * (bitDepth - 8))
	shb := uint(bitDepth - 8)
	for c := range vs {
		vs[c], vq[c] = 0, 0
	}
	// Window for i=-1 covers rows 2-r .. 2+r.
	for y := Pad - 1 - r; y <= Pad-1+r; y++ {
		addRow(vs, vq, rows[y*rs:(y+1)*rs])
	}
	for i := -1; i <= h; i += step {
		if i > -1 {
			for k := 0; k < step; k++ {
				out := i + Pad - r - step + k
				in := i + Pad + r - step + 1 + k
				slideRow(vs, vq, rows[out*rs:(out+1)*rs], rows[in*rs:(in+1)*rs])
			}
		}
		ar := a[(i+1)*bw : (i+2)*bw]
		br := b[(i+1)*bw : (i+2)*bw]
		if boxRow(ar, br, vs[Pad-1-r:], vq[Pad-1-r:], r, int32(n), sc, sha, shb, oneOverN, s) {
			continue
		}
		hs, hq := s.hs, s.hq
		hBox(hs, hq, vs[Pad-1-r:], vq[Pad-1-r:], r)
		z := s.z
		boxZ(z, hs, hq, int32(n), sc, sha, shb)
		for j, v := range z {
			ar[j] = xByXPlus1[v]
		}
		boxB(br, ar, hs, oneOverN)
	}
}

func addRowScalar(vs, vq, row []int32) {
	vq = vq[:len(vs)]
	row = row[:len(vs)]
	for c, v := range row {
		vs[c] += v
		vq[c] += v * v
	}
}

func subRowScalar(vs, vq, row []int32) {
	vq = vq[:len(vs)]
	row = row[:len(vs)]
	for c, v := range row {
		vs[c] -= v
		vq[c] -= v * v
	}
}

// hBoxScalar sums 2r+1 adjacent column sums; vs[0] is the leftmost column
// of the window for output 0.
func hBoxScalar(hs, hq, vs, vq []int32, r int) {
	for j := range hs {
		var b, a int32
		for k := 0; k <= 2*r; k++ {
			b += vs[j+k]
			a += vq[j+k]
		}
		hs[j], hq[j] = b, a
	}
}

// boxZScalar computes min(z, 255) of the box filter process.
func boxZScalar(z, hs, hq []int32, n, sc int32, sha, shb uint) {
	var rnda, rndb int32
	if sha > 0 {
		rnda, rndb = 1<<(sha-1), 1<<(shb-1)
	}
	for j := range z {
		aa := (hq[j] + rnda) >> sha
		d := (hs[j] + rndb) >> shb
		p := uint32(max(aa*n-d*d, 0))
		zz := (p*uint32(sc) + 1<<(spec.SGRPROJ_MTABLE_BITS-1)) >> spec.SGRPROJ_MTABLE_BITS
		z[j] = int32(min(zz, 255))
	}
}

// boxBScalar: B = Round2((256 - a2) * b * oneOverN, 12), evaluated exactly
// in 32-bit arithmetic by splitting b.
func boxBScalar(br, ar, hs []int32, oneOverN int32) {
	for j := range br {
		x := (256 - ar[j]) * oneOverN
		b := hs[j]
		br[j] = x*(b>>12) + (x*(b&4095)+2048)>>12
	}
}

// SelfGuided applies the self-guided filter (spec 7.17.2) to a w x h block
// with parameter set index set and projection weights xqd
// (LrSgrXqd[plane][unitRow][unitCol]).
func SelfGuided[P pixel.Pixel](dst []P, dstStride int, src []P, srcStride int, w, h int,
	set int, xqd [2]int, bitDepth int, s *Scratch) {
	prm := &spec.Sgr_Params[set]
	r0, r1 := int(prm[0]), int(prm[2])
	bw := w + 2
	rs := w + 2*Pad
	s.rows = grow(s.rows, rs*(h+2*Pad))
	rows := s.rows
	for y := 0; y < h+2*Pad; y++ {
		loadU(rows[y*rs:(y+1)*rs], src[y*srcStride:])
	}
	s.a = grow(s.a, bw*(h+2))
	s.b = grow(s.b, bw*(h+2))
	s.f0 = grow(s.f0, w*h)
	s.f1 = grow(s.f1, w*h)
	if r0 != 0 {
		boxAB(s.a, s.b, rows, w, h, r0, int(prm[1]), bitDepth, 2, s)
		for i := 0; i < h; i++ {
			u := rows[(i+Pad)*rs+Pad : (i+Pad)*rs+Pad+w]
			f := s.f0[i*w : (i+1)*w]
			if i&1 != 0 {
				sgrOdd(f, s.a[(i+1)*bw:], s.b[(i+1)*bw:], u)
			} else {
				sgrEven(f, s.a[i*bw:], s.b[i*bw:], s.a[(i+2)*bw:], s.b[(i+2)*bw:], u)
			}
		}
	}
	if r1 != 0 {
		boxAB(s.a, s.b, rows, w, h, r1, int(prm[3]), bitDepth, 1, s)
		for i := 0; i < h; i++ {
			u := rows[(i+Pad)*rs+Pad : (i+Pad)*rs+Pad+w]
			sgr3x3(s.f1[i*w:(i+1)*w], s.a[i*bw:], s.b[i*bw:], bw, u)
		}
	}
	w0 := int32(xqd[0])
	w1 := int32(xqd[1])
	w2 := int32(1<<spec.SGRPROJ_PRJ_BITS) - w0 - w1
	pmax := int32(1)<<uint(bitDepth) - 1
	s.row = grow(s.row, w)
	out := s.row
	for i := 0; i < h; i++ {
		u := rows[(i+Pad)*rs+Pad : (i+Pad)*rs+Pad+w]
		var f0, f1 []int32
		if r0 != 0 {
			f0 = s.f0[i*w : (i+1)*w]
		}
		if r1 != 0 {
			f1 = s.f1[i*w : (i+1)*w]
		}
		sgrProject(out, u, f0, f1, w0, w1, w2, pmax)
		storeRow(dst[i*dstStride:i*dstStride+w], out)
	}
}

func storeRow[P pixel.Pixel](d []P, v []int32) {
	v = v[:len(d)]
	for j, x := range v {
		d[j] = P(x)
	}
}

// sgrOdd: pass 0, odd row i. Uses only row i of A/B (offset so that index 0
// is column j=-1). shift = 4.
func sgrOddScalar(f, a, b, u []int32) {
	for j := range f {
		av := 6*a[j+1] + 5*(a[j]+a[j+2])
		bv := 6*b[j+1] + 5*(b[j]+b[j+2])
		f[j] = (av*u[j] + bv + (1 << 7)) >> 8
	}
}

// sgrEven: pass 0, even row i, combining rows i-1 and i+1. shift = 5.
func sgrEvenScalar(f, a0, b0, a2, b2, u []int32) {
	for j := range f {
		av := 6*(a0[j+1]+a2[j+1]) + 5*(a0[j]+a0[j+2]+a2[j]+a2[j+2])
		bv := 6*(b0[j+1]+b2[j+1]) + 5*(b0[j]+b0[j+2]+b2[j]+b2[j+2])
		f[j] = (av*u[j] + bv + (1 << 8)) >> 9
	}
}

// sgr3x3: pass 1, rows i-1..i+1 at a[0], a[bw], a[2bw]. shift = 5.
func sgr3x3Scalar(f, a, b []int32, bw int, u []int32) {
	for j := range f {
		c := bw + j + 1
		av := 4*(a[c]+a[c-1]+a[c+1]+a[c-bw]+a[c+bw]) + 3*(a[c-bw-1]+a[c-bw+1]+a[c+bw-1]+a[c+bw+1])
		bv := 4*(b[c]+b[c-1]+b[c+1]+b[c-bw]+b[c+bw]) + 3*(b[c-bw-1]+b[c-bw+1]+b[c+bw-1]+b[c+bw+1])
		f[j] = (av*u[j] + bv + (1 << 8)) >> 9
	}
}

func sgrProjectScalar(out, u, f0, f1 []int32, w0, w1, w2, pmax int32) {
	const sh = spec.SGRPROJ_RST_BITS + spec.SGRPROJ_PRJ_BITS
	for j := range out {
		uu := u[j] << spec.SGRPROJ_RST_BITS
		v := w1 * uu
		if f0 != nil {
			v += w0 * f0[j]
		} else {
			v += w0 * uu
		}
		if f1 != nil {
			v += w2 * f1[j]
		} else {
			v += w2 * uu
		}
		out[j] = min(max((v+(1<<(sh-1)))>>sh, 0), pmax)
	}
}

func loadU[P pixel.Pixel](u []int32, src []P) {
	src = src[:len(u)]
	for j, v := range src {
		u[j] = int32(v)
	}
}
