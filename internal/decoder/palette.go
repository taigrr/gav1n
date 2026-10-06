package decoder

import (
	"slices"

	"github.com/taigrr/gav1n/internal/spec"
)

// palette state stored on the tile
type paletteState struct {
	colorMapY  [64 * 64]uint8
	colorMapUV [64 * 64]uint8
	cache      [16]uint16
}

func ceilLog2(x int) int {
	if x < 2 {
		return 0
	}
	i := 1
	p := 2
	for p < x {
		i++
		p <<= 1
	}
	return i
}

func (t *tileState) getPaletteCache(plane int) int {
	b := &t.b
	aboveN, leftN := 0, 0
	if (b.miRow*spec.MI_SIZE)%64 != 0 {
		aboveN = int(t.fmi.At(b.miRow-1, b.miCol).PaletteSize[plane])
	}
	if b.availL {
		leftN = int(t.fmi.At(b.miRow, b.miCol-1).PaletteSize[plane])
	}
	var above, left [8]uint16
	if aboveN > 0 {
		above = t.abovePalette[plane][b.miCol]
	}
	if leftN > 0 {
		left = t.leftPalette[plane][b.miRow]
	}
	ai, li, n := 0, 0, 0
	cache := &t.pal.cache
	for ai < aboveN && li < leftN {
		aboveC := above[ai]
		leftC := left[li]
		if leftC < aboveC {
			if n == 0 || leftC != cache[n-1] {
				cache[n] = leftC
				n++
			}
			li++
		} else {
			if n == 0 || aboveC != cache[n-1] {
				cache[n] = aboveC
				n++
			}
			ai++
			if leftC == aboveC {
				li++
			}
		}
	}
	for ; ai < aboveN; ai++ {
		v := above[ai]
		if n == 0 || v != cache[n-1] {
			cache[n] = v
			n++
		}
	}
	for ; li < leftN; li++ {
		v := left[li]
		if n == 0 || v != cache[n-1] {
			cache[n] = v
			n++
		}
	}
	return n
}

func (t *tileState) readPaletteColors(colors *[8]uint16, size, plane int) {
	bd := t.seq.BitDepth
	cacheN := t.getPaletteCache(plane)
	idx := 0
	for i := 0; i < cacheN && idx < size; i++ {
		if t.lit(1) != 0 {
			colors[idx] = t.pal.cache[i]
			idx++
		}
	}
	if idx < size {
		colors[idx] = uint16(t.lit(bd))
		idx++
	}
	paletteBits := 0
	if idx < size {
		minBits := bd - 3
		paletteBits = minBits + t.lit(2)
	}
	maxv := (1 << uint(bd)) - 1
	for idx < size {
		delta := t.lit(paletteBits)
		if plane == 0 {
			delta++
		}
		colors[idx] = uint16(clip3(0, maxv, int(colors[idx-1])+delta))
		rng := (1 << uint(bd)) - int(colors[idx])
		if plane == 0 {
			rng--
		}
		paletteBits = min(paletteBits, ceilLog2(rng))
		idx++
	}
	slices.Sort(colors[:size])
}

func (t *tileState) paletteModeInfo() {
	b := &t.b
	bd := t.seq.BitDepth
	bsizeCtx := int(spec.Mi_Width_Log2[b.miSize]) + int(spec.Mi_Height_Log2[b.miSize]) - 2
	if b.yMode == spec.DC_PRED {
		ctx := 0
		if b.availU && t.fmi.At(b.miRow-1, b.miCol).PaletteSize[0] > 0 {
			ctx++
		}
		if b.availL && t.fmi.At(b.miRow, b.miCol-1).PaletteSize[0] > 0 {
			ctx++
		}
		if t.sym(t.cdf.PaletteYMode[bsizeCtx][ctx][:]) != 0 {
			b.paletteSizeY = t.sym(t.cdf.PaletteYSize[bsizeCtx][:]) + 2
			t.readPaletteColors(&b.paletteColorsY, b.paletteSizeY, 0)
		}
	}
	if b.hasChroma && b.uvMode == spec.DC_PRED {
		ctx := b2i(b.paletteSizeY > 0)
		if t.sym(t.cdf.PaletteUVMode[ctx][:]) != 0 {
			b.paletteSizeUV = t.sym(t.cdf.PaletteUVSize[bsizeCtx][:]) + 2
			t.readPaletteColors(&b.paletteColorsU, b.paletteSizeUV, 1)
			if t.lit(1) != 0 {
				minBits := bd - 4
				maxVal := 1 << uint(bd)
				paletteBits := minBits + t.lit(2)
				b.paletteColorsV[0] = uint16(t.lit(bd))
				for idx := 1; idx < b.paletteSizeUV; idx++ {
					delta := t.lit(paletteBits)
					if delta != 0 && t.lit(1) != 0 {
						delta = -delta
					}
					val := int(b.paletteColorsV[idx-1]) + delta
					if val < 0 {
						val += maxVal
					}
					if val >= maxVal {
						val -= maxVal
					}
					b.paletteColorsV[idx] = uint16(clip3(0, maxVal-1, val))
				}
			} else {
				for idx := 0; idx < b.paletteSizeUV; idx++ {
					b.paletteColorsV[idx] = uint16(t.lit(bd))
				}
			}
		}
	}
}

func (t *tileState) paletteColorCdf(plane, n, ctx int) []uint16 {
	c := t.cdf
	if plane == 0 {
		switch n {
		case 2:
			return c.PaletteSize2YColor[ctx][:]
		case 3:
			return c.PaletteSize3YColor[ctx][:]
		case 4:
			return c.PaletteSize4YColor[ctx][:]
		case 5:
			return c.PaletteSize5YColor[ctx][:]
		case 6:
			return c.PaletteSize6YColor[ctx][:]
		case 7:
			return c.PaletteSize7YColor[ctx][:]
		}
		return c.PaletteSize8YColor[ctx][:]
	}
	switch n {
	case 2:
		return c.PaletteSize2UVColor[ctx][:]
	case 3:
		return c.PaletteSize3UVColor[ctx][:]
	case 4:
		return c.PaletteSize4UVColor[ctx][:]
	case 5:
		return c.PaletteSize5UVColor[ctx][:]
	case 6:
		return c.PaletteSize6UVColor[ctx][:]
	case 7:
		return c.PaletteSize7UVColor[ctx][:]
	}
	return c.PaletteSize8UVColor[ctx][:]
}

func (t *tileState) readColorMap(cm *[64 * 64]uint8, plane, n, blockW, blockH, onW, onH int) {
	const st = 64
	cm[0] = uint8(t.ns(n))
	var scores [spec.PALETTE_COLORS]int
	var order [spec.PALETTE_COLORS]uint8
	for i := 1; i < onH+onW-1; i++ {
		for j := min(i, onW-1); j >= max(0, i-onH+1); j-- {
			r, c := i-j, j
			for k := 0; k < spec.PALETTE_COLORS; k++ {
				scores[k] = 0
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
			ctx := int(spec.Palette_Color_Context[hash])
			idx := t.sym(t.paletteColorCdf(plane, n, ctx))
			cm[r*st+c] = order[idx]
		}
	}
	for i := 0; i < onH; i++ {
		for j := onW; j < blockW; j++ {
			cm[i*st+j] = cm[i*st+onW-1]
		}
	}
	for i := onH; i < blockH; i++ {
		copy(cm[i*st:i*st+blockW], cm[(onH-1)*st:(onH-1)*st+blockW])
	}
}

func (t *tileState) paletteTokens() {
	b := &t.b
	fh := t.fh
	bh := blockHeight(b.miSize)
	bw := blockWidth(b.miSize)
	onH := min(bh, (fh.MiRows-b.miRow)*spec.MI_SIZE)
	onW := min(bw, (fh.MiCols-b.miCol)*spec.MI_SIZE)
	if b.paletteSizeY != 0 {
		t.readColorMap(&t.pal.colorMapY, 0, b.paletteSizeY, bw, bh, onW, onH)
	}
	if b.paletteSizeUV != 0 {
		subX, subY := t.seq.SubsamplingX, t.seq.SubsamplingY
		bh >>= uint(subY)
		bw >>= uint(subX)
		onH >>= uint(subY)
		onW >>= uint(subX)
		if bw < 4 {
			bw += 2
			onW += 2
		}
		if bh < 4 {
			bh += 2
			onH += 2
		}
		t.readColorMap(&t.pal.colorMapUV, 1, b.paletteSizeUV, bw, bh, onW, onH)
	}
}
