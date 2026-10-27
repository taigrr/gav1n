package encoder

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// quantizeRef is the plain per-coefficient dead-zone quantizer.
func quantizeRef(levels, coeffs []int32, n int, scan []uint16, txSz, dcQ, acQ, rndDC, rndAC int) int {
	sh := dqShift(txSz)
	eob := 0
	inv := make([]int, n)
	for i, p := range scan[:n] {
		inv[p] = i
	}
	for pos := 0; pos < n; pos++ {
		q, rnd := acQ, rndAC
		if pos == 0 {
			q, rnd = dcQ, rndDC
		}
		c := int64(coeffs[pos])
		a := c
		if a < 0 {
			a = -a
		}
		l := ((a << sh) + int64(q*rnd>>7)) / int64(q)
		l = min(l, 0xFFFFFF/int64(q))
		if c < 0 {
			l = -l
		}
		levels[pos] = int32(l)
		if l != 0 {
			eob = max(eob, inv[pos]+1)
		}
	}
	return eob
}

func randCoefs(rng *rand.Rand, c []int32, scale int) {
	for i := range c {
		v := int32(0)
		switch rng.IntN(4) {
		case 0:
			v = int32(rng.IntN(scale*8+1)) - int32(scale*4)
		case 1:
			v = int32(rng.IntN(scale+1)) - int32(scale/2)
		}
		if rng.IntN(200) == 0 {
			v = int32(rng.IntN(1<<20)) - 1<<19
		}
		c[i] = v
	}
}

func TestQuantizeEquivalence(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for it := 0; it < 20000; it++ {
		txSz := rng.IntN(spec.TX_SIZES_ALL)
		txType := []int{spec.DCT_DCT, spec.ADST_DCT, spec.V_DCT, spec.H_DCT, spec.IDTX}[rng.IntN(5)]
		n := min(int(spec.Tx_Width[txSz]), 32) * min(int(spec.Tx_Height[txSz]), 32)
		scan := scanFor(txSz, txType)
		if len(scan) < n {
			continue
		}
		dcQ, acQ := 4+rng.IntN(5000), 4+rng.IntN(5000)
		rndDC, rndAC := 64, []int{48, 64}[rng.IntN(2)]
		c := make([]int32, n)
		randCoefs(rng, c, acQ)
		a, b := make([]int32, n), make([]int32, n)
		for i := range a {
			a[i] = int32(rng.IntN(9)) - 4
		}
		copy(b, a)
		e1 := quantize(a, c, n, scan, txSz, dcQ, acQ, rndDC, rndAC)
		e2 := quantizeRef(b, c, n, scan, txSz, dcQ, acQ, rndDC, rndAC)
		if e1 != e2 || !slices.Equal(a, b) {
			t.Fatalf("it %d txSz %d: eob %d vs %d", it, txSz, e1, e2)
		}
	}
}

func BenchmarkQuantize(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 4))
	const txSz = spec.TX_16X16
	n := 256
	scan := scanFor(txSz, spec.DCT_DCT)
	cs := make([][]int32, 64)
	for i := range cs {
		cs[i] = make([]int32, n)
		randCoefs(rng, cs[i], 300)
	}
	lv := make([]int32, n)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		quantize(lv, cs[i&63], n, scan, txSz, 300, 300, 64, 48)
	}
}

func dequantizeRef(dq, levels []int32, n int, scan []uint16, eob, txSz, dcQ, acQ, bitDepth int) {
	clear(dq[:n])
	dqDenom := int64(1) << dqShift(txSz)
	maxV := (1 << uint(7+bitDepth)) - 1
	minV := -(1 << uint(7+bitDepth))
	for ci := 0; ci < eob; ci++ {
		pos := int(scan[ci])
		lv := int64(levels[pos])
		if lv == 0 {
			continue
		}
		neg := lv < 0
		if neg {
			lv = -lv
		}
		lv &= 0xFFFFF
		q := int64(acQ)
		if pos == 0 {
			q = int64(dcQ)
		}
		d := (lv * q) & 0xFFFFFF / dqDenom
		if neg {
			d = -d
		}
		dq[pos] = int32(min(max(int(d), minV), maxV))
	}
}

func TestDequantizeEquivalence(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 12))
	for it := 0; it < 20000; it++ {
		txSz := rng.IntN(spec.TX_SIZES_ALL)
		n := min(int(spec.Tx_Width[txSz]), 32) * min(int(spec.Tx_Height[txSz]), 32)
		scan := scanFor(txSz, spec.DCT_DCT)
		dcQ, acQ := 4+rng.IntN(30000), 4+rng.IntN(30000)
		bd := []int{8, 10, 12}[rng.IntN(3)]
		c := make([]int32, n)
		randCoefs(rng, c, acQ)
		lv := make([]int32, n)
		eob := quantize(lv, c, n, scan, txSz, dcQ, acQ, 64, 48)
		if rng.IntN(10) == 0 {
			for i := range lv {
				lv[i] = 0
			}
			for ci := 0; ci < eob; ci++ {
				lv[scan[ci]] = int32(rng.IntN(1<<22)) - 1<<21
			}
		}
		a, b := make([]int32, n), make([]int32, n)
		for i := range a {
			a[i], b[i] = 7, 9
		}
		dequantize(a, lv, n, scan, eob, txSz, dcQ, acQ, bd)
		dequantizeRef(b, lv, n, scan, eob, txSz, dcQ, acQ, bd)
		if !slices.Equal(a, b) {
			t.Fatalf("it %d txSz %d eob %d", it, txSz, eob)
		}
	}
}

func BenchmarkDequantize(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 4))
	const txSz = spec.TX_16X16
	n := 256
	scan := scanFor(txSz, spec.DCT_DCT)
	type cs struct {
		lv  []int32
		eob int
	}
	var all []cs
	for i := 0; i < 64; i++ {
		c := make([]int32, n)
		randCoefs(rng, c, 300)
		lv := make([]int32, n)
		e := quantize(lv, c, n, scan, txSz, 300, 300, 64, 48)
		all = append(all, cs{lv, e})
	}
	dq := make([]int32, n)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := all[i&63]
		dequantize(dq, c.lv, n, scan, c.eob, txSz, 300, 300, 8)
	}
}
func BenchmarkDequantizeRef(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 4))
	const txSz = spec.TX_16X16
	n := 256
	scan := scanFor(txSz, spec.DCT_DCT)
	type cs struct {
		lv  []int32
		eob int
	}
	var all []cs
	for i := 0; i < 64; i++ {
		c := make([]int32, n)
		randCoefs(rng, c, 300)
		lv := make([]int32, n)
		e := quantize(lv, c, n, scan, txSz, 300, 300, 64, 48)
		all = append(all, cs{lv, e})
	}
	dq := make([]int32, n)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := all[i&63]
		dequantizeRef(dq, c.lv, n, scan, c.eob, txSz, 300, 300, 8)
	}
}
