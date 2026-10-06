//go:build goexperiment.simd && (amd64 || arm64)

package lf

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
)

// filterEdge8 filters 8 contiguous samples along a horizontal edge using
// 16-bit lanes. All candidate filters are evaluated and selected per lane.
// Thresholds are already scaled by bitDepth.
func filterEdge8[P pixel.Pixel](buf []P, off, pitch, fl, lim, blim, thr, bd int) {
	taps := 2
	switch fl {
	case 6:
		taps = 3
	case 8:
		taps = 4
	case 16:
		taps = 7
	}
	var v [14]archsimd.Int16x8
	for k := 7 - taps; k < 7+taps; k++ {
		v[k] = load8(buf, off+(k-7)*pitch)
	}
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
		return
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
		store(buf, off, pitch, &v, 5, 9)
		return
	}

	one := archsimd.BroadcastInt16x8(int16(1 << uint(bd-8)))
	fm := ap.Max(aq).Max(v[4].Sub(p0).Abs()).Max(v[9].Sub(q0).Abs())
	if taps >= 4 {
		fm = fm.Max(v[3].Sub(p0).Abs()).Max(v[10].Sub(q0).Abs())
	}
	flat := fm.LessEqual(one).And(fmask)
	narrowSel := fm.Greater(one).And(fmask)

	var lo, hi int
	var w [14]archsimd.Int16x8
	w = v
	switch taps {
	case 3:
		wide(&w, &v, 0)
		lo, hi = 5, 9
	case 4:
		wide(&w, &v, 1)
		lo, hi = 4, 10
	default:
		fm2 := v[0].Sub(p0).Abs().Max(v[13].Sub(q0).Abs()).
			Max(v[1].Sub(p0).Abs()).Max(v[12].Sub(q0).Abs()).
			Max(v[2].Sub(p0).Abs()).Max(v[11].Sub(q0).Abs())
		flat2 := fm2.LessEqual(one).And(flat)
		var w8 [14]archsimd.Int16x8
		w8 = v
		wide(&w8, &v, 1)
		wide(&w, &v, 2)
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
	store(buf, off, pitch, &w, lo, hi)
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
	switch b := any(buf).(type) {
	case []uint8:
		var t [16]uint8
		copy(t[:8], b[o:o+8])
		return archsimd.LoadUint8x16Array(&t).ExtendLo8ToUint16().ConvertToInt16()
	case []uint16:
		return archsimd.LoadUint16x8(b[o : o+8]).ConvertToInt16()
	}
	var t [8]int16
	for i := range 8 {
		t[i] = int16(buf[o+i])
	}
	return archsimd.LoadInt16x8Array(&t)
}

func store8[P pixel.Pixel](buf []P, o int, x archsimd.Int16x8) {
	switch b := any(buf).(type) {
	case []uint8:
		var t [16]uint8
		x.ConvertToUint16().TruncToUint8().StoreArray(&t)
		copy(b[o:o+8], t[:8])
		return
	case []uint16:
		x.ConvertToUint16().Store(b[o : o+8])
		return
	}
	var t [8]int16
	x.StoreArray(&t)
	for i := range 8 {
		buf[o+i] = P(t[i])
	}
}
