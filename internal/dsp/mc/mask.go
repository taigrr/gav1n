package mc

import (
	"sync"

	"github.com/taigrr/gav1n/internal/spec"
)

// ObmcMask returns get_obmc_mask(length).
func ObmcMask(length int) []uint8 {
	switch length {
	case 2:
		return spec.Obmc_Mask_2[:]
	case 4:
		return spec.Obmc_Mask_4[:]
	case 8:
		return spec.Obmc_Mask_8[:]
	case 16:
		return spec.Obmc_Mask_16[:]
	}
	return spec.Obmc_Mask_32[:]
}

var (
	wedgeOnce  sync.Once
	wedgeMasks [spec.BLOCK_SIZES][2][spec.WEDGE_TYPES][]uint8
)

func blockShape(bsize int) int {
	w4 := spec.Num_4x4_Blocks_Wide[bsize]
	h4 := spec.Num_4x4_Blocks_High[bsize]
	if h4 > w4 {
		return 0
	}
	if h4 < w4 {
		return 1
	}
	return 2
}

func initWedgeMasks() {
	const size = spec.MASK_MASTER_SIZE
	var master [6][size][size]uint8
	for j := range size {
		shift := size / 4
		for i := 0; i < size; i += 2 {
			master[spec.WEDGE_OBLIQUE63][i][j] = spec.Wedge_Master_Oblique_Even[clampInt(j-shift, 0, size-1)]
			shift--
			master[spec.WEDGE_OBLIQUE63][i+1][j] = spec.Wedge_Master_Oblique_Odd[clampInt(j-shift, 0, size-1)]
			master[spec.WEDGE_VERTICAL][i][j] = spec.Wedge_Master_Vertical[j]
			master[spec.WEDGE_VERTICAL][i+1][j] = spec.Wedge_Master_Vertical[j]
		}
	}
	for i := range size {
		for j := range size {
			msk := master[spec.WEDGE_OBLIQUE63][i][j]
			master[spec.WEDGE_OBLIQUE27][j][i] = msk
			master[spec.WEDGE_OBLIQUE117][i][size-1-j] = 64 - msk
			master[spec.WEDGE_OBLIQUE153][size-1-j][i] = 64 - msk
			master[spec.WEDGE_HORIZONTAL][j][i] = master[spec.WEDGE_VERTICAL][i][j]
		}
	}
	for bsize := spec.BLOCK_8X8; bsize < spec.BLOCK_SIZES; bsize++ {
		if spec.Wedge_Bits[bsize] == 0 {
			continue
		}
		w := 4 * int(spec.Num_4x4_Blocks_Wide[bsize])
		h := 4 * int(spec.Num_4x4_Blocks_High[bsize])
		shape := blockShape(bsize)
		buf := make([]uint8, 2*spec.WEDGE_TYPES*w*h)
		for wedge := range spec.WEDGE_TYPES {
			cb := spec.Wedge_Codebook[shape][wedge]
			dir := int(cb[0])
			xoff := size/2 - ((int(cb[1]) * w) >> 3)
			yoff := size/2 - ((int(cb[2]) * h) >> 3)
			sum := 0
			for i := range w {
				sum += int(master[dir][yoff][xoff+i])
			}
			for i := 1; i < h; i++ {
				sum += int(master[dir][yoff+i][xoff])
			}
			avg := (sum + (w+h-1)/2) / (w + h - 1)
			flip := 0
			if avg < 32 {
				flip = 1
			}
			pos := buf[: w*h : w*h]
			neg := buf[w*h : 2*w*h : 2*w*h]
			buf = buf[2*w*h:]
			for i := range h {
				for j := range w {
					m := master[dir][yoff+i][xoff+j]
					pos[i*w+j] = m
					neg[i*w+j] = 64 - m
				}
			}
			wedgeMasks[bsize][flip][wedge] = pos
			wedgeMasks[bsize][1-flip][wedge] = neg
		}
	}
}

// WedgeMask returns WedgeMasks[bsize][sign][index] as a Block_Width x
// Block_Height array with stride Block_Width. It returns nil for block sizes
// without wedge support. The table is built once on first use.
func WedgeMask(bsize, sign, index int) []uint8 {
	wedgeOnce.Do(initWedgeMasks)
	return wedgeMasks[bsize][sign][index]
}

// DiffWeightMask is the difference weight mask process (7.11.3.12). p0, p1
// are the two predictions (stride predStride); maskType is mask_type.
func DiffWeightMask(mask []uint8, maskStride int, p0, p1 []int32, predStride, w, h int, maskType bool, bitDepth int, rnd Rounding) {
	sh := (bitDepth - 8) + rnd.PostRound
	for i := range h {
		a := p0[i*predStride : i*predStride+w]
		b := p1[i*predStride : i*predStride+w]
		m := mask[i*maskStride : i*maskStride+w]
		for j := range m {
			diff := a[j] - b[j]
			if diff < 0 {
				diff = -diff
			}
			v := min(38+round2(diff, sh)/16, 64)
			if maskType {
				v = 64 - v
			}
			m[j] = uint8(v)
		}
	}
}

// InterIntraMask is the intra mode variant mask process (7.11.3.13) for
// interintra_mode mode.
func InterIntraMask(mask []uint8, maskStride, w, h, mode int) {
	sizeScale := spec.MAX_SB_SIZE / max(h, w)
	for i := range h {
		m := mask[i*maskStride : i*maskStride+w]
		for j := range m {
			switch mode {
			case spec.II_V_PRED:
				m[j] = spec.Ii_Weights_1d[i*sizeScale]
			case spec.II_H_PRED:
				m[j] = spec.Ii_Weights_1d[j*sizeScale]
			case spec.II_SMOOTH_PRED:
				m[j] = spec.Ii_Weights_1d[min(i, j)*sizeScale]
			default:
				m[j] = 32
			}
		}
	}
}

// DistanceWeights is the distance weights process (7.11.3.15). dist0, dist1
// are Abs(get_relative_dist(OrderHints[RefFrames[..][i]], OrderHint)) for
// refList 0 and 1. It returns FwdWeight and BckWeight.
func DistanceWeights(dist0, dist1 int) (fwd, bck int) {
	d0 := clampInt(dist1, 0, spec.MAX_FRAME_DISTANCE)
	d1 := clampInt(dist0, 0, spec.MAX_FRAME_DISTANCE)
	order := 0
	if d0 <= d1 {
		order = 1
	}
	if d0 == 0 || d1 == 0 {
		return int(spec.Quant_Dist_Lookup[3][order]), int(spec.Quant_Dist_Lookup[3][1-order])
	}
	i := 0
	for ; i < 3; i++ {
		c0 := int(spec.Quant_Dist_Weight[i][order])
		c1 := int(spec.Quant_Dist_Weight[i][1-order])
		if order == 1 {
			if d0*c0 > d1*c1 {
				break
			}
		} else if d0*c0 < d1*c1 {
			break
		}
	}
	return int(spec.Quant_Dist_Lookup[i][order]), int(spec.Quant_Dist_Lookup[i][1-order])
}
