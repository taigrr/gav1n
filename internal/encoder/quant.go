package encoder

import (
	"math/bits"
	"sync"

	"github.com/taigrr/gav1n/internal/spec"
)

func dqShift(txSz int) uint {
	switch txSz {
	case spec.TX_32X32, spec.TX_16X32, spec.TX_32X16, spec.TX_16X64, spec.TX_64X16:
		return 1
	case spec.TX_64X64, spec.TX_32X64, spec.TX_64X32:
		return 2
	}
	return 0
}

// quantize converts transform coefficients into signed levels (pos layout)
// using dead-zone rounding; it returns eob. rndDC/rndAC are the rounding
// offsets in 1/128 of the quantizer step.
func quantize(levels, coeffs []int32, n int, scan []uint16, txSz, dcQ, acQ, rndDC, rndAC int) int {
	sh := dqShift(txSz)
	// Coefficients are visited in raster order (sequential memory, no scan
	// gather); eob is the highest scan index of a nonzero level, found via
	// the inverse scan. Division by the quantizer is an exact multiply-shift
	// (dividends are < 2^31) and DC is peeled out of the loop.
	inv := inverseScan(scan)[:n]
	lv := levels[:n]
	cf := coeffs[:n]
	eob := 0
	if c := int64(cf[0]); c != 0 {
		a := c
		if a < 0 {
			a = -a
		}
		l := ((a << sh) + int64(dcQ*rndDC>>7)) / int64(dcQ)
		l = min(l, 0xFFFFFF/int64(dcQ))
		if c < 0 {
			l = -l
		}
		lv[0] = int32(l)
		if l != 0 {
			eob = int(inv[0]) + 1
		}
	} else {
		lv[0] = 0
	}
	acDiv := newDivider(acQ)
	acRnd := int64(acQ * rndAC >> 7)
	acMax := int64(0xFFFFFF / acQ)
	// Dead zone: |c| < thr quantizes to 0 without a multiply. lv >= 1 iff
	// (|c|<<sh) + rnd >= q, i.e. |c| >= ceil((q-rnd) / 2^sh).
	thr := (int64(acQ) - acRnd + (1 << sh) - 1) >> sh
	thr = max(thr, 1)
	clear(lv[1:])
	for pos := 1; pos < n; pos++ {
		c := int64(cf[pos])
		a := c
		if a < 0 {
			a = -a
		}
		if a < thr {
			continue
		}
		l := min(acDiv.div((a<<sh)+acRnd), acMax)
		if c < 0 {
			l = -l
		}
		lv[pos] = int32(l)
		eob = max(eob, int(inv[pos])+1)
	}
	return eob
}

var (
	invScanMu sync.Mutex
	invScans  = map[*uint16][]uint16{}
)

// inverseScan returns inv with inv[scan[i]] == i (cached per scan table).
func inverseScan(scan []uint16) []uint16 {
	invScanMu.Lock()
	inv, ok := invScans[&scan[0]]
	if !ok {
		inv = make([]uint16, len(scan))
		for i, p := range scan {
			inv[p] = uint16(i)
		}
		invScans[&scan[0]] = inv
	}
	invScanMu.Unlock()
	return inv
}

// divider computes floor(x/d) for 0 <= x < 2^31 as (x*m)>>k.
type divider struct {
	m uint64
	k uint
}

func newDivider(d int) divider {
	l := uint(bits.Len(uint(d - 1))) // ceil(log2 d)
	k := 31 + l
	return divider{m: (uint64(1)<<k)/uint64(d) + 1, k: k}
}

func (v divider) div(x int64) int64 { return int64((uint64(x) * v.m) >> v.k) }

// dequantize mirrors the decoder's dequantization (spec 7.12.3 step 1) into
// dq (pos layout, length n); levels are signed.
func dequantize(dq, levels []int32, n int, scan []uint16, eob, txSz, dcQ, acQ, bitDepth int) {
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
