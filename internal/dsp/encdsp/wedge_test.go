package encdsp

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func randWedge(rnd *rand.Rand, n int) (r1, d, m []int32) {
	r1, d, m = make([]int32, n), make([]int32, n), make([]int32, n)
	lim := int32(1 << 17)
	for i := range n {
		r1[i] = rnd.Int32N(2*lim-1) - lim + 1
		d[i] = rnd.Int32N(2*lim-1) - lim + 1
		m[i] = rnd.Int32N(65)
	}
	return
}

func TestWedgeSSE(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4))
	for _, n := range []int{0, 1, 3, 4, 7, 16, 61, 256, 1024} {
		for it := 0; it < 20; it++ {
			r1, d, m := randWedge(rnd, n)
			g0, g1 := WedgeSSE(r1, d, m, n)
			e0, e1 := wedgeSSEScalar(r1, d, m, n)
			if g0 != e0 || g1 != e1 {
				t.Fatalf("n=%d: (%d,%d) != (%d,%d)", n, g0, g1, e0, e1)
			}
		}
	}
}

func BenchmarkWedgeSSE(b *testing.B) {
	rnd := rand.New(rand.NewPCG(5, 6))
	for _, n := range []int{64, 256, 1024} {
		r1, d, m := randWedge(rnd, n)
		var sink int64
		b.Run(fmt.Sprintf("%d/fast", n), func(b *testing.B) {
			for b.Loop() {
				e0, e1 := WedgeSSE(r1, d, m, n)
				sink += e0 + e1
			}
		})
		b.Run(fmt.Sprintf("%d/scalar", n), func(b *testing.B) {
			for b.Loop() {
				e0, e1 := wedgeSSEScalar(r1, d, m, n)
				sink += e0 + e1
			}
		})
		_ = sink
	}
}
