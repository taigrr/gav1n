package decoder

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// refPaletteOrder is the literal spec ordering (7.11.4).
func refPaletteOrder(cm *[64 * 64]uint8, r, c, n int, order *[spec.PALETTE_COLORS]uint8) int {
	const st = 64
	var scores [spec.PALETTE_COLORS]int
	for k := 0; k < spec.PALETTE_COLORS; k++ {
		order[k] = uint8(k)
	}
	if c > 0 {
		scores[cm[r*st+c-1]] += 2
	}
	if r > 0 && c > 0 {
		scores[cm[(r-1)*st+c-1]]++
	}
	if r > 0 {
		scores[cm[(r-1)*st+c]] += 2
	}
	for k := 0; k < spec.PALETTE_NUM_NEIGHBORS; k++ {
		maxScore := scores[k]
		maxIdx := k
		for l := k + 1; l < n; l++ {
			if scores[l] > maxScore {
				maxScore = scores[l]
				maxIdx = l
			}
		}
		if maxIdx != k {
			maxScore = scores[maxIdx]
			mco := order[maxIdx]
			for l := maxIdx; l > k; l-- {
				scores[l] = scores[l-1]
				order[l] = order[l-1]
			}
			scores[k] = maxScore
			order[k] = mco
		}
	}
	hash := 0
	for k := 0; k < spec.PALETTE_NUM_NEIGHBORS; k++ {
		hash += scores[k] * int(spec.Palette_Color_Hash_Multipliers[k])
	}
	return int(spec.Palette_Color_Context[hash])
}

func TestPaletteOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var cm [64 * 64]uint8
	for it := 0; it < 200000; it++ {
		n := 2 + rng.IntN(7)
		r, c := rng.IntN(3), rng.IntN(3)
		if r == 0 && c == 0 {
			continue
		}
		for i := range 3 {
			for j := range 3 {
				cm[i*64+j] = uint8(rng.IntN(n))
			}
		}
		var a, b [spec.PALETTE_COLORS]uint8
		ca := refPaletteOrder(&cm, r, c, n, &a)
		cb := paletteOrder(&cm, r, c, n, &b)
		if ca != cb || string(a[:n]) != string(b[:n]) {
			t.Fatalf("n=%d r=%d c=%d: ctx %d/%d order %v/%v", n, r, c, ca, cb, a[:n], b[:n])
		}
	}
}
