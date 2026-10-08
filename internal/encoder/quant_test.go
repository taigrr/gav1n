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
