//go:build goexperiment.simd && (amd64 || arm64)

package lr

import "simd/archsimd"

type v4 = archsimd.Int32x4

func ld(s []int32) v4 { return archsimd.LoadInt32x4Array((*[4]int32)(s)) }
func bc(x int32) v4   { return archsimd.BroadcastInt32x4(x) }

func wienerH(dst, src []int32, f *[7]int32, sh uint, lo, hi int32) {
	if !useSIMD {
		wienerHScalar(dst, src, f, sh, lo, hi)
		return
	}
	n := len(dst) &^ 3
	f0, f1, f2, f3, f4, f5, f6 := bc(f[0]), bc(f[1]), bc(f[2]), bc(f[3]), bc(f[4]), bc(f[5]), bc(f[6])
	rnd, vlo, vhi := bc(1<<(sh-1)), bc(lo), bc(hi)
	for c := 0; c < n; c += 4 {
		s := src[c:]
		v := f0.Mul(ld(s)).Add(f1.Mul(ld(s[1:]))).Add(f2.Mul(ld(s[2:]))).Add(f3.Mul(ld(s[3:]))).
			Add(f4.Mul(ld(s[4:]))).Add(f5.Mul(ld(s[5:]))).Add(f6.Mul(ld(s[6:])))
		v.Add(rnd).ShiftAllRight(uint64(sh)).Max(vlo).Min(vhi).Store(dst[c:])
	}
	wienerHScalar(dst[n:], src[n:], f, sh, lo, hi)
}

func wienerV(dst, inter []int32, w int, f *[7]int32, sh uint, pmax int32) {
	if !useSIMD {
		wienerVScalar(dst, inter, w, f, sh, pmax)
		return
	}
	n := len(dst) &^ 3
	f0, f1, f2, f3, f4, f5, f6 := bc(f[0]), bc(f[1]), bc(f[2]), bc(f[3]), bc(f[4]), bc(f[5]), bc(f[6])
	rnd, zero, vmax := bc(1<<(sh-1)), bc(0), bc(pmax)
	for c := 0; c < n; c += 4 {
		v := f0.Mul(ld(inter[c:])).Add(f1.Mul(ld(inter[c+w:]))).Add(f2.Mul(ld(inter[c+2*w:]))).
			Add(f3.Mul(ld(inter[c+3*w:]))).Add(f4.Mul(ld(inter[c+4*w:]))).
			Add(f5.Mul(ld(inter[c+5*w:]))).Add(f6.Mul(ld(inter[c+6*w:])))
		v.Add(rnd).ShiftAllRight(uint64(sh)).Max(zero).Min(vmax).Store(dst[c:])
	}
	wienerVScalar(dst[n:], inter[n:], w, f, sh, pmax)
}

func sgrOdd(f, a, b, u []int32) {
	if !useSIMD {
		sgrOddScalar(f, a, b, u)
		return
	}
	n := len(f) &^ 3
	six, five, rnd := bc(6), bc(5), bc(1<<7)
	for j := 0; j < n; j += 4 {
		av := six.Mul(ld(a[j+1:])).Add(five.Mul(ld(a[j:]).Add(ld(a[j+2:]))))
		bv := six.Mul(ld(b[j+1:])).Add(five.Mul(ld(b[j:]).Add(ld(b[j+2:]))))
		av.Mul(ld(u[j:])).Add(bv).Add(rnd).ShiftAllRight(8).Store(f[j:])
	}
	sgrOddScalar(f[n:], a[n:], b[n:], u[n:])
}

func sgrEven(f, a0, b0, a2, b2, u []int32) {
	if !useSIMD {
		sgrEvenScalar(f, a0, b0, a2, b2, u)
		return
	}
	n := len(f) &^ 3
	six, five, rnd := bc(6), bc(5), bc(1<<8)
	for j := 0; j < n; j += 4 {
		av := six.Mul(ld(a0[j+1:]).Add(ld(a2[j+1:]))).
			Add(five.Mul(ld(a0[j:]).Add(ld(a0[j+2:])).Add(ld(a2[j:])).Add(ld(a2[j+2:]))))
		bv := six.Mul(ld(b0[j+1:]).Add(ld(b2[j+1:]))).
			Add(five.Mul(ld(b0[j:]).Add(ld(b0[j+2:])).Add(ld(b2[j:])).Add(ld(b2[j+2:]))))
		av.Mul(ld(u[j:])).Add(bv).Add(rnd).ShiftAllRight(9).Store(f[j:])
	}
	sgrEvenScalar(f[n:], a0[n:], b0[n:], a2[n:], b2[n:], u[n:])
}

func cross(a []int32, c, bw int) (v4, v4) {
	plus := ld(a[c:]).Add(ld(a[c-1:])).Add(ld(a[c+1:])).Add(ld(a[c-bw:])).Add(ld(a[c+bw:]))
	diag := ld(a[c-bw-1:]).Add(ld(a[c-bw+1:])).Add(ld(a[c+bw-1:])).Add(ld(a[c+bw+1:]))
	return plus, diag
}

func sgr3x3(f, a, b []int32, bw int, u []int32) {
	if !useSIMD {
		sgr3x3Scalar(f, a, b, bw, u)
		return
	}
	n := len(f) &^ 3
	rnd := bc(1 << 8)
	for j := 0; j < n; j += 4 {
		c := bw + j + 1
		ap, ad := cross(a, c, bw)
		bp, bd := cross(b, c, bw)
		av := ap.ShiftAllLeft(2).Add(ad.ShiftAllLeft(1).Add(ad))
		bv := bp.ShiftAllLeft(2).Add(bd.ShiftAllLeft(1).Add(bd))
		av.Mul(ld(u[j:])).Add(bv).Add(rnd).ShiftAllRight(9).Store(f[j:])
	}
	sgr3x3Scalar(f[n:], a[n:], b[n:], bw, u[n:])
}

func sgrProject(out, u, f0, f1 []int32, w0, w1, w2, pmax int32) {
	if !useSIMD {
		sgrProjectScalar(out, u, f0, f1, w0, w1, w2, pmax)
		return
	}
	n := len(out) &^ 3
	vw0, vw1, vw2 := bc(w0), bc(w1), bc(w2)
	rnd, zero, vmax := bc(1<<10), bc(0), bc(pmax)
	for j := 0; j < n; j += 4 {
		uu := ld(u[j:]).ShiftAllLeft(4)
		v := vw1.Mul(uu)
		if f0 != nil {
			v = v.Add(vw0.Mul(ld(f0[j:])))
		} else {
			v = v.Add(vw0.Mul(uu))
		}
		if f1 != nil {
			v = v.Add(vw2.Mul(ld(f1[j:])))
		} else {
			v = v.Add(vw2.Mul(uu))
		}
		v.Add(rnd).ShiftAllRight(11).Max(zero).Min(vmax).Store(out[j:])
	}
	var t0, t1 []int32
	if f0 != nil {
		t0 = f0[n:]
	}
	if f1 != nil {
		t1 = f1[n:]
	}
	sgrProjectScalar(out[n:], u[n:], t0, t1, w0, w1, w2, pmax)
}

func addRow(vs, vq, row []int32) {
	if !useSIMD {
		addRowScalar(vs, vq, row)
		return
	}
	n := len(vs) &^ 3
	for c := 0; c < n; c += 4 {
		v := ld(row[c:])
		ld(vs[c:]).Add(v).Store(vs[c:])
		ld(vq[c:]).Add(v.Mul(v)).Store(vq[c:])
	}
	addRowScalar(vs[n:], vq[n:], row[n:])
}

func subRow(vs, vq, row []int32) {
	if !useSIMD {
		subRowScalar(vs, vq, row)
		return
	}
	n := len(vs) &^ 3
	for c := 0; c < n; c += 4 {
		v := ld(row[c:])
		ld(vs[c:]).Sub(v).Store(vs[c:])
		ld(vq[c:]).Sub(v.Mul(v)).Store(vq[c:])
	}
	subRowScalar(vs[n:], vq[n:], row[n:])
}

func hBox(hs, hq, vs, vq []int32, r int) {
	if !useSIMD {
		hBoxScalar(hs, hq, vs, vq, r)
		return
	}
	n := len(hs) &^ 3
	if r == 1 {
		for j := 0; j < n; j += 4 {
			ld(vs[j:]).Add(ld(vs[j+1:])).Add(ld(vs[j+2:])).Store(hs[j:])
			ld(vq[j:]).Add(ld(vq[j+1:])).Add(ld(vq[j+2:])).Store(hq[j:])
		}
	} else {
		for j := 0; j < n; j += 4 {
			ld(vs[j:]).Add(ld(vs[j+1:])).Add(ld(vs[j+2:])).Add(ld(vs[j+3:])).Add(ld(vs[j+4:])).Store(hs[j:])
			ld(vq[j:]).Add(ld(vq[j+1:])).Add(ld(vq[j+2:])).Add(ld(vq[j+3:])).Add(ld(vq[j+4:])).Store(hq[j:])
		}
	}
	hBoxScalar(hs[n:], hq[n:], vs[n:], vq[n:], r)
}

func boxZ(z, hs, hq []int32, n, sc int32, sha, shb uint) {
	if !useSIMD {
		boxZScalar(z, hs, hq, n, sc, sha, shb)
		return
	}
	var rnda, rndb int32
	if sha > 0 {
		rnda, rndb = 1<<(sha-1), 1<<(shb-1)
	}
	cnt := len(z) &^ 3
	vra, vrb, vn, zero := bc(rnda), bc(rndb), bc(n), bc(0)
	vsc := bc(sc).ToBits()
	rnd := bc(1 << 19).ToBits()
	lim := bc(255).ToBits()
	for j := 0; j < cnt; j += 4 {
		aa := ld(hq[j:]).Add(vra).ShiftAllRight(uint64(sha))
		d := ld(hs[j:]).Add(vrb).ShiftAllRight(uint64(shb))
		p := aa.Mul(vn).Sub(d.Mul(d)).Max(zero).ToBits()
		zz := p.Mul(vsc).Add(rnd).ShiftAllRight(20).Min(lim)
		zz.Store(u32(z[j:]))
	}
	boxZScalar(z[cnt:], hs[cnt:], hq[cnt:], n, sc, sha, shb)
}

func boxB(br, ar, hs []int32, oneOverN int32) {
	if !useSIMD {
		boxBScalar(br, ar, hs, oneOverN)
		return
	}
	cnt := len(br) &^ 3
	k256, von, m, rnd := bc(256), bc(oneOverN), bc(4095), bc(2048)
	for j := 0; j < cnt; j += 4 {
		x := k256.Sub(ld(ar[j:])).Mul(von)
		b := ld(hs[j:])
		x.Mul(b.ShiftAllRight(12)).Add(x.Mul(b.And(m)).Add(rnd).ShiftAllRight(12)).Store(br[j:])
	}
	boxBScalar(br[cnt:], ar[cnt:], hs[cnt:], oneOverN)
}

func upscaleInterior(out, row []int32, pos, stepX int, pmax int32) {
	if !useSIMD {
		upscaleInteriorScalar(out, row, pos, stepX, pmax)
		return
	}
	const (
		bits  = 14
		mask  = 1<<bits - 1
		extra = 8
	)
	n := len(out) &^ 3
	rnd, zero, vmax := bc(64), bc(0), bc(pmax)
	tap := func(p int) v4 {
		sx := p>>bits - 3
		f := &upscaleFilters[(p&mask)>>extra]
		w := row[sx : sx+8 : sx+8]
		return ld(w[0:4]).Mul(archsimd.LoadInt32x4Array((*[4]int32)(f[0:4]))).
			Add(ld(w[4:8]).Mul(archsimd.LoadInt32x4Array((*[4]int32)(f[4:8]))))
	}
	for x := 0; x < n; x += 4 {
		v0 := tap(pos)
		v1 := tap(pos + stepX)
		v2 := tap(pos + 2*stepX)
		v3 := tap(pos + 3*stepX)
		pos += 4 * stepX
		v0.ConcatAddPairs(v1).ConcatAddPairs(v2.ConcatAddPairs(v3)).
			Add(rnd).ShiftAllRight(7).Max(zero).Min(vmax).Store(out[x:])
	}
	upscaleInteriorScalar(out[n:], row, pos, stepX, pmax)
}

// boxRow fuses hBox, boxZ, the a2 lookup and boxB for one output row of
// the box filter process: ar/br get A and B of bw columns from the
// vertical window sums vs/vq (vs[0] = leftmost column of output 0).
func boxRow(ar, br, vs, vq []int32, r int, n, sc int32, sha, shb uint, oneOverN int32, s *Scratch) bool {
	if !useSIMD {
		return false
	}
	var rnda, rndb int32
	if sha > 0 {
		rnda, rndb = 1<<(sha-1), 1<<(shb-1)
	}
	cnt := len(ar) &^ 3
	vra, vrb, vn, zero := bc(rnda), bc(rndb), bc(n), bc(0)
	vsc := bc(sc).ToBits()
	rnd := bc(1 << 19).ToBits()
	lim := bc(255).ToBits()
	k256, von, m, rnd12 := bc(256), bc(oneOverN), bc(4095), bc(2048)
	var zt [4]uint32
	for j := 0; j < cnt; j += 4 {
		var hs, hq v4
		if r == 1 {
			hs = ld(vs[j:]).Add(ld(vs[j+1:])).Add(ld(vs[j+2:]))
			hq = ld(vq[j:]).Add(ld(vq[j+1:])).Add(ld(vq[j+2:]))
		} else {
			hs = ld(vs[j:]).Add(ld(vs[j+1:])).Add(ld(vs[j+2:])).Add(ld(vs[j+3:])).Add(ld(vs[j+4:]))
			hq = ld(vq[j:]).Add(ld(vq[j+1:])).Add(ld(vq[j+2:])).Add(ld(vq[j+3:])).Add(ld(vq[j+4:]))
		}
		aa := hq.Add(vra).ShiftAllRight(uint64(sha))
		d := hs.Add(vrb).ShiftAllRight(uint64(shb))
		p := aa.Mul(vn).Sub(d.Mul(d)).Max(zero).ToBits()
		p.Mul(vsc).Add(rnd).ShiftAllRight(20).Min(lim).StoreArray(&zt)
		a := archsimd.LoadInt32x4Array(&[4]int32{xByXPlus1[zt[0]], xByXPlus1[zt[1]], xByXPlus1[zt[2]], xByXPlus1[zt[3]]})
		a.Store(ar[j:])
		x := k256.Sub(a).Mul(von)
		x.Mul(hs.ShiftAllRight(12)).Add(x.Mul(hs.And(m)).Add(rnd12).ShiftAllRight(12)).Store(br[j:])
	}
	if cnt < len(ar) {
		t := len(ar) - cnt
		s.hs = grow(s.hs, t)
		s.hq = grow(s.hq, t)
		s.z = grow(s.z, t)
		hs, hq, z := s.hs[:t], s.hq[:t], s.z[:t]
		hBoxScalar(hs, hq, vs[cnt:], vq[cnt:], r)
		boxZScalar(z, hs, hq, n, sc, sha, shb)
		for j, v := range z {
			ar[cnt+j] = xByXPlus1[v]
		}
		boxBScalar(br[cnt:], ar[cnt:], hs, oneOverN)
	}
	return true
}

// slideRow moves the vertical window by one row: vs += in - out,
// vq += in*in - out*out.
func slideRow(vs, vq, out, in []int32) {
	if !useSIMD {
		subRowScalar(vs, vq, out)
		addRowScalar(vs, vq, in)
		return
	}
	n := len(vs) &^ 3
	for c := 0; c < n; c += 4 {
		o, i := ld(out[c:]), ld(in[c:])
		ld(vs[c:]).Add(i.Sub(o)).Store(vs[c:])
		ld(vq[c:]).Add(i.Mul(i).Sub(o.Mul(o))).Store(vq[c:])
	}
	subRowScalar(vs[n:], vq[n:], out[n:])
	addRowScalar(vs[n:], vq[n:], in[n:])
}
