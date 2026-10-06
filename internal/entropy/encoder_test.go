package entropy

import (
	"math/rand/v2"
	"testing"
)

type op struct {
	kind int // 0 symbol, 1 bool equi, 2 literal, 3 boolinv
	n    int
	val  int
	ctx  int
}

func newCDF(rnd *rand.Rand, n int) []uint16 {
	cdf := make([]uint16, n+1)
	// strictly decreasing inverted cdf with random spacing
	pts := make([]int, n-1)
	for i := range pts {
		pts[i] = 1 + rnd.IntN(32766)
	}
	for i := 0; i < len(pts); i++ {
		for j := i + 1; j < len(pts); j++ {
			if pts[j] > pts[i] {
				pts[i], pts[j] = pts[j], pts[i]
			}
		}
	}
	for i, p := range pts {
		cdf[i] = uint16(p)
	}
	return cdf
}

func runRoundTrip(t *testing.T, seed uint64, count int, disableUpdate bool) {
	rnd := rand.New(rand.NewPCG(seed, 7))
	const nctx = 24
	sizes := make([]int, nctx)
	encCDF := make([][]uint16, nctx)
	decCDF := make([][]uint16, nctx)
	for i := range sizes {
		sizes[i] = 2 + rnd.IntN(15)
		encCDF[i] = newCDF(rnd, sizes[i])
		decCDF[i] = append([]uint16(nil), encCDF[i]...)
	}
	ops := make([]op, count)
	skew := rnd.IntN(3)
	for i := range ops {
		o := op{kind: rnd.IntN(4)}
		if rnd.IntN(4) != 0 {
			o.kind = 0
		}
		switch o.kind {
		case 0:
			o.ctx = rnd.IntN(nctx)
			o.n = sizes[o.ctx]
			o.val = rnd.IntN(o.n)
			if skew > 0 && rnd.IntN(4) != 0 {
				o.val = 0
			}
		case 1:
			o.val = rnd.IntN(2)
		case 2:
			o.n = 1 + rnd.IntN(16)
			o.val = rnd.IntN(1 << uint(o.n))
		case 3:
			o.n = 1 + rnd.IntN(32767)
			o.val = rnd.IntN(2)
		}
		ops[i] = o
	}
	var e Encoder
	e.Init(disableUpdate)
	for _, o := range ops {
		switch o.kind {
		case 0:
			e.Symbol(o.val, encCDF[o.ctx], o.n)
		case 1:
			e.BoolEqui(o.val)
		case 2:
			e.Literal(o.val, o.n)
		case 3:
			e.BoolInv(o.val, uint32(o.n))
		}
	}
	buf := e.Finish(nil)
	var d Decoder
	d.Init(buf, disableUpdate)
	for i, o := range ops {
		var got int
		switch o.kind {
		case 0:
			got = d.Symbol(decCDF[o.ctx], o.n)
		case 1:
			got = d.BoolEqui()
		case 2:
			got = d.Literal(o.n)
		case 3:
			got = d.BoolInv(uint32(o.n))
		}
		if got != o.val {
			t.Fatalf("seed %d op %d kind %d: got %d want %d", seed, i, o.kind, got, o.val)
		}
	}
	for i := range encCDF {
		for j := range encCDF[i] {
			if encCDF[i][j] != decCDF[i][j] {
				t.Fatalf("seed %d cdf %d diverged", seed, i)
			}
		}
	}
}

func TestRoundTrip(t *testing.T) {
	for seed := uint64(0); seed < 300; seed++ {
		runRoundTrip(t, seed, 1+int(seed*37%5000), seed%5 == 0)
	}
}

func TestEmpty(t *testing.T) {
	var e Encoder
	e.Init(false)
	buf := e.Finish(nil)
	var d Decoder
	d.Init(buf, false)
}

func FuzzRoundTrip(f *testing.F) {
	f.Add(uint64(1), uint16(100))
	f.Fuzz(func(t *testing.T, seed uint64, n uint16) {
		runRoundTrip(t, seed, int(n%8000)+1, seed&1 == 1)
	})
}
