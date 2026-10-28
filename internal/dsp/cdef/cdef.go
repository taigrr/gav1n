package cdef

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// VeryLarge marks an unavailable sample in the padded source (CDEF_VERY_LARGE).
const VeryLarge = 30000

// Border is the number of padding samples required on each side.
const Border = 2

func floorLog2(v int) int { return bits.Len(uint(v)) - 1 }

// Direction implements the CDEF direction process (7.15.2) for the 8x8
// luma block whose top-left sample is px[off].
func Direction[P pixel.Pixel](px []P, off, stride, bitDepth int) (dir, variance int) {
	if d, v, ok := directionSIMD(px, off, stride, bitDepth); ok {
		return d, v
	}
	var cost [8]int
	var partial [8][15]int
	sh := uint(bitDepth - 8)
	for i := range 8 {
		row := px[off+i*stride : off+i*stride+8 : off+i*stride+8]
		p0 := &partial[0]
		p1 := &partial[1]
		p3 := &partial[3]
		p4 := &partial[4]
		p5 := &partial[5]
		p7 := &partial[7]
		rs := 0
		for j := range 8 {
			x := int(row[j]>>sh) - 128
			rs += x
			p0[i+j] += x
			p1[i+j/2] += x
			p3[3+i-j/2] += x
			p4[7+i-j] += x
			p5[3-i/2+j] += x
			partial[6][j] += x
			p7[i/2+j] += x
		}
		partial[2][i] = rs
	}
	for i := range 8 {
		cost[2] += partial[2][i] * partial[2][i]
		cost[6] += partial[6][i] * partial[6][i]
	}
	cost[2] *= 105
	cost[6] *= 105
	for i := range 7 {
		d := int(spec.Div_Table[i+1])
		cost[0] += (partial[0][i]*partial[0][i] + partial[0][14-i]*partial[0][14-i]) * d
		cost[4] += (partial[4][i]*partial[4][i] + partial[4][14-i]*partial[4][14-i]) * d
	}
	cost[0] += partial[0][7] * partial[0][7] * 105
	cost[4] += partial[4][7] * partial[4][7] * 105
	for i := 1; i < 8; i += 2 {
		pi := &partial[i]
		c := 0
		for j := range 5 {
			c += pi[3+j] * pi[3+j]
		}
		c *= 105
		for j := range 3 {
			c += (pi[j]*pi[j] + pi[10-j]*pi[10-j]) * int(spec.Div_Table[2*j+2])
		}
		cost[i] = c
	}
	best := 0
	for i := range 8 {
		if cost[i] > best {
			best = cost[i]
			dir = i
		}
	}
	variance = (best - cost[(dir+4)&7]) >> 10
	return
}

// PriStrength applies the luma variance adjustment (7.15.1 steps 4-5) to a
// primary strength already shifted by coeffShift.
func PriStrength(priStr, variance int) int {
	if variance == 0 {
		return 0
	}
	varStr := 0
	if variance>>6 != 0 {
		varStr = min(floorLog2(variance>>6), 12)
	}
	return (priStr*(4+varStr) + 8) >> 4
}

// UVDir returns the chroma direction for a luma direction (Cdef_Uv_Dir).
func UVDir(subX, subY, yDir int) int { return int(spec.Cdef_Uv_Dir[subX][subY][yDir]) }

type params struct {
	priTap0, priTap1, secTap0, secTap1 int
	priStr, secStr, priAdj, secAdj     int
}

func makeParams(priStr, secStr, damping, bitDepth int) params {
	t := (priStr >> uint(bitDepth-8)) & 1
	p := params{
		priTap0: int(spec.Cdef_Pri_Taps[t][0]), priTap1: int(spec.Cdef_Pri_Taps[t][1]),
		secTap0: int(spec.Cdef_Sec_Taps[t][0]), secTap1: int(spec.Cdef_Sec_Taps[t][1]),
		priStr: priStr, secStr: secStr,
	}
	if priStr != 0 {
		p.priAdj = max(0, damping-floorLog2(priStr))
	}
	if secStr != 0 {
		p.secAdj = max(0, damping-floorLog2(secStr))
	}
	return p
}

// Filter implements the CDEF filter process (7.15.3) for one w x h block.
// priStr/secStr are the final strengths (after coeffShift and, for luma,
// PriStrength), damping and dir as in the spec. See the package doc for the
// source layout.
func Filter[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h, priStr, secStr, damping, dir, bitDepth int) {
	if priStr == 0 && secStr == 0 {
		for i := range h {
			s := src[srcOff+i*srcStride : srcOff+i*srcStride+w]
			d := dst[dstOff+i*dstStride : dstOff+i*dstStride+w]
			for j := range s {
				d[j] = P(s[j])
			}
		}
		return
	}
	pr := makeParams(priStr, secStr, damping, bitDepth)
	var offs [6]int
	for k := range 2 {
		for n, dd := range [3]int{dir, (dir + 2) & 7, (dir + 6) & 7} {
			d := spec.Cdef_Directions[dd][k]
			offs[n*2+k] = int(d[0])*srcStride + int(d[1])
		}
	}
	if useSIMD && (w == 8 || w == 4) && (h*w)%8 == 0 {
		filterSIMD(dst, dstOff, dstStride, src, srcOff, srcStride, w, h, &pr, &offs)
		return
	}
	filterScalar(dst, dstOff, dstStride, src, srcOff, srcStride, w, h, &pr, &offs)
}

func constrain(diff, threshold, adj int) int {
	if diff < 0 {
		a := -diff
		return -min(a, max(0, threshold-(a>>uint(adj))))
	}
	return min(diff, max(0, threshold-(diff>>uint(adj))))
}

func filterScalar[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
	priTaps := [2]int{pr.priTap0, pr.priTap1}
	secTaps := [2]int{pr.secTap0, pr.secTap1}
	for i := range h {
		for j := range w {
			o := srcOff + i*srcStride + j
			x := int(src[o])
			sum, mx, mn := 0, x, x
			for k := range 2 {
				for t := range 3 {
					d := offs[t*2+k]
					for _, p := range [2]int{int(src[o+d]), int(src[o-d])} {
						if p == VeryLarge {
							continue
						}
						if t == 0 {
							if pr.priStr != 0 {
								sum += priTaps[k] * constrain(p-x, pr.priStr, pr.priAdj)
							}
						} else if pr.secStr != 0 {
							sum += secTaps[k] * constrain(p-x, pr.secStr, pr.secAdj)
						}
						mx = max(mx, p)
						mn = min(mn, p)
					}
				}
			}
			neg := 0
			if sum < 0 {
				neg = 1
			}
			dst[dstOff+i*dstStride+j] = P(min(max(x+((8+sum-neg)>>4), mn), mx))
		}
	}
}
