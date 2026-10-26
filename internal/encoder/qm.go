package encoder

import "github.com/taigrr/gav1n/internal/spec"

// qmFor returns the quantizer matrix weights for a transform block, or nil
// when quantizer matrices do not apply (spec 7.12.3).
func (fe *frameEnc[P]) qmFor(plane, txSz, txType int) []uint8 {
	a := fe.fp.aq
	if a == nil || !a.qm || fe.lossless || txType >= spec.IDTX {
		return nil
	}
	lvl := a.qmY
	switch plane {
	case 1:
		lvl = a.qmU
	case 2:
		lvl = a.qmV
	}
	if lvl >= 15 {
		return nil
	}
	return spec.Quantizer_Matrix[lvl][b2i(plane > 0)][spec.Qm_Offset[txSz]:]
}

func qmStep(q int, w uint8) int { return max((q*int(w)+16)>>5, 1) }

// quantizeQM is quantize with per-position quantizer matrix weights.
func quantizeQM(levels, coeffs []int32, n int, scan []uint16, txSz, dcQ, acQ, rndDC, rndAC int, qm []uint8) int {
	sh := dqShift(txSz)
	inv := inverseScan(scan)[:n]
	eob := 0
	for pos := 0; pos < n; pos++ {
		q, rnd := acQ, rndAC
		if pos == 0 {
			q, rnd = dcQ, rndDC
		}
		q = qmStep(q, qm[pos])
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
			eob = max(eob, int(inv[pos])+1)
		}
	}
	return eob
}

// dequantizeQM mirrors the decoder's dequantization with quantizer matrices.
func dequantizeQM(dq, levels []int32, n int, scan []uint16, eob, txSz, dcQ, acQ, bitDepth int, qm []uint8) {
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
		q := acQ
		if pos == 0 {
			q = dcQ
		}
		q = (q*int(qm[pos]) + 16) >> 5
		d := (lv * int64(q)) & 0xFFFFFF / dqDenom
		if neg {
			d = -d
		}
		dq[pos] = int32(min(max(int(d), minV), maxV))
	}
}
