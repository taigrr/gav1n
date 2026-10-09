package encoder

import (
	"slices"

	"github.com/taigrr/gav1n/internal/spec"
)

// paletteData is the palette decision of one block: colors per plane and
// the color index maps (block-relative, row stride = block width in that
// plane).
type paletteData struct {
	sizeY, sizeUV     int
	colors            [3][8]uint16
	mapY, mapUV       []uint8
	strideY, strideUV int
}

// clone returns a heap copy owning its maps.
func (p *paletteData) clone() *paletteData {
	q := *p
	q.mapY = slices.Clone(p.mapY)
	q.mapUV = slices.Clone(p.mapUV)
	return &q
}

func (p *paletteData) size(plane int) int {
	if p == nil {
		return 0
	}
	if plane == 0 {
		return p.sizeY
	}
	return p.sizeUV
}

const maxPaletteColorsSearch = 64

// paletteAllowed reports whether palette_mode_info is coded for bsize.
func paletteAllowed(bsize int) bool {
	return bsize >= spec.BLOCK_8X8 && blockWidth(bsize) <= 64 && blockHeight(bsize) <= 64
}

// paletteSearchable additionally excludes 4xN / Nx4 blocks, whose chroma
// color map needs the special 2-pixel extension.
func paletteSearchable(bsize int) bool {
	return paletteAllowed(bsize) && blockWidth(bsize) >= 8 && blockHeight(bsize) >= 8
}

func paletteBsizeCtx(bsize int) int {
	return int(spec.Mi_Width_Log2[bsize]) + int(spec.Mi_Height_Log2[bsize]) - 2
}

func ceilLog2(x int) int {
	if x < 2 {
		return 0
	}
	i, p := 1, 2
	for p < x {
		i++
		p <<= 1
	}
	return i
}

// bitsNeeded returns the number of bits to represent v >= 0.
func bitsNeeded(v int) int {
	n := 0
	for v > 0 {
		n++
		v >>= 1
	}
	return n
}

// writeNS codes v with the ns(n) non-symmetric literal.
func writeNS(s *sink, v, n int) {
	w := bitsNeeded(n)
	m := (1 << uint(w)) - n
	if v < m {
		s.literal(v, w-1)
		return
	}
	t := v + m
	s.literal(t>>1, w-1)
	s.literal(t&1, 1)
}

// paletteCache mirrors get_palette_cache using the mode info grid.
func (g *modeGrid) paletteCache(r, c, plane int, cache *[16]uint16) int {
	var above, left *paletteData
	aboveN, leftN := 0, 0
	if (r*spec.MI_SIZE)%64 != 0 {
		above = g.at(r-1, c).pal
		aboveN = above.size(plane)
	}
	if g.inside(r, c-1) {
		left = g.at(r, c-1).pal
		leftN = left.size(plane)
	}
	ai, li, n := 0, 0, 0
	push := func(v uint16) {
		if n == 0 || v != cache[n-1] {
			cache[n] = v
			n++
		}
	}
	for ai < aboveN && li < leftN {
		aboveC := above.colors[plane][ai]
		leftC := left.colors[plane][li]
		if leftC < aboveC {
			push(leftC)
			li++
		} else {
			push(aboveC)
			ai++
			if leftC == aboveC {
				li++
			}
		}
	}
	for ; ai < aboveN; ai++ {
		push(above.colors[plane][ai])
	}
	for ; li < leftN; li++ {
		push(left.colors[plane][li])
	}
	return n
}

// writePaletteColors codes the (sorted) Y or U colors with the cache.
func writePaletteColors(s *sink, cache []uint16, colors []uint16, plane, bd int) {
	size := len(colors)
	var used [8]bool
	idx := 0
	for _, cv := range cache {
		if idx >= size {
			break
		}
		found := -1
		for j := range colors {
			if !used[j] && colors[j] == cv {
				found = j
				break
			}
		}
		if found >= 0 {
			used[found] = true
			s.literal(1, 1)
			idx++
		} else {
			s.literal(0, 1)
		}
	}
	var rem [8]int
	nr := 0
	for j := range colors {
		if !used[j] {
			rem[nr] = int(colors[j])
			nr++
		}
	}
	if nr == 0 {
		return
	}
	s.literal(rem[0], bd)
	if nr == 1 {
		return
	}
	luma := b2i(plane == 0)
	minBits := bd - 3
	need := 0
	for k := 1; k < nr; k++ {
		need = max(need, bitsNeeded(rem[k]-rem[k-1]-luma))
	}
	bits := max(minBits, need)
	s.literal(bits-minBits, 2)
	for k := 1; k < nr; k++ {
		s.literal(rem[k]-rem[k-1]-luma, bits)
		rng := (1 << uint(bd)) - rem[k] - luma
		bits = min(bits, ceilLog2(rng))
	}
}

// writePaletteV codes the V colors (delta coded with wrap, or raw).
func writePaletteV(s *sink, v []uint16, bd int) {
	n := len(v)
	maxVal := 1 << uint(bd)
	minBits := bd - 4
	var deltas [8]int
	need := 0
	for i := 1; i < n; i++ {
		d := int(v[i]) - int(v[i-1])
		best := d
		for _, alt := range [2]int{d - maxVal, d + maxVal} {
			if abs(alt) < abs(best) {
				best = alt
			}
		}
		deltas[i] = best
		need = max(need, bitsNeeded(abs(best)))
	}
	bits := max(minBits, need)
	if bits <= bd-1 {
		deltaCost := 1 + bd + 2
		for i := 1; i < n; i++ {
			deltaCost += bits + b2i(deltas[i] != 0)
		}
		if deltaCost < 1+n*bd {
			s.literal(1, 1)
			s.literal(bits-minBits, 2)
			s.literal(int(v[0]), bd)
			for i := 1; i < n; i++ {
				s.literal(abs(deltas[i]), bits)
				if deltas[i] != 0 {
					s.literal(b2i(deltas[i] < 0), 1)
				}
			}
			return
		}
	}
	s.literal(0, 1)
	for i := 0; i < n; i++ {
		s.literal(int(v[i]), bd)
	}
}

// writePaletteYInfo codes has_palette_y and, if set, the Y palette.
func writePaletteYInfo(s *sink, c *CDFContext, g *modeGrid, bd int, r, col, bsize int, pal *paletteData) {
	bctx := paletteBsizeCtx(bsize)
	ctx := 0
	if g.inside(r-1, col) && g.at(r-1, col).pal.size(0) > 0 {
		ctx++
	}
	if g.inside(r, col-1) && g.at(r, col-1).pal.size(0) > 0 {
		ctx++
	}
	n := pal.size(0)
	s.symbol(b2i(n > 0), c.PaletteYMode[bctx][ctx][:])
	if n == 0 {
		return
	}
	s.symbol(n-2, c.PaletteYSize[bctx][:])
	var cache [16]uint16
	cn := g.paletteCache(r, col, 0, &cache)
	writePaletteColors(s, cache[:cn], pal.colors[0][:n], 0, bd)
}

// writePaletteUVInfo codes has_palette_uv and, if set, the U/V palettes.
func writePaletteUVInfo(s *sink, c *CDFContext, g *modeGrid, bd int, r, col, bsize int, pal *paletteData) {
	n := pal.size(1)
	s.symbol(b2i(n > 0), c.PaletteUVMode[b2i(pal.size(0) > 0)][:])
	if n == 0 {
		return
	}
	s.symbol(n-2, c.PaletteUVSize[paletteBsizeCtx(bsize)][:])
	var cache [16]uint16
	cn := g.paletteCache(r, col, 1, &cache)
	writePaletteColors(s, cache[:cn], pal.colors[1][:n], 1, bd)
	writePaletteV(s, pal.colors[2][:n], bd)
}

// writePaletteModeInfo codes palette_mode_info for an intra block.
func writePaletteModeInfo(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo, hasChroma bool) {
	if !f.allowSC || !paletteAllowed(blk.miSize) {
		return
	}
	if blk.yMode == spec.DC_PRED {
		writePaletteYInfo(s, c, g, f.bitDepth, blk.miRow, blk.miCol, blk.miSize, blk.pal)
	}
	if hasChroma && blk.uvMode == spec.DC_PRED {
		writePaletteUVInfo(s, c, g, f.bitDepth, blk.miRow, blk.miCol, blk.miSize, blk.pal)
	}
}

func paletteColorCdf(c *CDFContext, plane, n, ctx int) []uint16 {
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

// writeColorMap codes a color index map in wavefront order (mirror of the
// decoder's get_palette_color_context / color map syntax).
func writeColorMap(s *sink, c *CDFContext, plane, n int, cm []uint8, st, onW, onH int) {
	writeNS(s, int(cm[0]), n)
	var scores [spec.PALETTE_COLORS]int
	var order [spec.PALETTE_COLORS]uint8
	for i := 1; i < onH+onW-1; i++ {
		for j := min(i, onW-1); j >= max(0, i-onH+1); j-- {
			r, col := i-j, j
			for k := range spec.PALETTE_COLORS {
				scores[k] = 0
				order[k] = uint8(k)
			}
			if col > 0 {
				scores[cm[r*st+col-1]] += 2
			}
			if r > 0 && col > 0 {
				scores[cm[(r-1)*st+col-1]]++
			}
			if r > 0 {
				scores[cm[(r-1)*st+col]] += 2
			}
			for k := range spec.PALETTE_NUM_NEIGHBORS {
				maxScore := scores[k]
				maxIdx := k
				for l := k + 1; l < n; l++ {
					if scores[l] > maxScore {
						maxScore = scores[l]
						maxIdx = l
					}
				}
				if maxIdx != k {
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
			for k := range spec.PALETTE_NUM_NEIGHBORS {
				hash += scores[k] * int(spec.Palette_Color_Hash_Multipliers[k])
			}
			ctx := int(spec.Palette_Color_Context[hash])
			v := cm[r*st+col]
			idx := 0
			for order[idx] != v {
				idx++
			}
			s.symbol(idx, paletteColorCdf(c, plane, n, ctx))
		}
	}
}

// paletteOnSize returns the coded (on-screen) color map size of a plane.
func paletteOnSize(g *modeGrid, blk *blockInfo, plane, subX, subY int) (onW, onH int) {
	bw, bh := blockWidth(blk.miSize), blockHeight(blk.miSize)
	onH = min(bh, (g.miRows-blk.miRow)*spec.MI_SIZE)
	onW = min(bw, (g.miCols-blk.miCol)*spec.MI_SIZE)
	if plane > 0 {
		bw >>= uint(subX)
		bh >>= uint(subY)
		onW >>= uint(subX)
		onH >>= uint(subY)
		if bw < 4 {
			onW += 2
		}
		if bh < 4 {
			onH += 2
		}
	}
	return
}

// writePaletteTokens codes palette_tokens for blk.
func writePaletteTokens(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo) {
	p := blk.pal
	if p == nil {
		return
	}
	if p.sizeY > 0 {
		onW, onH := paletteOnSize(g, blk, 0, f.subX, f.subY)
		writeColorMap(s, c, 0, p.sizeY, p.mapY, p.strideY, onW, onH)
	}
	if p.sizeUV > 0 {
		onW, onH := paletteOnSize(g, blk, 1, f.subX, f.subY)
		writeColorMap(s, c, 1, p.sizeUV, p.mapUV, p.strideUV, onW, onH)
	}
}

// ---- search ----

// palCand is one candidate palette (colors sorted as coded).
type palCand struct {
	n      int
	colors [3][8]uint16
}

// paletteScratch holds per-encoder search buffers.
type paletteScratch struct {
	vals   [64 * 64]uint32
	cnts   [64 * 64]int32
	cands  [7]palCand
	mapBuf [3][64 * 64]uint8 // 0: luma candidate, 1: luma best, 2: chroma candidate/best ping-pong
	uvBest [64 * 64]uint8
	scr    paletteData
	best   paletteData
	uvScr  paletteData
	uvBst  paletteData
}

// distinctSorted packs the visible pixels into vals and returns the distinct
// values sorted by descending count (counts in cnts).
func (ps *paletteScratch) distinct(n int) int {
	v := ps.vals[:n]
	slices.Sort(v)
	nd := 0
	for i := 0; i < n; {
		j := i
		for j < n && v[j] == v[i] {
			j++
		}
		v[nd] = v[i]
		ps.cnts[nd] = int32(j - i)
		nd++
		i = j
	}
	// sort by count desc (stable on value)
	type vc struct {
		v uint32
		c int32
	}
	var tmp [maxPaletteColorsSearch + 1]vc
	if nd > maxPaletteColorsSearch {
		return nd
	}
	for i := 0; i < nd; i++ {
		tmp[i] = vc{v[i], ps.cnts[i]}
	}
	slices.SortStableFunc(tmp[:nd], func(a, b vc) int { return int(b.c) - int(a.c) })
	for i := 0; i < nd; i++ {
		v[i], ps.cnts[i] = tmp[i].v, tmp[i].c
	}
	return nd
}

// kmeans clusters the nd distinct (weighted) values into k centers. dims is
// 1 (luma value) or 2 (u<<16|v pairs).
func (ps *paletteScratch) kmeans(nd, k, dims int, out *[8][2]int) int {
	var cent [8][2]float64
	for i := 0; i < k; i++ {
		cent[i] = unpackPal(ps.vals[i], dims)
	}
	assign := func(x [2]float64) int {
		best, bd := 0, 1e300
		for i := 0; i < k; i++ {
			d0 := x[0] - cent[i][0]
			d1 := x[1] - cent[i][1]
			d := d0*d0 + d1*d1
			if d < bd {
				best, bd = i, d
			}
		}
		return best
	}
	if nd > k {
		for it := 0; it < 12; it++ {
			var sum [8][2]float64
			var cnt [8]float64
			for i := 0; i < nd; i++ {
				x := unpackPal(ps.vals[i], dims)
				a := assign(x)
				w := float64(ps.cnts[i])
				sum[a][0] += x[0] * w
				sum[a][1] += x[1] * w
				cnt[a] += w
			}
			changed := false
			for i := 0; i < k; i++ {
				if cnt[i] == 0 {
					continue
				}
				nc := [2]float64{sum[i][0] / cnt[i], sum[i][1] / cnt[i]}
				if nc != cent[i] {
					changed = true
				}
				cent[i] = nc
			}
			if !changed {
				break
			}
		}
	}
	n := 0
	for i := 0; i < k; i++ {
		c := [2]int{int(cent[i][0] + 0.5), int(cent[i][1] + 0.5)}
		dup := false
		for j := 0; j < n; j++ {
			if out[j] == c {
				dup = true
				break
			}
		}
		if !dup {
			out[n] = c
			n++
		}
	}
	return n
}

func unpackPal(v uint32, dims int) [2]float64 {
	if dims == 1 {
		return [2]float64{float64(v), 0}
	}
	return [2]float64{float64(v >> 16), float64(v & 0xffff)}
}

// paletteRegion returns the plane origin and visible size of a block.
func (fe *frameEnc[P]) paletteRegion(plane, r, c, bsize int) (x0, y0, w, h, bw, bh int) {
	subX, subY := fe.planeSub(plane)
	bw, bh = blockWidth(bsize)>>uint(subX), blockHeight(bsize)>>uint(subY)
	x0 = (c >> uint(subX)) * 4
	y0 = (r >> uint(subY)) * 4
	w = min(bw, fe.visW[plane]-x0)
	h = min(bh, fe.visH[plane]-y0)
	return
}

// paletteCands computes candidate palettes for luma (uv=false) or chroma.
func (fe *frameEnc[P]) paletteCands(r, c, bsize int, uv bool) []palCand {
	ps := &fe.pal
	plane := 0
	if uv {
		plane = 1
	}
	x0, y0, w, h, _, _ := fe.paletteRegion(plane, r, c, bsize)
	if w <= 0 || h <= 0 {
		return nil
	}
	n := 0
	for y := 0; y < h; y++ {
		if uv {
			ru := fe.src[1].pix[(y0+y)*fe.src[1].stride+x0:]
			rv := fe.src[2].pix[(y0+y)*fe.src[2].stride+x0:]
			for x := 0; x < w; x++ {
				ps.vals[n] = uint32(ru[x])<<16 | uint32(rv[x])
				n++
			}
		} else {
			row := fe.src[0].pix[(y0+y)*fe.src[0].stride+x0:]
			for x := 0; x < w; x++ {
				ps.vals[n] = uint32(row[x])
				n++
			}
		}
	}
	nd := ps.distinct(n)
	if nd < 2 || nd > maxPaletteColorsSearch {
		return nil
	}
	dims := 1 + b2i(uv)
	out := ps.cands[:0]
	for k := 2; k <= min(8, nd); k++ {
		var cs [8][2]int
		m := ps.kmeans(nd, k, dims, &cs)
		if m != k {
			continue
		}
		slices.SortFunc(cs[:m], func(a, b [2]int) int {
			if a[0] != b[0] {
				return a[0] - b[0]
			}
			return a[1] - b[1]
		})
		var pc palCand
		pc.n = m
		for i := 0; i < m; i++ {
			if uv {
				pc.colors[1][i], pc.colors[2][i] = uint16(cs[i][0]), uint16(cs[i][1])
			} else {
				pc.colors[0][i] = uint16(cs[i][0])
			}
		}
		out = append(out, pc)
	}
	return out
}

// buildPaletteMap fills pd's map for plane group (luma or chroma) with the
// nearest palette index of each source pixel over the coded area, extended
// to the full block like the decoder.
func (fe *frameEnc[P]) buildPaletteMap(pd *paletteData, buf []uint8, r, c, bsize int, uv bool) {
	plane := 0
	n := pd.sizeY
	if uv {
		plane = 1
		n = pd.sizeUV
	}
	x0, y0, _, _, bw, bh := fe.paletteRegion(plane, r, c, bsize)
	blk := blockInfo{miRow: r, miCol: c, miSize: bsize}
	onW, onH := paletteOnSize(&fe.grid, &blk, plane, fe.subX, fe.subY)
	cm := buf[:bw*bh]
	for y := 0; y < onH; y++ {
		for x := 0; x < onW; x++ {
			best, bd := 0, int64(-1)
			if uv {
				u := int64(fe.src[1].pix[(y0+y)*fe.src[1].stride+x0+x])
				v := int64(fe.src[2].pix[(y0+y)*fe.src[2].stride+x0+x])
				for k := 0; k < n; k++ {
					du := u - int64(pd.colors[1][k])
					dv := v - int64(pd.colors[2][k])
					d := du*du + dv*dv
					if bd < 0 || d < bd {
						best, bd = k, d
					}
				}
			} else {
				v := int64(fe.src[0].pix[(y0+y)*fe.src[0].stride+x0+x])
				for k := 0; k < n; k++ {
					d := v - int64(pd.colors[0][k])
					d *= d
					if bd < 0 || d < bd {
						best, bd = k, d
					}
				}
			}
			cm[y*bw+x] = uint8(best)
		}
		for x := onW; x < bw; x++ {
			cm[y*bw+x] = cm[y*bw+onW-1]
		}
	}
	for y := onH; y < bh; y++ {
		copy(cm[y*bw:(y+1)*bw], cm[(onH-1)*bw:onH*bw])
	}
	if uv {
		pd.mapUV, pd.strideUV = cm, bw
	} else {
		pd.mapY, pd.strideY = cm, bw
	}
}

// paletteYRate returns the rate of palette_mode_info (Y part) plus the Y
// palette tokens for a DC_PRED luma candidate (pd == nil: no palette).
func (fe *frameEnc[P]) paletteYRate(r, c, bsize int, pd *paletteData) int {
	if !fe.cfg.allowSC || !paletteAllowed(bsize) {
		return 0
	}
	s := fe.countSink()
	writePaletteYInfo(&s, &fe.cdf, &fe.grid, fe.bitDepth, r, c, bsize, pd)
	if pd != nil && pd.sizeY > 0 {
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize}
		onW, onH := paletteOnSize(&fe.grid, &blk, 0, fe.subX, fe.subY)
		writeColorMap(&s, &fe.cdf, 0, pd.sizeY, pd.mapY, pd.strideY, onW, onH)
	}
	return s.cost
}

// paletteUVRate is the chroma counterpart; lumaPal gives the luma palette
// size context.
func (fe *frameEnc[P]) paletteUVRate(r, c, bsize int, lumaPal, pd *paletteData) int {
	if !fe.cfg.allowSC || !paletteAllowed(bsize) {
		return 0
	}
	var tmp paletteData
	if lumaPal != nil {
		tmp.sizeY = lumaPal.sizeY
	}
	if pd != nil {
		tmp.sizeUV = pd.sizeUV
		tmp.colors[1], tmp.colors[2] = pd.colors[1], pd.colors[2]
	}
	s := fe.countSink()
	writePaletteUVInfo(&s, &fe.cdf, &fe.grid, fe.bitDepth, r, c, bsize, &tmp)
	if pd != nil && pd.sizeUV > 0 {
		blk := blockInfo{miRow: r, miCol: c, miSize: bsize}
		onW, onH := paletteOnSize(&fe.grid, &blk, 1, fe.subX, fe.subY)
		writeColorMap(&s, &fe.cdf, 1, pd.sizeUV, pd.mapUV, pd.strideUV, onW, onH)
	}
	return s.cost
}

// lumaPaletteCands appends palette candidates to the luma candidate list.
func (fe *frameEnc[P]) lumaPaletteCands(out []lumaCand, r, c, bsize int) []lumaCand {
	if !fe.cfg.allowSC || !paletteSearchable(bsize) {
		return out
	}
	for i := range fe.paletteCands(r, c, bsize, false) {
		out = append(out, lumaCand{m: intraMode{mode: spec.DC_PRED}, pal: i + 1})
	}
	return out
}

// setupLumaPalette prepares the scratch palette of candidate cd (index
// pal-1 into the last paletteCands result) and returns it.
func (fe *frameEnc[P]) setupLumaPalette(r, c, bsize, idx int) *paletteData {
	ps := &fe.pal
	pd := &ps.scr
	*pd = paletteData{sizeY: ps.cands[idx].n}
	pd.colors[0] = ps.cands[idx].colors[0]
	fe.buildPaletteMap(pd, ps.mapBuf[0][:], r, c, bsize, false)
	return pd
}

// keepLumaPalette copies the scratch luma palette into the best slot.
func (fe *frameEnc[P]) keepLumaPalette(pd *paletteData) *paletteData {
	ps := &fe.pal
	ps.best = *pd
	ps.best.mapY = ps.mapBuf[1][:len(pd.mapY)]
	copy(ps.best.mapY, pd.mapY)
	return &ps.best
}

// chromaPaletteCands computes chroma palette candidates (stored in fe.pal.cands).
func (fe *frameEnc[P]) chromaPaletteCands(r, c, bsize int) int {
	if !fe.cfg.allowSC || !paletteSearchable(bsize) || fe.numPlanes < 3 {
		return 0
	}
	return len(fe.paletteCands(r, c, bsize, true))
}

func (fe *frameEnc[P]) setupChromaPalette(r, c, bsize, idx int) *paletteData {
	ps := &fe.pal
	pd := &ps.uvScr
	*pd = paletteData{sizeUV: ps.cands[idx].n}
	pd.colors[1], pd.colors[2] = ps.cands[idx].colors[1], ps.cands[idx].colors[2]
	fe.buildPaletteMap(pd, ps.mapBuf[2][:], r, c, bsize, true)
	return pd
}

func (fe *frameEnc[P]) keepChromaPalette(pd *paletteData) *paletteData {
	ps := &fe.pal
	ps.uvBst = *pd
	ps.uvBst.mapUV = ps.uvBest[:len(pd.mapUV)]
	copy(ps.uvBst.mapUV, pd.mapUV)
	return &ps.uvBst
}

// combinePalette builds the final heap palette of a block (nil if none).
func combinePalette(y, uv *paletteData) *paletteData {
	if y.size(0) == 0 && uv.size(1) == 0 {
		return nil
	}
	out := &paletteData{}
	if y.size(0) > 0 {
		out.sizeY = y.sizeY
		out.colors[0] = y.colors[0]
		out.mapY = slices.Clone(y.mapY)
		out.strideY = y.strideY
	}
	if uv.size(1) > 0 {
		out.sizeUV = uv.sizeUV
		out.colors[1], out.colors[2] = uv.colors[1], uv.colors[2]
		out.mapUV = slices.Clone(uv.mapUV)
		out.strideUV = uv.strideUV
	}
	return out
}
