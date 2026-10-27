package encdsp

import "github.com/taigrr/gav1n/internal/pixel"

func sadScalar[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	var s int64
	for y := 0; y < h; y++ {
		ar := a[y*aStride : y*aStride+w]
		br := b[y*bStride : y*bStride+w]
		for x := range ar {
			d := int64(ar[x]) - int64(br[x])
			if d < 0 {
				d = -d
			}
			s += d
		}
	}
	return s
}

func sseScalar[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	var s int64
	for y := 0; y < h; y++ {
		ar := a[y*aStride : y*aStride+w]
		br := b[y*bStride : y*bStride+w]
		for x := range ar {
			d := int64(ar[x]) - int64(br[x])
			s += d * d
		}
	}
	return s
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// hadamard4 is the 4-point unnormalized Walsh-Hadamard butterfly.
func hadamard4(v *[4]int64, i0, i1, i2, i3 int) {
	a0 := v[i0] + v[i1]
	a1 := v[i0] - v[i1]
	a2 := v[i2] + v[i3]
	a3 := v[i2] - v[i3]
	v[i0], v[i1], v[i2], v[i3] = a0+a2, a1+a3, a0-a2, a1-a3
}

func satdScalar[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	var s int64
	for by := 0; by < h; by += 4 {
		for bx := 0; bx < w; bx += 4 {
			var t [16]int64
			for i := 0; i < 4; i++ {
				var r [4]int64
				for j := 0; j < 4; j++ {
					r[j] = int64(a[(by+i)*aStride+bx+j]) - int64(b[(by+i)*bStride+bx+j])
				}
				hadamard4(&r, 0, 1, 2, 3)
				copy(t[i*4:], r[:])
			}
			for j := 0; j < 4; j++ {
				c := [4]int64{t[j], t[4+j], t[8+j], t[12+j]}
				hadamard4(&c, 0, 1, 2, 3)
				s += abs64(c[0]) + abs64(c[1]) + abs64(c[2]) + abs64(c[3])
			}
		}
	}
	return s
}

func hadamard8(v *[8]int64) {
	for st := 4; st >= 1; st >>= 1 {
		for i := 0; i < 8; i++ {
			if i&st == 0 {
				x, y := v[i], v[i+st]
				v[i], v[i+st] = x+y, x-y
			}
		}
	}
}

func satd8Scalar[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	var s int64
	for by := 0; by < h; by += 8 {
		for bx := 0; bx < w; bx += 8 {
			var t [8][8]int64
			for i := 0; i < 8; i++ {
				for j := 0; j < 8; j++ {
					t[i][j] = int64(a[(by+i)*aStride+bx+j]) - int64(b[(by+i)*bStride+bx+j])
				}
				hadamard8(&t[i])
			}
			for j := 0; j < 8; j++ {
				var c [8]int64
				for i := 0; i < 8; i++ {
					c[i] = t[i][j]
				}
				hadamard8(&c)
				for i := 0; i < 8; i++ {
					s += abs64(c[i])
				}
			}
		}
	}
	return s
}

func residualScalar[P pixel.Pixel](dst []int16, dstStride int, src []P, srcStride int, pred []P, predStride int, w, h int) {
	for y := 0; y < h; y++ {
		d := dst[y*dstStride : y*dstStride+w]
		sr := src[y*srcStride : y*srcStride+w]
		pr := pred[y*predStride : y*predStride+w]
		for x := range d {
			d[x] = int16(int32(sr[x]) - int32(pr[x]))
		}
	}
}

func sseInt16Scalar(a []int16, n int) int64 {
	var s int64
	for _, v := range a[:n] {
		s += int64(v) * int64(v)
	}
	return s
}

func blockErrScalar(coeff, dqcoeff []int32, n int) int64 {
	var s int64
	dq := dqcoeff[:n]
	for i, c := range coeff[:n] {
		d := int64(c) - int64(dq[i])
		s += d * d
	}
	return s
}

func wedgeSSEScalar(r1, d, m []int32, n int) (e0, e1 int64) {
	for i := 0; i < n; i++ {
		a := 64 * int64(r1[i])
		dd := int64(d[i])
		mv := int64(m[i])
		v0 := a + mv*dd
		v1 := a + (64-mv)*dd
		e0 += v0 * v0
		e1 += v1 * v1
	}
	return
}

func dequantScalar(dq, lv []int32, q int32, shift uint, minV, maxV int32, start int) {
	for i := start; i < len(lv); i++ {
		l := lv[i]
		a := l
		if a < 0 {
			a = -a
		}
		d := int32(uint32(a&0xFFFFF)*uint32(q)&0xFFFFFF) >> shift
		if l < 0 {
			d = -d
		}
		dq[i] = min(max(d, minV), maxV)
	}
}

func aboveMaskScalar(c []int32, thr int32, mask []uint64, start int) {
	for i := start; i < len(c); i++ {
		v := c[i]
		if v < 0 {
			v = -v
		}
		if v >= thr {
			mask[i>>6] |= 1 << uint(i&63)
		}
	}
}
