//go:build goexperiment.simd && (amd64 || arm64)

package encdsp

import "simd/archsimd"

type (
	u8x16 = archsimd.Uint8x16
	u16x8 = archsimd.Uint16x8
	i16x8 = archsimd.Int16x8
	i32x4 = archsimd.Int32x4
)

func sumU32(v archsimd.Uint32x4) int64 {
	var t [4]uint32
	v.StoreArray(&t)
	return int64(t[0]) + int64(t[1]) + int64(t[2]) + int64(t[3])
}

func sumI32(v i32x4) int64 {
	var t [4]int32
	v.StoreArray(&t)
	return int64(t[0]) + int64(t[1]) + int64(t[2]) + int64(t[3])
}

func sumI64(v archsimd.Int64x2) int64 {
	var t [2]int64
	v.StoreArray(&t)
	return t[0] + t[1]
}

func flushU16(v u16x8) int64 {
	lo, hi := widenU16(v)
	return sumU32(lo.Add(hi))
}

func absDiffU8(a, b u8x16) u8x16  { return a.Max(b).Sub(a.Min(b)) }
func absDiffU16(a, b u16x8) u16x8 { return a.Max(b).Sub(a.Min(b)) }

func sadTailU8(a []uint8, as int, b []uint8, bs, x0, w, h int) int64 {
	if x0 >= w {
		return 0
	}
	if w-x0 == 4 && h&1 == 0 {
		var acc u16x8
		for y := 0; y < h; y += 2 {
			ao, bo := y*as+x0, y*bs+x0
			acc = acc.Add(absDiffU8(ld4x2(a, ao, ao+as), ld4x2(b, bo, bo+bs)).ExtendLo8ToUint16())
		}
		return flushU16(acc)
	}
	return sadScalar(a[x0:], as, b[x0:], bs, w-x0, h)
}

func sadU8(a []uint8, as int, b []uint8, bs, w, h int) int64 {
	var tot int64
	x := 0
	for ; x+16 <= w; x += 16 {
		for y0 := 0; y0 < h; y0 += 128 {
			y1 := min(h, y0+128)
			var acc u16x8
			for y := y0; y < y1; y++ {
				va := archsimd.LoadUint8x16(a[y*as+x : y*as+x+16])
				vb := archsimd.LoadUint8x16(b[y*bs+x : y*bs+x+16])
				lo, hi := widenU8(absDiffU8(va, vb))
				acc = acc.Add(lo).Add(hi)
			}
			tot += flushU16(acc)
		}
	}
	if x+8 <= w {
		for y0 := 0; y0 < h; y0 += 256 {
			y1 := min(h, y0+256)
			var acc u16x8
			for y := y0; y < y1; y++ {
				d := absDiffU8(ld8(a, y*as+x), ld8(b, y*bs+x))
				acc = acc.Add(d.ExtendLo8ToUint16())
			}
			tot += flushU16(acc)
		}
		x += 8
	}
	return tot + sadTailU8(a, as, b, bs, x, w, h)
}

func sadU16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	var tot int64
	x := 0
	for ; x+8 <= w; x += 8 {
		for y0 := 0; y0 < h; y0 += 16 {
			y1 := min(h, y0+16)
			var acc u16x8
			for y := y0; y < y1; y++ {
				va := archsimd.LoadUint16x8(a[y*as+x : y*as+x+8])
				vb := archsimd.LoadUint16x8(b[y*bs+x : y*bs+x+8])
				acc = acc.Add(absDiffU16(va, vb))
			}
			tot += flushU16(acc)
		}
	}
	if x < w {
		tot += sadScalar(a[x:], as, b[x:], bs, w-x, h)
	}
	return tot
}

func sadx4U8(s []uint8, ss int, r *[4][]uint8, rs, w, h int) (out [4]int64) {
	r0, r1, r2, r3 := r[0], r[1], r[2], r[3]
	x := 0
	for ; x+16 <= w; x += 16 {
		for y0 := 0; y0 < h; y0 += 128 {
			y1 := min(h, y0+128)
			var c0, c1, c2, c3 u16x8
			for y := y0; y < y1; y++ {
				vs := archsimd.LoadUint8x16(s[y*ss+x : y*ss+x+16])
				o := y*rs + x
				lo, hi := widenU8(absDiffU8(vs, archsimd.LoadUint8x16(r0[o:o+16])))
				c0 = c0.Add(lo).Add(hi)
				lo, hi = widenU8(absDiffU8(vs, archsimd.LoadUint8x16(r1[o:o+16])))
				c1 = c1.Add(lo).Add(hi)
				lo, hi = widenU8(absDiffU8(vs, archsimd.LoadUint8x16(r2[o:o+16])))
				c2 = c2.Add(lo).Add(hi)
				lo, hi = widenU8(absDiffU8(vs, archsimd.LoadUint8x16(r3[o:o+16])))
				c3 = c3.Add(lo).Add(hi)
			}
			out[0] += flushU16(c0)
			out[1] += flushU16(c1)
			out[2] += flushU16(c2)
			out[3] += flushU16(c3)
		}
	}
	if x+8 <= w {
		for y0 := 0; y0 < h; y0 += 256 {
			y1 := min(h, y0+256)
			var c0, c1, c2, c3 u16x8
			for y := y0; y < y1; y++ {
				vs := ld8(s, y*ss+x)
				o := y*rs + x
				c0 = c0.Add(absDiffU8(vs, ld8(r0, o)).ExtendLo8ToUint16())
				c1 = c1.Add(absDiffU8(vs, ld8(r1, o)).ExtendLo8ToUint16())
				c2 = c2.Add(absDiffU8(vs, ld8(r2, o)).ExtendLo8ToUint16())
				c3 = c3.Add(absDiffU8(vs, ld8(r3, o)).ExtendLo8ToUint16())
			}
			out[0] += flushU16(c0)
			out[1] += flushU16(c1)
			out[2] += flushU16(c2)
			out[3] += flushU16(c3)
		}
		x += 8
	}
	if x < w && w-x == 4 && h&1 == 0 {
		var c0, c1, c2, c3 u16x8
		for y := 0; y < h; y += 2 {
			so, o := y*ss+x, y*rs+x
			vs := ld4x2(s, so, so+ss)
			c0 = c0.Add(absDiffU8(vs, ld4x2(r0, o, o+rs)).ExtendLo8ToUint16())
			c1 = c1.Add(absDiffU8(vs, ld4x2(r1, o, o+rs)).ExtendLo8ToUint16())
			c2 = c2.Add(absDiffU8(vs, ld4x2(r2, o, o+rs)).ExtendLo8ToUint16())
			c3 = c3.Add(absDiffU8(vs, ld4x2(r3, o, o+rs)).ExtendLo8ToUint16())
		}
		out[0] += flushU16(c0)
		out[1] += flushU16(c1)
		out[2] += flushU16(c2)
		out[3] += flushU16(c3)
		return out
	}
	if x < w {
		for i := range r {
			out[i] += sadScalar(s[x:], ss, r[i][x:], rs, w-x, h)
		}
	}
	return out
}

func sadx4U16(s []uint16, ss int, r *[4][]uint16, rs, w, h int) (out [4]int64) {
	r0, r1, r2, r3 := r[0], r[1], r[2], r[3]
	x := 0
	for ; x+8 <= w; x += 8 {
		for y0 := 0; y0 < h; y0 += 16 {
			y1 := min(h, y0+16)
			var c0, c1, c2, c3 u16x8
			for y := y0; y < y1; y++ {
				vs := archsimd.LoadUint16x8(s[y*ss+x : y*ss+x+8])
				o := y*rs + x
				c0 = c0.Add(absDiffU16(vs, archsimd.LoadUint16x8(r0[o:o+8])))
				c1 = c1.Add(absDiffU16(vs, archsimd.LoadUint16x8(r1[o:o+8])))
				c2 = c2.Add(absDiffU16(vs, archsimd.LoadUint16x8(r2[o:o+8])))
				c3 = c3.Add(absDiffU16(vs, archsimd.LoadUint16x8(r3[o:o+8])))
			}
			out[0] += flushU16(c0)
			out[1] += flushU16(c1)
			out[2] += flushU16(c2)
			out[3] += flushU16(c3)
		}
	}
	if x < w {
		for i := range r {
			out[i] += sadScalar(s[x:], ss, r[i][x:], rs, w-x, h)
		}
	}
	return out
}

func diffU8x16(a []uint8, ao int, b []uint8, bo int) (lo, hi i16x8) {
	alo, ahi := widenU8(archsimd.LoadUint8x16(a[ao : ao+16]))
	blo, bhi := widenU8(archsimd.LoadUint8x16(b[bo : bo+16]))
	return alo.ConvertToInt16().Sub(blo.ConvertToInt16()), ahi.ConvertToInt16().Sub(bhi.ConvertToInt16())
}

// diff4x2 returns a-b for 4 pixels at ao0 (lanes 0-3) and ao1 (lanes 4-7).
func diff4x2(a []uint8, ao0, ao1 int, b []uint8, bo0, bo1 int) i16x8 {
	return ld4x2(a, ao0, ao1).ExtendLo8ToUint16().ConvertToInt16().Sub(ld4x2(b, bo0, bo1).ExtendLo8ToUint16().ConvertToInt16())
}

func diffU8x8(a []uint8, ao int, b []uint8, bo int) i16x8 {
	return ld8(a, ao).ExtendLo8ToUint16().ConvertToInt16().Sub(ld8(b, bo).ExtendLo8ToUint16().ConvertToInt16())
}

func diffU16x8(a []uint16, ao int, b []uint16, bo int) i16x8 {
	return archsimd.LoadUint16x8(a[ao : ao+8]).ConvertToInt16().Sub(archsimd.LoadUint16x8(b[bo : bo+8]).ConvertToInt16())
}

func sseU8(a []uint8, as int, b []uint8, bs, w, h int) int64 {
	var tot int64
	x := 0
	for ; x+16 <= w; x += 16 {
		for y0 := 0; y0 < h; y0 += 2048 {
			y1 := min(h, y0+2048)
			var acc i32x4
			for y := y0; y < y1; y++ {
				lo, hi := diffU8x16(a, y*as+x, b, y*bs+x)
				acc = acc.Add(sqPairs(lo)).Add(sqPairs(hi))
			}
			tot += sumI32(acc)
		}
	}
	if x+8 <= w {
		for y0 := 0; y0 < h; y0 += 4096 {
			y1 := min(h, y0+4096)
			var acc i32x4
			for y := y0; y < y1; y++ {
				acc = acc.Add(sqPairs(diffU8x8(a, y*as+x, b, y*bs+x)))
			}
			tot += sumI32(acc)
		}
		x += 8
	}
	if x < w && w-x == 4 && h&1 == 0 {
		var acc i32x4
		for y := 0; y < h; y += 2 {
			ao, bo := y*as+x, y*bs+x
			acc = acc.Add(sqPairs(diff4x2(a, ao, ao+as, b, bo, bo+bs)))
		}
		return tot + sumI32(acc)
	}
	if x < w {
		tot += sseScalar(a[x:], as, b[x:], bs, w-x, h)
	}
	return tot
}

func sseU16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	var tot int64
	x := 0
	for ; x+8 <= w; x += 8 {
		for y0 := 0; y0 < h; y0 += 32 {
			y1 := min(h, y0+32)
			var acc i32x4
			for y := y0; y < y1; y++ {
				acc = acc.Add(sqPairs(diffU16x8(a, y*as+x, b, y*bs+x)))
			}
			tot += sumI32(acc)
		}
	}
	if x < w {
		tot += sseScalar(a[x:], as, b[x:], bs, w-x, h)
	}
	return tot
}

func tr4(v0, v1, v2, v3 i32x4) (i32x4, i32x4, i32x4, i32x4) {
	u0, u1 := v0.InterleaveLo(v2), v0.InterleaveHi(v2)
	u2, u3 := v1.InterleaveLo(v3), v1.InterleaveHi(v3)
	return u0.InterleaveLo(u2), u0.InterleaveHi(u2), u1.InterleaveLo(u3), u1.InterleaveHi(u3)
}

func had4(r0, r1, r2, r3 i32x4) (i32x4, i32x4, i32x4, i32x4) {
	a0, a1 := r0.Add(r1), r0.Sub(r1)
	a2, a3 := r2.Add(r3), r2.Sub(r3)
	return a0.Add(a2), a1.Add(a3), a0.Sub(a2), a1.Sub(a3)
}

func satd4x4(r0, r1, r2, r3 i32x4) i32x4 {
	r0, r1, r2, r3 = had4(r0, r1, r2, r3)
	r0, r1, r2, r3 = tr4(r0, r1, r2, r3)
	r0, r1, r2, r3 = had4(r0, r1, r2, r3)
	return r0.Abs().Add(r1.Abs()).Add(r2.Abs()).Add(r3.Abs())
}

// satd4x2 handles two horizontally adjacent 4x4 blocks given 4 rows of 8 diffs.
func satd4x2(d0, d1, d2, d3 i16x8) i32x4 {
	l0, h0 := widenS16(d0)
	l1, h1 := widenS16(d1)
	l2, h2 := widenS16(d2)
	l3, h3 := widenS16(d3)
	return satd4x4(l0, l1, l2, l3).Add(satd4x4(h0, h1, h2, h3))
}

func satdU8(a []uint8, as int, b []uint8, bs, w, h int) int64 {
	if w == 4 && h&3 == 0 {
		// Lanes 0-3 hold rows y..y+3, lanes 4-7 rows y+4..y+7 (zero past h).
		var acc i32x4
		for y := 0; y < h; y += 8 {
			var d [4]i16x8
			for k := range 4 {
				ao, bo := (y+k)*as, (y+k)*bs
				if y+4 < h {
					d[k] = diff4x2(a, ao, ao+4*as, b, bo, bo+4*bs)
				} else {
					d[k] = diff4x2(a, ao, ao, b, bo, bo)
				}
			}
			if y+4 < h {
				acc = acc.Add(satd4x2(d[0], d[1], d[2], d[3]))
			} else {
				l0, _ := widenS16(d[0])
				l1, _ := widenS16(d[1])
				l2, _ := widenS16(d[2])
				l3, _ := widenS16(d[3])
				acc = acc.Add(satd4x4(l0, l1, l2, l3))
			}
		}
		return sumI32(acc)
	}
	if w&7 != 0 {
		return satdScalar(a, as, b, bs, w, h)
	}
	var acc i32x4
	for y := 0; y < h; y += 4 {
		x := 0
		for ; x+16 <= w; x += 16 {
			ao, bo := y*as+x, y*bs+x
			l0, h0 := diffU8x16(a, ao, b, bo)
			l1, h1 := diffU8x16(a, ao+as, b, bo+bs)
			l2, h2 := diffU8x16(a, ao+2*as, b, bo+2*bs)
			l3, h3 := diffU8x16(a, ao+3*as, b, bo+3*bs)
			acc = acc.Add(satd4x2(l0, l1, l2, l3)).Add(satd4x2(h0, h1, h2, h3))
		}
		if x < w {
			ao, bo := y*as+x, y*bs+x
			acc = acc.Add(satd4x2(diffU8x8(a, ao, b, bo), diffU8x8(a, ao+as, b, bo+bs),
				diffU8x8(a, ao+2*as, b, bo+2*bs), diffU8x8(a, ao+3*as, b, bo+3*bs)))
		}
	}
	return sumI32(acc)
}

func satdU16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	if w&7 != 0 {
		return satdScalar(a, as, b, bs, w, h)
	}
	var tot int64
	for y := 0; y < h; y += 4 {
		var acc i32x4
		for x := 0; x < w; x += 8 {
			ao, bo := y*as+x, y*bs+x
			acc = acc.Add(satd4x2(diffU16x8(a, ao, b, bo), diffU16x8(a, ao+as, b, bo+bs),
				diffU16x8(a, ao+2*as, b, bo+2*bs), diffU16x8(a, ao+3*as, b, bo+3*bs)))
		}
		tot += sumI32(acc)
	}
	return tot
}

func had8(v0, v1, v2, v3, v4, v5, v6, v7 i32x4) (i32x4, i32x4, i32x4, i32x4, i32x4, i32x4, i32x4, i32x4) {
	a0, a4 := v0.Add(v4), v0.Sub(v4)
	a1, a5 := v1.Add(v5), v1.Sub(v5)
	a2, a6 := v2.Add(v6), v2.Sub(v6)
	a3, a7 := v3.Add(v7), v3.Sub(v7)
	b0, b2 := a0.Add(a2), a0.Sub(a2)
	b1, b3 := a1.Add(a3), a1.Sub(a3)
	b4, b6 := a4.Add(a6), a4.Sub(a6)
	b5, b7 := a5.Add(a7), a5.Sub(a7)
	return b0.Add(b1), b0.Sub(b1), b2.Add(b3), b2.Sub(b3), b4.Add(b5), b4.Sub(b5), b6.Add(b7), b6.Sub(b7)
}

// satd8x8 takes 8 rows of 8 diffs.
func satd8x8(d *[8]i16x8) i32x4 {
	l0, h0 := widenS16(d[0])
	l1, h1 := widenS16(d[1])
	l2, h2 := widenS16(d[2])
	l3, h3 := widenS16(d[3])
	l4, h4 := widenS16(d[4])
	l5, h5 := widenS16(d[5])
	l6, h6 := widenS16(d[6])
	l7, h7 := widenS16(d[7])
	l0, l1, l2, l3, l4, l5, l6, l7 = had8(l0, l1, l2, l3, l4, l5, l6, l7)
	h0, h1, h2, h3, h4, h5, h6, h7 = had8(h0, h1, h2, h3, h4, h5, h6, h7)
	t0, t1, t2, t3 := tr4(l0, l1, l2, l3)
	t4, t5, t6, t7 := tr4(h0, h1, h2, h3)
	s0, s1, s2, s3 := tr4(l4, l5, l6, l7)
	s4, s5, s6, s7 := tr4(h4, h5, h6, h7)
	t0, t1, t2, t3, t4, t5, t6, t7 = had8(t0, t1, t2, t3, t4, t5, t6, t7)
	s0, s1, s2, s3, s4, s5, s6, s7 = had8(s0, s1, s2, s3, s4, s5, s6, s7)
	a := t0.Abs().Add(t1.Abs()).Add(t2.Abs()).Add(t3.Abs())
	b := t4.Abs().Add(t5.Abs()).Add(t6.Abs()).Add(t7.Abs())
	c := s0.Abs().Add(s1.Abs()).Add(s2.Abs()).Add(s3.Abs())
	e := s4.Abs().Add(s5.Abs()).Add(s6.Abs()).Add(s7.Abs())
	return a.Add(b).Add(c.Add(e))
}

func satd8U8(a []uint8, as int, b []uint8, bs, w, h int) int64 {
	var tot int64
	var d [8]i16x8
	for y := 0; y < h; y += 8 {
		var acc i32x4
		for x := 0; x < w; x += 8 {
			for i := range d {
				d[i] = diffU8x8(a, (y+i)*as+x, b, (y+i)*bs+x)
			}
			acc = acc.Add(satd8x8(&d))
		}
		tot += sumI32(acc)
	}
	return tot
}

func satd8U16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	var tot int64
	var d [8]i16x8
	for y := 0; y < h; y += 8 {
		var acc i32x4
		for x := 0; x < w; x += 8 {
			for i := range d {
				d[i] = diffU16x8(a, (y+i)*as+x, b, (y+i)*bs+x)
			}
			acc = acc.Add(satd8x8(&d))
		}
		tot += sumI32(acc)
	}
	return tot
}

func residualU8(dst []int16, ds int, s []uint8, ss int, p []uint8, ps, w, h int) {
	for y := 0; y < h; y++ {
		x := 0
		do := y * ds
		for ; x+16 <= w; x += 16 {
			lo, hi := diffU8x16(s, y*ss+x, p, y*ps+x)
			lo.Store(dst[do+x : do+x+8])
			hi.Store(dst[do+x+8 : do+x+16])
		}
		if x+8 <= w {
			diffU8x8(s, y*ss+x, p, y*ps+x).Store(dst[do+x : do+x+8])
			x += 8
		}
		for ; x < w; x++ {
			dst[do+x] = int16(s[y*ss+x]) - int16(p[y*ps+x])
		}
	}
}

func residualU16(dst []int16, ds int, s []uint16, ss int, p []uint16, ps, w, h int) {
	for y := 0; y < h; y++ {
		x := 0
		do := y * ds
		for ; x+8 <= w; x += 8 {
			diffU16x8(s, y*ss+x, p, y*ps+x).Store(dst[do+x : do+x+8])
		}
		for ; x < w; x++ {
			dst[do+x] = int16(int32(s[y*ss+x]) - int32(p[y*ps+x]))
		}
	}
}

func sseInt16SIMD(a []int16, n int) int64 {
	var acc archsimd.Int64x2
	i := 0
	for ; i+8 <= n; i += 8 {
		lo, hi := widenS16(archsimd.LoadInt16x8(a[i : i+8]))
		acc = acc.Add(sq64(lo)).Add(sq64(hi))
	}
	return sumI64(acc) + sseInt16Scalar(a[i:], n-i)
}

func blockErrSIMD(c, dq []int32, n int) int64 {
	var acc archsimd.Int64x2
	i := 0
	for ; i+4 <= n; i += 4 {
		d := archsimd.LoadInt32x4(c[i : i+4]).Sub(archsimd.LoadInt32x4(dq[i : i+4]))
		acc = acc.Add(sq64(d))
	}
	return sumI64(acc) + blockErrScalar(c[i:], dq[i:], n-i)
}

func wedgeSSESIMD(r1, d, m []int32, n int) (int64, int64) {
	var acc0, acc1 archsimd.Int64x2
	c64 := archsimd.BroadcastInt32x4(64)
	i := 0
	for ; i+4 <= n; i += 4 {
		a := archsimd.LoadInt32x4(r1[i : i+4]).Mul(c64)
		dv := archsimd.LoadInt32x4(d[i : i+4])
		md := archsimd.LoadInt32x4(m[i : i+4]).Mul(dv)
		v0 := a.Add(md)
		v1 := a.Add(dv.Mul(c64)).Sub(md)
		acc0 = acc0.Add(sq64(v0))
		acc1 = acc1.Add(sq64(v1))
	}
	t0, t1 := wedgeSSEScalar(r1[i:], d[i:], m[i:], n-i)
	return sumI64(acc0) + t0, sumI64(acc1) + t1
}

func dequantSIMD(dq, lv []int32, q int32, shift uint, minV, maxV int32) {
	n := len(lv)
	qv := archsimd.BroadcastInt32x4(q)
	m20 := archsimd.BroadcastInt32x4(0xFFFFF)
	m24 := archsimd.BroadcastInt32x4(0xFFFFFF)
	lo := archsimd.BroadcastInt32x4(minV)
	hi := archsimd.BroadcastInt32x4(maxV)
	zero := archsimd.Int32x4{}
	i := 0
	for ; i+4 <= n; i += 4 {
		l := archsimd.LoadInt32x4Array((*[4]int32)(lv[i:]))
		d := l.Abs().And(m20).Mul(qv).And(m24).ShiftAllRight(uint64(shift))
		d = d.Neg().IfElse(l.Less(zero), d)
		d.Max(lo).Min(hi).StoreArray((*[4]int32)(dq[i:]))
	}
	dequantScalar(dq, lv, q, shift, minV, maxV, i)
}

var laneBits = [4]int32{1, 2, 4, 8}

func aboveMaskSIMD(c []int32, thr int32, mask []uint64) {
	n := len(c)
	t := archsimd.BroadcastInt32x4(thr - 1)
	lb := archsimd.LoadInt32x4Array(&laneBits)
	i := aboveMask16(c, thr, mask)
	for ; i+4 <= n; i += 4 {
		a := archsimd.LoadInt32x4Array((*[4]int32)(c[i:])).Abs()
		m := sum4(a.Greater(t).ToInt32x4().And(lb))
		if m != 0 {
			mask[i>>6] |= uint64(m) << uint(i&63)
		}
	}
	aboveMaskScalar(c, thr, mask, i)
}
