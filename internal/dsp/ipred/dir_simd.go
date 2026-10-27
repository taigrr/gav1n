//go:build goexperiment.simd && (amd64 || arm64)

package ipred

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// The vector directional predictor works on uint16 copies of the edges
// (bit depth <= 10, so (a*(32-s)+b*s+16)>>5 fits 16-bit lanes). In an edge
// segment, index dpad+k holds spec index k. Upsampled edges U are split
// into even/odd segments: e[dpad+t] = U[2t-2], o[dpad+t] = U[2t-1], which
// makes the stride-2 reads contiguous.
const (
	dpad     = 16
	segSmall = 64
	segBig   = dpad + 2*128 + 64 + 16
)

type u16 = archsimd.Uint16x8

var iota16 = archsimd.LoadUint16x8Array(&[8]uint16{0, 1, 2, 3, 4, 5, 6, 7})

type edge struct {
	e, o []uint16
	up   int
}

// at returns the segments and offsets holding U[x+(k<<up)] and
// U[x+(k<<up)+1] in lane k.
func (g *edge) at(x int) ([]uint16, int, []uint16, int) {
	if g.up == 0 {
		i := dpad + x
		return g.e, i, g.e, i + 1
	}
	if x&1 == 0 {
		q := dpad + x>>1 + 1
		return g.e, q, g.o, q
	}
	q := dpad + (x+1)>>1
	return g.o, q, g.e, q + 1
}

type weights struct{ s, s32 u16 }

func mkW(sh int) weights {
	return weights{archsimd.BroadcastUint16x8(uint16(sh)), archsimd.BroadcastUint16x8(uint16(32 - sh))}
}

func ld16(b []uint16, i int) u16 { return archsimd.LoadUint16x8Array((*[8]uint16)(b[i : i+8])) }

func (g *edge) lerp(x int, w weights, r16 u16) u16 {
	a, i, b, j := g.at(x)
	return ld16(a, i).Mul(w.s32).Add(ld16(b, j).Mul(w.s)).Add(r16).ShiftAllRight(5)
}

// lerpClamped is lerp for lanes whose result may be discarded: the read
// position is clamped into the segment.
func (g *edge) lerpClamped(x int, w weights, r16 u16) u16 {
	a, i, b, j := g.at(x)
	i = min(max(i, 0), len(a)-8)
	j = min(max(j, 0), len(b)-8)
	return ld16(a, i).Mul(w.s32).Add(ld16(b, j).Mul(w.s)).Add(r16).ShiftAllRight(5)
}

// put stores the first n (4 or 8) lanes of v to row.
func put[P pixel.Pixel](row []P, v u16, n int) {
	_ = row[n-1]
	p := unsafe.Pointer(unsafe.SliceData(row))
	if unsafe.Sizeof(P(0)) == 1 {
		if n == 8 {
			storeU8x8((*[8]uint8)(p), v)
		} else {
			storeU8x4((*[4]uint8)(p), v)
		}
		return
	}
	if n == 8 {
		v.StoreArray((*[8]uint16)(p))
	} else {
		storeU16x4((*[4]uint16)(p), v)
	}
}

// tr8 transposes an 8x8 block of 16-bit lanes (three perfect shuffles).
func tr8(r *[8]u16) {
	a0, a1, a2, a3, a4, a5, a6, a7 := r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7]
	for range 3 {
		a0, a1, a2, a3, a4, a5, a6, a7 = a0.InterleaveLo(a4), a0.InterleaveHi(a4),
			a1.InterleaveLo(a5), a1.InterleaveHi(a5),
			a2.InterleaveLo(a6), a2.InterleaveHi(a6),
			a3.InterleaveLo(a7), a3.InterleaveHi(a7)
	}
	r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7] = a0, a1, a2, a3, a4, a5, a6, a7
}

func directional[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P, topLeft P, p *Params, bitDepth int) {
	pAngle := int(spec.Mode_To_Angle[mode]) + p.AngleDelta*spec.ANGLE_STEP
	if useSIMD && bitDepth <= 10 && pAngle != 90 && pAngle != 180 {
		var ok bool
		if w+h <= 16 {
			var buf [6 * segSmall]uint16
			ok = dirSIMD(dst, stride, pAngle, w, h, above, left, topLeft, p, bitDepth, buf[:], segSmall)
		} else {
			var buf [2 * segBig]uint16
			ok = dirSIMD(dst, stride, pAngle, w, h, above, left, topLeft, p, bitDepth, buf[:], segBig)
		}
		if ok {
			return
		}
	}
	directionalScalar(dst, stride, mode, w, h, above, left, topLeft, p, bitDepth)
}

// edgeFilter16 is edgeFilter on a uint16 segment.
func edgeFilter16(e []uint16, sz, strength int) {
	if strength == 0 {
		return
	}
	var t, o [129 + 4 + 16]uint16
	src := e[dpad-1 : dpad-1+sz]
	t[0], t[1] = src[0], src[0]
	copy(t[2:], src)
	t[sz+2], t[sz+3] = src[sz-1], src[sz-1]
	k := &spec.Intra_Edge_Kernel[strength-1]
	k0 := archsimd.BroadcastUint16x8(uint16(k[0]))
	k1 := archsimd.BroadcastUint16x8(uint16(k[1]))
	k2 := archsimd.BroadcastUint16x8(uint16(k[2]))
	r8 := archsimd.BroadcastUint16x8(8)
	for i := 1; i < sz; i += 8 {
		s := ld16(t[:], i).Add(ld16(t[:], i+4)).Mul(k0)
		s = s.Add(ld16(t[:], i+1).Add(ld16(t[:], i+3)).Mul(k1))
		s = s.Add(ld16(t[:], i+2).Mul(k2))
		s.Add(r8).ShiftAllRight(4).StoreArray((*[8]uint16)(o[i : i+8]))
	}
	copy(e[dpad:dpad+sz-1], o[1:sz])
}

// edgeUpsample16 is edgeUpsample writing the even/odd split segments.
// numPx <= 16; the 4-tap sum fits int16 for bit depth <= 10.
func edgeUpsample16(e, ev, od []uint16, numPx int, maxV int32) {
	var d [32]uint16
	d[0] = e[dpad-1]
	copy(d[1:numPx+2], e[dpad-1:dpad+numPx])
	d[numPx+2] = e[dpad+numPx-1]
	ev[dpad] = d[0]
	copy(ev[dpad+1:dpad+1+numPx], d[2:numPx+2])
	k9 := archsimd.BroadcastInt16x8(9)
	r8 := archsimd.BroadcastInt16x8(8)
	zero := archsimd.BroadcastInt16x8(0)
	mx := archsimd.BroadcastInt16x8(int16(maxV))
	var o [16]uint16
	for i := 0; i < numPx; i += 8 {
		d0 := ld16(d[:], i).ConvertToInt16()
		d1 := ld16(d[:], i+1).ConvertToInt16()
		d2 := ld16(d[:], i+2).ConvertToInt16()
		d3 := ld16(d[:], i+3).ConvertToInt16()
		s := d1.Add(d2).Mul(k9).Sub(d0).Sub(d3).Add(r8).ShiftAllRight(4).Max(zero).Min(mx)
		s.ConvertToUint16().StoreArray((*[8]uint16)(o[i : i+8]))
	}
	copy(od[dpad:dpad+numPx], o[:numPx])
}

func dirSIMD[P pixel.Pixel](dst []P, stride, pAngle, w, h int, above, left []P, topLeft P, p *Params, bitDepth int, buf []uint16, seg int) bool {
	n := w + h
	A := edge{e: buf[:seg]}
	L := edge{e: buf[seg : 2*seg]}
	ae, le := A.e[dpad:dpad+n], L.e[dpad:dpad+n]
	for i := range ae {
		ae[i] = uint16(above[i])
		le[i] = uint16(left[i])
	}
	A.e[dpad-1], L.e[dpad-1] = uint16(topLeft), uint16(topLeft)
	if p.EnableEdgeFilter {
		if pAngle > 90 && pAngle < 180 && n >= 24 {
			c := (L.e[dpad]*5 + A.e[dpad-1]*6 + A.e[dpad]*5 + 8) >> 4
			A.e[dpad-1], L.e[dpad-1] = c, c
		}
		ft := p.SmoothNeighbor
		if p.HaveAbove {
			numPx := min(w, p.AboveInFrame) + 1
			if pAngle < 90 {
				numPx += h
			}
			edgeFilter16(A.e, numPx, FilterStrength(w, h, ft, pAngle-90))
		}
		if p.HaveLeft {
			numPx := min(h, p.LeftInFrame) + 1
			if pAngle > 180 {
				numPx += w
			}
			edgeFilter16(L.e, numPx, FilterStrength(w, h, ft, pAngle-180))
		}
		maxV := int32(1)<<uint(bitDepth) - 1
		if UseUpsample(w, h, ft, pAngle-90) {
			if len(buf) < 6*seg {
				return false
			}
			numPx := w
			if pAngle < 90 {
				numPx += h
			}
			A = edge{e: buf[2*seg : 3*seg], o: buf[3*seg : 4*seg], up: 1}
			edgeUpsample16(buf[:seg], A.e, A.o, numPx, maxV)
		}
		if UseUpsample(w, h, ft, pAngle-180) {
			if len(buf) < 6*seg {
				return false
			}
			numPx := h
			if pAngle > 180 {
				numPx += w
			}
			L = edge{e: buf[4*seg : 5*seg], o: buf[5*seg : 6*seg], up: 1}
			edgeUpsample16(buf[seg:2*seg], L.e, L.o, numPx, maxV)
		}
	}
	r16 := archsimd.BroadcastUint16x8(16)
	switch {
	case pAngle < 90:
		dirZ1(dst, stride, w, h, &A, int(spec.Dr_Intra_Derivative[pAngle]), r16)
	case pAngle < 180:
		dirZ2(dst, stride, w, h, &A, &L, int(spec.Dr_Intra_Derivative[180-pAngle]), int(spec.Dr_Intra_Derivative[pAngle-90]), r16)
	default:
		dy := int(spec.Dr_Intra_Derivative[270-pAngle])
		maxX := (max(w, 8)*dy)>>(6-L.up) + ((h+7)&^7-8)<<L.up
		if dpad+maxX>>L.up+1+8 > seg {
			return false
		}
		dirZ3(dst, stride, w, h, &L, dy, r16)
	}
	return true
}

func dirZ1[P pixel.Pixel](dst []P, stride, w, h int, A *edge, dx int, r16 u16) {
	n := w + h
	up := A.up
	maxBaseX := (n - 1) << up
	var evs uint16
	if up == 0 {
		evs = A.e[dpad+n-1]
		for k := dpad + n; k < dpad+n+w+10; k++ {
			A.e[k] = evs
		}
	} else {
		evs = A.e[dpad+n]
		for k := dpad + n; k < dpad+n+w+10; k++ {
			A.e[k+1] = evs
			A.o[k] = evs
		}
	}
	ev := archsimd.BroadcastUint16x8(evs)
	step := min(w, 8)
	for i := range h {
		idx := (i + 1) * dx
		base := idx >> (6 - up)
		row := dst[i*stride : i*stride+w]
		if base >= maxBaseX {
			for j := 0; j < w; j += step {
				put(row[j:], ev, step)
			}
			continue
		}
		wt := mkW(((idx << up) >> 1) & 31)
		for j := 0; j < w; j += step {
			put(row[j:], A.lerp(base+j<<up, wt, r16), step)
		}
	}
}

func dirZ2[P pixel.Pixel](dst []P, stride, w, h int, A, L *edge, dx, dy int, r16 u16) {
	upA, upL := A.up, L.up
	minBase := -(1 << upA)
	// js(i): first column predicted from the above edge in row i.
	js := func(i int) int {
		cb := (-(i + 1) * dx) >> (6 - upA)
		return (minBase - cb + 1<<upA - 1) >> upA
	}
	for i0 := 0; i0 < h; i0 += 8 {
		nr := min(8, h-i0)
		jsLast := js(i0 + nr - 1)
		for j0 := 0; j0 < w; j0 += 8 {
			nc := min(8, w-j0)
			var lv [8]u16
			if jsLast > j0 {
				for k := range nc {
					c := -(j0 + k + 1) * dy
					lv[k] = L.lerpClamped(c>>(6-upL)+i0<<upL, mkW(((c<<upL)>>1)&31), r16)
				}
				tr8(&lv)
			}
			for r := range nr {
				c := -(i0 + r + 1) * dx
				s := js(i0 + r)
				v := lv[r]
				if s < j0+8 {
					v = A.lerpClamped(c>>(6-upA)+j0<<upA, mkW(((c<<upA)>>1)&31), r16)
					if s > j0 {
						m := iota16.Less(archsimd.BroadcastUint16x8(uint16(s - j0)))
						v = lv[r].IfElse(m, v)
					}
				}
				put(dst[(i0+r)*stride+j0:], v, nc)
			}
		}
	}
}

func dirZ3[P pixel.Pixel](dst []P, stride, w, h int, L *edge, dy int, r16 u16) {
	up := L.up
	for j0 := 0; j0 < w; j0 += 8 {
		nc := min(8, w-j0)
		var base [8]int
		var wt [8]weights
		for k := range nc {
			idx := (j0 + k + 1) * dy
			base[k], wt[k] = idx>>(6-up), mkW(((idx<<up)>>1)&31)
		}
		for i0 := 0; i0 < h; i0 += 8 {
			var c [8]u16
			for k := range nc {
				c[k] = L.lerp(base[k]+i0<<up, wt[k], r16)
			}
			tr8(&c)
			for r := range min(8, h-i0) {
				put(dst[(i0+r)*stride+j0:], c[r], nc)
			}
		}
	}
}
