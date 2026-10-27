package encdsp

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestAboveMaskDequant(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for it := 0; it < 5000; it++ {
		n := 1 + rng.IntN(1024)
		c := make([]int32, n)
		for i := range c {
			switch rng.IntN(3) {
			case 0:
				c[i] = int32(rng.IntN(2001)) - 1000
			case 1:
				c[i] = int32(rng.Uint32()>>2) - 1<<29
			}
		}
		thr := int32(1 + rng.IntN(1500))
		got := make([]uint64, 16)
		for i := range got {
			got[i] = rng.Uint64()
		}
		want := make([]uint64, (n+63)>>6)
		AboveMask(c, thr, got)
		aboveMaskScalar(c, thr, want, 0)
		if !slices.Equal(got[:len(want)], want) {
			t.Fatalf("AboveMask n=%d thr=%d", n, thr)
		}
		dcQ, acQ := int32(4+rng.IntN(30000)), int32(4+rng.IntN(30000))
		sh := uint(rng.IntN(3))
		lo, hi := int32(-(1 << 19)), int32(1<<19-1)
		d1, d2 := make([]int32, n), make([]int32, n)
		Dequant(d1, c, dcQ, acQ, sh, lo, hi)
		dequantScalar(d2, c, acQ, sh, lo, hi, 0)
		dequantScalar(d2[:1], c[:1], dcQ, sh, lo, hi, 0)
		if !slices.Equal(d1, d2) {
			t.Fatalf("Dequant n=%d", n)
		}
	}
}

func BenchmarkAboveMask(b *testing.B) {
	c := make([]int32, 1024)
	for i := range c {
		c[i] = int32(i*7919%61) - 30
	}
	var mask [16]uint64
	for _, n := range []int{16, 64, 256, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				AboveMask(c[:n], 20, mask[:])
			}
		})
	}
}
