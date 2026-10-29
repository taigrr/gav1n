//go:build goexperiment.simd && (amd64 || arm64)

package lf

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

// filterEdge8 filters 8 contiguous samples along a horizontal edge using
// 16-bit lanes. All candidate filters are evaluated and selected per lane.
// Thresholds are already scaled by bitDepth.
func filterEdge8[P pixel.Pixel](buf []P, off, pitch, fl, lim, blim, thr, bd int) {
	taps := tapsOf(fl)
	var v [14]archsimd.Int16x8
	for k := 7 - taps; k < 7+taps; k++ {
		v[k] = load8(buf, off+(k-7)*pitch)
	}
	var w [14]archsimd.Int16x8
	if lo, hi, ok := filterCore(&v, &w, taps, lim, blim, thr, bd); ok {
		store(buf, off, pitch, &w, lo, hi)
	}
}

// filterEdge8T filters 8 consecutive rows across a vertical edge at column
// off (rows stride apart): the rows are loaded, transposed into tap vectors
// for filterCore and transposed back.
func filterEdge8T[P pixel.Pixel](buf []P, off, stride, fl, lim, blim, thr, bd int) {
	taps := tapsOf(fl)
	var v [14]archsimd.Int16x8
	var rl, rr [8]archsimd.Int16x8
	if taps == 2 {
		// only p1..q1 are read: neighbouring 4x4 edges may be filtering
		// the samples beyond them concurrently
		for y := range 8 {
			rl[y] = load4mid(buf, off+y*stride-2)
		}
		t := transpose8(&rl)
		copy(v[3:11], t[:])
	} else if taps <= 4 {
		for y := range 8 {
			rl[y] = load8(buf, off+y*stride-4)
		}
		t := transpose8(&rl)
		copy(v[3:11], t[:])
	} else {
		for y := range 8 {
			rl[y] = load8(buf, off+y*stride-8)
			rr[y] = load8(buf, off+y*stride)
		}
		rl, rr = transpose8(&rl), transpose8(&rr)
		copy(v[0:7], rl[1:8])
		copy(v[7:14], rr[0:7])
	}
	var w [14]archsimd.Int16x8
	lo, hi, ok := filterCore(&v, &w, taps, lim, blim, thr, bd)
	if !ok {
		return
	}
	// Only taps [lo, hi) may be written: neighbouring edges (possibly in
	// another column chunk) own the samples beyond them.
	if taps <= 4 {
		copy(rl[:], w[3:11])
		rl = transpose8(&rl)
		for y := range 8 {
			storeSpan(buf, off+y*stride-4, rl[y], lo-3, hi-3)
		}
		return
	}
	copy(rl[1:8], w[0:7])
	copy(rr[0:7], w[7:14])
	rl, rr = transpose8(&rl), transpose8(&rr)
	for y := range 8 {
		storeSpan(buf, off+y*stride-8, rl[y], lo+1, 8)
		storeSpan(buf, off+y*stride, rr[y], 0, hi-7)
	}
}

// storeSpan writes lanes [a, b) of x to buf[o+a : o+b].
func storeSpan[P pixel.Pixel](buf []P, o int, x archsimd.Int16x8, a, b int) {
	var t [8]int16
	x.StoreArray(&t)
	d := buf[o+a : o+b]
	for i := range d {
		d[i] = P(t[a+i])
	}
}

func tapsOf(fl int) int {
	switch fl {
	case 6:
		return 3
	case 8:
		return 4
	case 16:
		return 7
	}
	return 2
}

// transpose8 transposes an 8x8 block of 16-bit lanes.
func transpose8(r *[8]archsimd.Int16x8) (c [8]archsimd.Int16x8) {
	z16 := func(a, b archsimd.Int16x8) (archsimd.Uint32x4, archsimd.Uint32x4) {
		return a.InterleaveLo(b).ToBits().ReshapeToUint32s(), a.InterleaveHi(b).ToBits().ReshapeToUint32s()
	}
	t0, t1 := z16(r[0], r[1])
	t2, t3 := z16(r[2], r[3])
	t4, t5 := z16(r[4], r[5])
	t6, t7 := z16(r[6], r[7])
	z32 := func(a, b archsimd.Uint32x4) (archsimd.Uint64x2, archsimd.Uint64x2) {
		return a.InterleaveLo(b).ReshapeToUint64s(), a.InterleaveHi(b).ReshapeToUint64s()
	}
	u0, u1 := z32(t0, t2)
	u2, u3 := z32(t1, t3)
	u4, u5 := z32(t4, t6)
	u6, u7 := z32(t5, t7)
	z64 := func(a, b archsimd.Uint64x2) (archsimd.Int16x8, archsimd.Int16x8) {
		return a.InterleaveLo(b).ReshapeToUint16s().BitsToInt16(), a.InterleaveHi(b).ReshapeToUint16s().BitsToInt16()
	}
	c[0], c[1] = z64(u0, u4)
	c[2], c[3] = z64(u1, u5)
	c[4], c[5] = z64(u2, u6)
	c[6], c[7] = z64(u3, u7)
	return
}

// filterCore runs the edge filter (7.14.6) on tap vectors v[7-taps ..
// 7+taps) (v[7] = q0); it returns the filtered taps, the modified range
// and false when no lane is filtered.
func filterCore(v, w *[14]archsimd.Int16x8, taps, lim, blim, thr, bd int) (lo, hi int, ok bool) {
	p1, p0, q0, q1 := v[5], v[6], v[7], v[8]
	ap := p1.Sub(p0).Abs()
	aq := q1.Sub(q0).Abs()
	m := ap.Max(aq)
	if taps >= 3 {
		m = m.Max(v[4].Sub(p1).Abs()).Max(v[9].Sub(q1).Abs())
	}
	if taps >= 4 {
		m = m.Max(v[3].Sub(v[4]).Abs()).Max(v[10].Sub(v[9]).Abs())
	}
	comb := p0.Sub(q0).Abs().ShiftAllLeft(1).Add(p1.Sub(q1).Abs().ShiftAllRight(1))
	fmask := m.LessEqual(archsimd.BroadcastInt16x8(int16(lim))).And(comb.LessEqual(archsimd.BroadcastInt16x8(int16(blim))))
	if !anyLane(fmask) {
		return 0, 0, false
	}
	hm := ap.Max(aq)
	thrV := archsimd.BroadcastInt16x8(int16(thr))
	hev := hm.Greater(thrV)
	notHev := hm.LessEqual(thrV)

	// Narrow filter.
	offV := archsimd.BroadcastInt16x8(int16(0x80 << uint(bd-8)))
	loV := archsimd.BroadcastInt16x8(int16(-(1 << uint(bd-1))))
	hiV := archsimd.BroadcastInt16x8(int16((1 << uint(bd-1)) - 1))
	clamp := func(x archsimd.Int16x8) archsimd.Int16x8 { return x.Max(loV).Min(hiV) }
	ps1, ps0, qs0, qs1 := p1.Sub(offV), p0.Sub(offV), q0.Sub(offV), q1.Sub(offV)
	f := clamp(ps1.Sub(qs1)).Masked(hev)
	d := qs0.Sub(ps0)
	f = clamp(f.Add(d).Add(d).Add(d))
	f1 := clamp(f.Add(archsimd.BroadcastInt16x8(4))).ShiftAllRight(3)
	f2 := clamp(f.Add(archsimd.BroadcastInt16x8(3))).ShiftAllRight(3)
	nq0 := clamp(qs0.Sub(f1)).Add(offV)
	np0 := clamp(ps0.Add(f2)).Add(offV)
	f3 := f1.Add(archsimd.BroadcastInt16x8(1)).ShiftAllRight(1)
	nq1 := clamp(qs1.Sub(f3)).Add(offV).IfElse(notHev, q1)
	np1 := clamp(ps1.Add(f3)).Add(offV).IfElse(notHev, p1)

	if taps == 2 {
		v[5] = np1.IfElse(fmask, p1)
		v[6] = np0.IfElse(fmask, p0)
		v[7] = nq0.IfElse(fmask, q0)
		v[8] = nq1.IfElse(fmask, q1)
		*w = *v
		return 5, 9, true
	}

	one := archsimd.BroadcastInt16x8(int16(1 << uint(bd-8)))
	fm := ap.Max(aq).Max(v[4].Sub(p0).Abs()).Max(v[9].Sub(q0).Abs())
	if taps >= 4 {
		fm = fm.Max(v[3].Sub(p0).Abs()).Max(v[10].Sub(q0).Abs())
	}
	flat := fm.LessEqual(one).And(fmask)
	narrowSel := fm.Greater(one).And(fmask)

	*w = *v
	switch taps {
	case 3:
		wide(w, v, 0)
		lo, hi = 5, 9
	case 4:
		wide(w, v, 1)
		lo, hi = 4, 10
	default:
		fm2 := v[0].Sub(p0).Abs().Max(v[13].Sub(q0).Abs()).
			Max(v[1].Sub(p0).Abs()).Max(v[12].Sub(q0).Abs()).
			Max(v[2].Sub(p0).Abs()).Max(v[11].Sub(q0).Abs())
		flat2 := fm2.LessEqual(one).And(flat)
		var w8 [14]archsimd.Int16x8
		w8 = *v
		wide(&w8, v, 1)
		wide(w, v, 2)
		for k := 1; k < 13; k++ {
			w[k] = w[k].IfElse(flat2, w8[k])
		}
		lo, hi = 1, 13
	}
	for k := lo; k < hi; k++ {
		w[k] = w[k].IfElse(flat, v[k])
	}
	w[5] = np1.IfElse(narrowSel, w[5])
	w[6] = np0.IfElse(narrowSel, w[6])
	w[7] = nq0.IfElse(narrowSel, w[7])
	w[8] = nq1.IfElse(narrowSel, w[8])
	return lo, hi, true
}

// wide computes the wide filter (7.14.6.4) outputs into w with a sliding
// sum. Sums fit in uint16 for every bit depth (16*4095+8 < 65536), so
// wrapping 16-bit adds and a logical shift are exact.
func wide(w, v *[14]archsimd.Int16x8, c int) {
	var u [14]archsimd.Uint16x8
	lo, hi := 3, 11
	if c == 2 {
		lo, hi = 0, 14
	}
	for k := lo; k < hi; k++ {
		u[k] = v[k].ConvertToUint16()
	}
	switch c {
	case 0:
		p2, p1, p0, q0, q1, q2 := u[4], u[5], u[6], u[7], u[8], u[9]
		t := p2.Add(p2).Add(p2).Add(p1.Add(p0).ShiftAllLeft(1)).Add(q0).Add(archsimd.BroadcastUint16x8(4))
		w[5] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q0).Add(q1).Sub(p2).Sub(p2)
		w[6] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q1).Add(q2).Sub(p2).Sub(p1)
		w[7] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q2).Add(q2).Sub(p1).Sub(p0)
		w[8] = t.ShiftAllRight(3).ConvertToInt16()
	case 1:
		p3, p2, p1, p0, q0, q1, q2, q3 := u[3], u[4], u[5], u[6], u[7], u[8], u[9], u[10]
		t := p3.Add(p3).Add(p3).Add(p2.Add(p2)).Add(p1).Add(p0).Add(q0).Add(archsimd.BroadcastUint16x8(4))
		w[4] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(p1).Add(q1).Sub(p3).Sub(p2)
		w[5] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(p0).Add(q2).Sub(p3).Sub(p1)
		w[6] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q0).Add(q3).Sub(p3).Sub(p0)
		w[7] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q1).Add(q3).Sub(p2).Sub(q0)
		w[8] = t.ShiftAllRight(3).ConvertToInt16()
		t = t.Add(q2).Add(q3).Sub(p1).Sub(q1)
		w[9] = t.ShiftAllRight(3).ConvertToInt16()
	default:
		p6 := u[0]
		t := p6.ShiftAllLeft(3).Sub(p6).Add(u[1].Add(u[2]).ShiftAllLeft(1)).
			Add(u[3]).Add(u[4]).Add(u[5]).Add(u[6]).Add(u[7]).Add(archsimd.BroadcastUint16x8(8))
		for i := -6; i < 6; i++ {
			w[i+7] = t.ShiftAllRight(4).ConvertToInt16()
			if i < 5 {
				t = t.Add(u[i+9]).Add(u[min(i+14, 13)]).Sub(u[max(i+1, 0)]).Sub(u[i+6])
			}
		}
	}
}

func store[P pixel.Pixel](buf []P, off, pitch int, w *[14]archsimd.Int16x8, lo, hi int) {
	for k := lo; k < hi; k++ {
		store8(buf, off+(k-7)*pitch, w[k])
	}
}

func load8[P pixel.Pixel](buf []P, o int) archsimd.Int16x8 {
	if unsafe.Sizeof(P(0)) == 1 {
		x := *(*uint64)(unsafe.Pointer(&buf[o : o+8][0]))
		return archsimd.BroadcastUint64x2(x).ReshapeToUint8s().ExtendLo8ToUint16().ConvertToInt16()
	}
	return archsimd.LoadUint16x8Array((*[8]uint16)(unsafe.Pointer(&buf[o : o+8][0]))).ConvertToInt16()
}

func store8[P pixel.Pixel](buf []P, o int, x archsimd.Int16x8) {
	if unsafe.Sizeof(P(0)) == 1 {
		*(*uint64)(unsafe.Pointer(&buf[o : o+8][0])) = x.ConvertToUint16().TruncToUint8().ReshapeToUint64s().GetElem(0)
		return
	}
	x.ConvertToUint16().StoreArray((*[8]uint16)(unsafe.Pointer(&buf[o : o+8][0])))
}

// load4mid loads buf[o : o+4] into lanes 2..5 (other lanes zero).
func load4mid[P pixel.Pixel](buf []P, o int) archsimd.Int16x8 {
	if unsafe.Sizeof(P(0)) == 1 {
		x := uint64(*(*uint32)(unsafe.Pointer(&buf[o : o+4][0]))) << 16
		return archsimd.BroadcastUint64x2(x).ReshapeToUint8s().ExtendLo8ToUint16().ConvertToInt16()
	}
	var t [8]uint16
	copy(t[2:6], unsafe.Slice((*uint16)(unsafe.Pointer(&buf[o : o+4][0])), 4))
	return archsimd.LoadUint16x8Array(&t).ConvertToInt16()
}
