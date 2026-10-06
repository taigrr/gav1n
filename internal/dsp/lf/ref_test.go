package lf

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// ---- literal transcription of spec 7.14.4 (limits) and 7.14.6 ----

func refAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func refClip3(lo, hi, v int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func refRound2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << uint(n-1))) >> uint(n)
}

func refLimits(lvl, sharpness int) (limit, blimit, thresh int) {
	shift := 0
	if sharpness > 4 {
		shift = 2
	} else if sharpness > 0 {
		shift = 1
	}
	if sharpness > 0 {
		limit = refClip3(1, 9-sharpness, lvl>>shift)
	} else {
		limit = max(1, lvl>>shift)
	}
	blimit = 2*(lvl+2) + limit
	thresh = lvl >> 4
	return
}

type refFrame struct {
	buf      []int
	o, pitch int
	bitDepth int
}

func (f *refFrame) at(k int) int     { return f.buf[f.o+k*f.pitch] }
func (f *refFrame) set(k int, v int) { f.buf[f.o+k*f.pitch] = v }

func refSampleFilter(f *refFrame, plane, limit, blimit, thresh, filterSize int) {
	hevMask, filterMask, flatMask, flatMask2 := refFilterMask(f, plane, limit, blimit, thresh, filterSize)
	if !filterMask {
	} else if filterSize == 4 || !flatMask {
		refNarrow(f, hevMask)
	} else if filterSize == 8 || !flatMask2 {
		refWide(f, plane, 3)
	} else {
		refWide(f, plane, 4)
	}
}

func refFilterMask(f *refFrame, plane, limit, blimit, thresh, filterSize int) (hevMask, filterMask, flatMask, flatMask2 bool) {
	BitDepth := f.bitDepth
	q0, q1, q2, q3 := f.at(0), f.at(1), 0, 0
	p0, p1, p2, p3 := f.at(-1), f.at(-2), 0, 0
	var q4, q5, q6, p4, p5, p6 int
	threshBd := thresh << (BitDepth - 8)
	hevMask = hevMask || refAbs(p1-p0) > threshBd
	hevMask = hevMask || refAbs(q1-q0) > threshBd
	var filterLen int
	if filterSize == 4 {
		filterLen = 4
	} else if plane != 0 {
		filterLen = 6
	} else if filterSize == 8 {
		filterLen = 8
	} else {
		filterLen = 16
	}
	if filterLen >= 6 {
		q2, p2 = f.at(2), f.at(-3)
	}
	if filterLen >= 8 {
		q3, p3 = f.at(3), f.at(-4)
	}
	if filterLen >= 16 {
		q4, q5, q6 = f.at(4), f.at(5), f.at(6)
		p4, p5, p6 = f.at(-5), f.at(-6), f.at(-7)
	}
	limitBd := limit << (BitDepth - 8)
	blimitBd := blimit << (BitDepth - 8)
	mask := false
	mask = mask || refAbs(p1-p0) > limitBd
	mask = mask || refAbs(q1-q0) > limitBd
	mask = mask || refAbs(p0-q0)*2+refAbs(p1-q1)/2 > blimitBd
	if filterLen >= 6 {
		mask = mask || refAbs(p2-p1) > limitBd
		mask = mask || refAbs(q2-q1) > limitBd
	}
	if filterLen >= 8 {
		mask = mask || refAbs(p3-p2) > limitBd
		mask = mask || refAbs(q3-q2) > limitBd
	}
	filterMask = !mask
	thresholdBd := 1 << (BitDepth - 8)
	if filterSize >= 8 {
		mask = false
		mask = mask || refAbs(p1-p0) > thresholdBd
		mask = mask || refAbs(q1-q0) > thresholdBd
		mask = mask || refAbs(p2-p0) > thresholdBd
		mask = mask || refAbs(q2-q0) > thresholdBd
		if filterLen >= 8 {
			mask = mask || refAbs(p3-p0) > thresholdBd
			mask = mask || refAbs(q3-q0) > thresholdBd
		}
		flatMask = !mask
	}
	if filterSize >= 16 {
		mask = false
		mask = mask || refAbs(p6-p0) > thresholdBd
		mask = mask || refAbs(q6-q0) > thresholdBd
		mask = mask || refAbs(p5-p0) > thresholdBd
		mask = mask || refAbs(q5-q0) > thresholdBd
		mask = mask || refAbs(p4-p0) > thresholdBd
		mask = mask || refAbs(q4-q0) > thresholdBd
		flatMask2 = !mask
	}
	return
}

func refNarrow(f *refFrame, hevMask bool) {
	BitDepth := f.bitDepth
	clamp := func(v int) int { return refClip3(-(1 << (BitDepth - 1)), (1<<(BitDepth-1))-1, v) }
	q0, q1, p0, p1 := f.at(0), f.at(1), f.at(-1), f.at(-2)
	ps1 := p1 - (0x80 << (BitDepth - 8))
	ps0 := p0 - (0x80 << (BitDepth - 8))
	qs0 := q0 - (0x80 << (BitDepth - 8))
	qs1 := q1 - (0x80 << (BitDepth - 8))
	filter := 0
	if hevMask {
		filter = clamp(ps1 - qs1)
	}
	filter = clamp(filter + 3*(qs0-ps0))
	filter1 := clamp(filter+4) >> 3
	filter2 := clamp(filter+3) >> 3
	oq0 := clamp(qs0-filter1) + (0x80 << (BitDepth - 8))
	op0 := clamp(ps0+filter2) + (0x80 << (BitDepth - 8))
	f.set(0, oq0)
	f.set(-1, op0)
	if !hevMask {
		filter = refRound2(filter1, 1)
		oq1 := clamp(qs1-filter) + (0x80 << (BitDepth - 8))
		op1 := clamp(ps1+filter) + (0x80 << (BitDepth - 8))
		f.set(1, oq1)
		f.set(-2, op1)
	}
}

func refWide(f *refFrame, plane, log2Size int) {
	var n, n2 int
	if log2Size == 4 {
		n = 6
	} else if plane == 0 {
		n = 3
	} else {
		n = 2
	}
	if log2Size == 3 && plane == 0 {
		n2 = 0
	} else {
		n2 = 1
	}
	var F [16]int
	for i := -n; i < n; i++ {
		t := 0
		for j := -n; j <= n; j++ {
			p := refClip3(-(n + 1), n, i+j)
			tap := 1
			if refAbs(j) <= n2 {
				tap = 2
			}
			t += f.at(p) * tap
		}
		F[i+8] = refRound2(t, log2Size)
	}
	for i := -n; i < n; i++ {
		f.set(i, F[i+8])
	}
}

// ---- tests ----

func flToSize(fl int) (filterSize, plane int) {
	switch fl {
	case 6:
		return 8, 1
	case 8:
		return 8, 0
	case 16:
		return 16, 0
	}
	return 4, 0
}

func TestLimits(t *testing.T) {
	for lvl := range 64 {
		for s := range 8 {
			a, b, c := Limits(lvl, s)
			x, y, z := refLimits(lvl, s)
			if a != x || b != y || c != z {
				t.Fatalf("lvl %d sharp %d", lvl, s)
			}
		}
	}
}

func genEdge(r *rand.Rand, buf []int, bd int) {
	mx := (1 << bd) - 1
	base := r.IntN(mx + 1)
	mode := r.IntN(4)
	amp := 1 << (bd - 8)
	for i := range buf {
		switch mode {
		case 0:
			buf[i] = r.IntN(mx + 1)
		case 1:
			buf[i] = refClip3(0, mx, base+r.IntN(2*amp+1)-amp)
		case 2:
			buf[i] = refClip3(0, mx, base+r.IntN(8*amp+1)-4*amp)
		default:
			buf[i] = refClip3(0, mx, base+r.IntN(3*amp+1)-amp)
		}
	}
}

func testEdge[P uint8 | uint16](t *testing.T, bd int) {
	r := rand.New(rand.NewPCG(uint64(bd), 7))
	const W = 40
	for iter := range 20000 {
		fl := []int{4, 6, 8, 16}[r.IntN(4)]
		lvl := 1 + r.IntN(63)
		sharp := r.IntN(8)
		n := 1 + r.IntN(20)
		vertical := r.IntN(2) == 0
		ints := make([]int, W*W)
		genEdge(r, ints, bd)
		// Inject a step across the edge in some cases.
		if r.IntN(3) == 0 {
			d := r.IntN(8<<(bd-8)) - 4<<(bd-8)
			for y := range W {
				for x := range W {
					c := x
					if !vertical {
						c = y
					}
					if c >= 16 {
						ints[y*W+x] = refClip3(0, (1<<bd)-1, ints[y*W+x]+d)
					}
				}
			}
		}
		pix := make([]P, len(ints))
		for i, v := range ints {
			pix[i] = P(v)
		}
		off, step, pitch := 2*W+16, W, 1
		if !vertical {
			off, step, pitch = 16*W+2, 1, W
		}
		FilterEdge(pix, off, step, pitch, n, fl, lvl, sharp, bd)
		limit, blimit, thresh := refLimits(lvl, sharp)
		fs, plane := flToSize(fl)
		for i := range n {
			refSampleFilter(&refFrame{ints, off + i*step, pitch, bd}, plane, limit, blimit, thresh, fs)
		}
		for i := range ints {
			if int(pix[i]) != ints[i] {
				t.Fatalf("iter %d bd %d fl %d lvl %d sharp %d n %d vert %v: mismatch at %d: got %d want %d",
					iter, bd, fl, lvl, sharp, n, vertical, i, pix[i], ints[i])
			}
		}
	}
}

func TestFilterEdge(t *testing.T) {
	testEdge[uint8](t, 8)
	testEdge[uint16](t, 8)
	testEdge[uint16](t, 10)
	testEdge[uint16](t, 12)
}

func TestFilterSize(t *testing.T) {
	if FilterSize(2, 1, 0, 0) != 8 || FilterSize(3, 3, 1, 0) != 16 || FilterSize(3, 3, 1, 1) != 8 {
		t.Fatal("FilterSize")
	}
}

func BenchmarkFilterEdge(b *testing.B) {
	for _, bd := range []int{8, 10} {
		for _, fl := range []int{4, 6, 8, 16} {
			for _, vert := range []bool{true, false} {
				b.Run(fmt.Sprintf("bd%d/fl%d/vert%v", bd, fl, vert), func(b *testing.B) {
					const W = 64
					r := rand.New(rand.NewPCG(1, 2))
					ints := make([]int, W*W)
					amp := 1 << (bd - 8)
					for i := range ints {
						ints[i] = 100*amp + r.IntN(2*amp)
					}
					off, step, pitch := 16*W+16, W, 1
					if !vert {
						off, step, pitch = 16*W+16, 1, W
					}
					if bd == 8 {
						pix := make([]uint8, len(ints))
						for i, v := range ints {
							pix[i] = uint8(v)
						}
						for b.Loop() {
							FilterEdge(pix, off, step, pitch, 32, fl, 40, 0, bd)
						}
					} else {
						pix := make([]uint16, len(ints))
						for i, v := range ints {
							pix[i] = uint16(v)
						}
						for b.Loop() {
							FilterEdge(pix, off, step, pitch, 32, fl, 40, 0, bd)
						}
					}
				})
			}
		}
	}
}
