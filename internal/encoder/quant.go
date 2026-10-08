package encoder

import (
	"math/bits"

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
	clear(levels[:n])
	// Division by the quantizer is replaced by an exact multiply-shift
	// (dividends are < 2^31); the per-position quantizer choice is hoisted
	// by handling DC separately.
	acDiv := newDivider(acQ)
	acRnd := int64(acQ * rndAC >> 7)
	acMax := int64(0xFFFFFF / acQ)
	eob := 0
	for ci, p16 := range scan[:n] {
		pos := int(p16)
		c := int64(coeffs[pos])
		if c == 0 {
			continue
		}
		a := c
		if a < 0 {
			a = -a
		}
		var lv int64
		if pos == 0 {
			lv = ((a << sh) + int64(dcQ*rndDC>>7)) / int64(dcQ)
			lv = min(lv, 0xFFFFFF/int64(dcQ))
		} else {
			lv = acDiv.div((a << sh) + acRnd)
			lv = min(lv, acMax)
		}
		if lv == 0 {
			continue
		}
		if c < 0 {
			lv = -lv
		}
		levels[pos] = int32(lv)
		eob = ci + 1
	}
	return eob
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
