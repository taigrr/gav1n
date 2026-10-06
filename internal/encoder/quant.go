package encoder

import "github.com/taigrr/gav1n/internal/spec"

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
