package cdef

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// ---- literal transcription of spec 7.15.1 (strength), 7.15.2, 7.15.3 ----

func refFloorLog2(x int) int {
	s := 0
	for x > 1 {
		x >>= 1
		s++
	}
	return s
}

func refDirection(px []int, off, stride, BitDepth int) (yDir, variance int) {
	var cost [8]int
	var partial [8][15]int
	bestCost := 0
	yDir = 0
	for i := range 8 {
		for j := range 8 {
			x := (px[off+i*stride+j] >> (BitDepth - 8)) - 128
			partial[0][i+j] += x
			partial[1][i+j/2] += x
			partial[2][i] += x
			partial[3][3+i-j/2] += x
			partial[4][7+i-j] += x
			partial[5][3-i/2+j] += x
			partial[6][j] += x
			partial[7][i/2+j] += x
		}
	}
	Div_Table := spec.Div_Table
	for i := range 8 {
		cost[2] += partial[2][i] * partial[2][i]
		cost[6] += partial[6][i] * partial[6][i]
	}
	cost[2] *= int(Div_Table[8])
	cost[6] *= int(Div_Table[8])
	for i := range 7 {
		cost[0] += (partial[0][i]*partial[0][i] +
			partial[0][14-i]*partial[0][14-i]) *
			int(Div_Table[i+1])
		cost[4] += (partial[4][i]*partial[4][i] +
			partial[4][14-i]*partial[4][14-i]) *
			int(Div_Table[i+1])
	}
	cost[0] += partial[0][7] * partial[0][7] * int(Div_Table[8])
	cost[4] += partial[4][7] * partial[4][7] * int(Div_Table[8])
	for i := 1; i < 8; i += 2 {
		for j := 0; j < 4+1; j++ {
			cost[i] += partial[i][3+j] * partial[i][3+j]
		}
		cost[i] *= int(Div_Table[8])
		for j := 0; j < 4-1; j++ {
			cost[i] += (partial[i][j]*partial[i][j] +
				partial[i][10-j]*partial[i][10-j]) *
				int(Div_Table[2*j+2])
		}
	}
	for i := range 8 {
		if cost[i] > bestCost {
			bestCost = cost[i]
			yDir = i
		}
	}
	variance = (bestCost - cost[(yDir+4)&7]) >> 10
	return
}

func refPriStr(priStr, v int) int {
	varStr := 0
	if (v >> 6) != 0 {
		varStr = min(refFloorLog2(v>>6), 12)
	}
	if v != 0 {
		return (priStr*(4+varStr) + 8) >> 4
	}
	return 0
}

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

func refConstrain(diff, threshold, damping int) int {
	if threshold == 0 {
		return 0
	}
	dampingAdj := max(0, damping-refFloorLog2(threshold))
	sign := 1
	if diff < 0 {
		sign = -1
	}
	return sign * refClip3(0, refAbs(diff), threshold-(refAbs(diff)>>dampingAdj))
}

// refFilter models CurrFrame as the padded source; CdefAvailable is
// "sample != VeryLarge" (the decoder's is_inside_filter_region result).
func refFilter(out []int, src []int, srcOff, stride, w, h, priStr, secStr, damping, dir, BitDepth int) {
	coeffShift := BitDepth - 8
	CdefAvailable := false
	cdefGetAt := func(i, j, dir, k, sign int) int {
		y := i + sign*int(spec.Cdef_Directions[dir][k][0])
		x := j + sign*int(spec.Cdef_Directions[dir][k][1])
		v := src[srcOff+y*stride+x]
		if v != VeryLarge {
			CdefAvailable = true
			return v
		}
		CdefAvailable = false
		return 0
	}
	for i := range h {
		for j := range w {
			sum := 0
			x := src[srcOff+i*stride+j]
			mx := x
			mn := x
			for k := range 2 {
				for sign := -1; sign <= 1; sign += 2 {
					p := cdefGetAt(i, j, dir, k, sign)
					if CdefAvailable {
						sum += int(spec.Cdef_Pri_Taps[(priStr>>coeffShift)&1][k]) * refConstrain(p-x, priStr, damping)
						mx = max(p, mx)
						mn = min(p, mn)
					}
					for dirOff := -2; dirOff <= 2; dirOff += 4 {
						s := cdefGetAt(i, j, (dir+dirOff)&7, k, sign)
						if CdefAvailable {
							sum += int(spec.Cdef_Sec_Taps[(priStr>>coeffShift)&1][k]) * refConstrain(s-x, secStr, damping)
							mx = max(s, mx)
							mn = min(s, mn)
						}
					}
				}
			}
			neg := 0
			if sum < 0 {
				neg = 1
			}
			out[i*w+j] = refClip3(mn, mx, x+((8+sum-neg)>>4))
		}
	}
}

// ---- tests ----

func genBlock(r *rand.Rand, buf []int, bd int) {
	mx := (1 << bd) - 1
	switch r.IntN(3) {
	case 0:
		for i := range buf {
			buf[i] = r.IntN(mx + 1)
		}
	case 1:
		base := r.IntN(mx + 1)
		amp := (1 + r.IntN(32)) << (bd - 8)
		for i := range buf {
			buf[i] = refClip3(0, mx, base+r.IntN(2*amp+1)-amp)
		}
	default:
		// Directional pattern.
		a, b := r.IntN(5)-2, r.IntN(5)-2
		for i := range buf {
			y, x := i/16, i%16
			v := ((a*x + b*y) * (8 + r.IntN(4))) << (bd - 8)
			buf[i] = refClip3(0, mx, v+r.IntN(4<<(bd-8))+(mx/2))
		}
	}
}

func TestDirection(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, bd := range []int{8, 10, 12} {
		for range 20000 {
			ints := make([]int, 16*16)
			genBlock(r, ints, bd)
			u16 := make([]uint16, len(ints))
			u8 := make([]uint8, len(ints))
			for i, v := range ints {
				u16[i] = uint16(v)
				u8[i] = uint8(v)
			}
			wd, wv := refDirection(ints, 16*2+3, 16, bd)
			d, v := Direction(u16, 16*2+3, 16, bd)
			if d != wd || v != wv {
				t.Fatalf("bd %d: got %d,%d want %d,%d", bd, d, v, wd, wv)
			}
			if bd == 8 {
				if d, v = Direction(u8, 16*2+3, 16, bd); d != wd || v != wv {
					t.Fatal("u8 mismatch")
				}
			}
			for ps := range 16 {
				if PriStrength(ps<<(bd-8), v) != refPriStr(ps<<(bd-8), v) {
					t.Fatal("PriStrength")
				}
			}
		}
	}
}

func testFilter[P uint8 | uint16](t *testing.T, bd int) {
	r := rand.New(rand.NewPCG(uint64(bd), 3))
	const S = 16
	sizes := [][2]int{{8, 8}, {4, 4}, {4, 8}, {8, 4}}
	for iter := range 40000 {
		sz := sizes[r.IntN(4)]
		w, h := sz[0], sz[1]
		ints := make([]int, S*S)
		genBlock(r, ints, bd)
		srcOff := 3*S + 3
		// Mark unavailable borders.
		top, bot, left, right := r.IntN(3) == 0, r.IntN(3) == 0, r.IntN(3) == 0, r.IntN(3) == 0
		for y := -2; y < h+2; y++ {
			for x := -2; x < w+2; x++ {
				if (top && y < 0) || (bot && y >= h) || (left && x < 0) || (right && x >= w) {
					ints[srcOff+y*S+x] = VeryLarge
				}
			}
		}
		src := make([]uint16, len(ints))
		for i, v := range ints {
			src[i] = uint16(v)
		}
		cs := bd - 8
		chroma := r.IntN(2) == 1
		dampBase := 3 + r.IntN(4)
		damping := dampBase + cs
		if chroma {
			damping--
		}
		priStr := r.IntN(16) << cs
		secStr := []int{0, 1, 2, 4}[r.IntN(4)] << cs
		dir := r.IntN(8)
		if priStr == 0 {
			dir = 0
		}
		if !chroma && r.IntN(2) == 0 {
			priStr = refPriStr(priStr, r.IntN(1<<16))
		}
		want := make([]int, w*h)
		refFilter(want, ints, srcOff, S, w, h, priStr, secStr, damping, dir, bd)
		dst := make([]P, 12*12)
		Filter(dst, 12+1, 12, src, srcOff, S, w, h, priStr, secStr, damping, dir, bd)
		for i := range h {
			for j := range w {
				if int(dst[13+i*12+j]) != want[i*w+j] {
					t.Fatalf("iter %d bd %d %dx%d pri %d sec %d damp %d dir %d: (%d,%d) got %d want %d",
						iter, bd, w, h, priStr, secStr, damping, dir, i, j, dst[13+i*12+j], want[i*w+j])
				}
			}
		}
	}
}

func TestFilter(t *testing.T) {
	testFilter[uint8](t, 8)
	testFilter[uint16](t, 8)
	testFilter[uint16](t, 10)
	testFilter[uint16](t, 12)
}

func BenchmarkDirection(b *testing.B) {
	px := make([]uint16, 16*16)
	for i := range px {
		px[i] = uint16(i * 7 % 255)
	}
	for b.Loop() {
		Direction(px, 0, 16, 8)
	}
}

func BenchmarkFilter(b *testing.B) {
	for _, sz := range [][2]int{{8, 8}, {4, 4}} {
		b.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(b *testing.B) {
			src := make([]uint16, 16*16)
			for i := range src {
				src[i] = uint16(100 + i*7%13)
			}
			dst := make([]uint8, 16*16)
			for b.Loop() {
				Filter(dst, 0, 16, src, 3*16+3, 16, sz[0], sz[1], 6, 2, 5, 3, 8)
			}
		})
	}
}
