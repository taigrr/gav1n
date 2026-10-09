package encoder

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func TestDividerExact(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	seen := map[int]bool{}
	for b := 0; b < 3; b++ {
		for i := 0; i < 256; i++ {
			for _, q := range []int{int(spec.Dc_Qlookup[b][i]), int(spec.Ac_Qlookup[b][i])} {
				if seen[q] {
					continue
				}
				seen[q] = true
				dv := newDivider(q)
				for j := 0; j < 20000; j++ {
					x := r.Int64N(1 << 31)
					if j < 64 {
						x = int64(j)*int64(q) - 1
						if x < 0 {
							x = 0
						}
					}
					if got, want := dv.div(x), x/int64(q); got != want {
						t.Fatalf("q=%d x=%d: %d want %d", q, x, got, want)
					}
				}
				for _, x := range []int64{1<<31 - 1, 1<<31 - int64(q), int64(q) * ((1<<31 - 1) / int64(q))} {
					if got, want := dv.div(x), x/int64(q); got != want {
						t.Fatalf("q=%d x=%d: %d want %d", q, x, got, want)
					}
				}
			}
		}
	}
}

func TestQuantizeDeadZone(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	ref := func(levels, coeffs []int32, n int, scan []uint16, txSz, dcQ, acQ, rndDC, rndAC int) int {
		sh := dqShift(txSz)
		clear(levels[:n])
		eob := 0
		for ci, p16 := range scan[:n] {
			pos := int(p16)
			c := int64(coeffs[pos])
			if c == 0 {
				continue
			}
			q, rnd := acQ, rndAC
			if pos == 0 {
				q, rnd = dcQ, rndDC
			}
			a := c
			if a < 0 {
				a = -a
			}
			lv := ((a << sh) + int64(q*rnd>>7)) / int64(q)
			if lv == 0 {
				continue
			}
			lv = min(lv, 0xFFFFFF/int64(q))
			if c < 0 {
				lv = -lv
			}
			levels[pos] = int32(lv)
			eob = ci + 1
		}
		return eob
	}
	for iter := 0; iter < 3000; iter++ {
		txSz := r.IntN(spec.TX_SIZES_ALL)
		adj := int(spec.Adjusted_Tx_Size[txSz])
		n := int(spec.Tx_Width[adj]) * int(spec.Tx_Height[adj])
		scan := scanFor(txSz, spec.DCT_DCT)
		coeffs := make([]int32, n)
		scale := int32(1 << r.IntN(14))
		for i := range coeffs {
			if r.IntN(3) == 0 {
				coeffs[i] = r.Int32N(2*scale+1) - scale
			}
		}
		b := r.IntN(3)
		qi := r.IntN(256)
		dcQ, acQ := int(spec.Dc_Qlookup[b][qi]), int(spec.Ac_Qlookup[b][qi])
		rndDC, rndAC := r.IntN(128), r.IntN(128)
		got := make([]int32, n)
		want := make([]int32, n)
		e1 := quantize(got, coeffs, n, scan, txSz, dcQ, acQ, rndDC, rndAC)
		e2 := ref(want, coeffs, n, scan, txSz, dcQ, acQ, rndDC, rndAC)
		if e1 != e2 {
			t.Fatalf("iter %d: eob %d want %d", iter, e1, e2)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("iter %d pos %d: %d want %d", iter, i, got[i], want[i])
			}
		}
	}
}
