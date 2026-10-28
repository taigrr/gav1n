package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/cdef"
	"github.com/taigrr/gav1n/internal/pixel"
)

// cdefInput describes a deblocked frame for CDEF search/application.
//
// rec planes must be addressable over the 8x8-aligned MI area, i.e. at least
// ((miRows+1)&^1)*4>>subY rows of ((miCols+1)&^1)*4>>subX samples, exactly
// as the decoder's CurrFrame (the samples past MiCols*4 / MiRows*4 are read
// by the direction search and overwritten by the filter, as in the decoder).
type cdefInput[P pixel.Pixel] struct {
	rec       [3][]P
	recStride [3]int
	src       [3][]P
	srcStride [3]int
	width     int
	height    int
	miRows    int
	miCols    int
	subX      int
	subY      int
	numPlanes int
	bitDepth  int
	skip      func(miRow, miCol int) bool
	workers   int // goroutines for search and application (<= 1: serial)
}

// cdefResult holds the frame CDEF parameters chosen by cdefSearch.
type cdefResult struct {
	damping int
	bits    int
	y, uv   [8][2]int
	idx     []int8
	ctx     *cdefCtx // pre-filter state of the searched frame, reused by cdefApply
}

type cdefBlock struct {
	r, c      int
	dir, vari int
}

// cdefCtx is the shared state of search and application: the pre-filter
// padded copy of every plane (cdef.VeryLarge outside the MI area) and the
// non-skip 8x8 blocks of each 64x64 filter block with their directions.
type cdefCtx struct {
	pad    [3][]uint16
	padW   [3]int
	fbCols int
	fbRows int
	blocks [][]cdefBlock
}

func (in *cdefInput[P]) planeSub(p int) (int, int) {
	if p == 0 {
		return 0, 0
	}
	return in.subX, in.subY
}

func newCdefCtx[P pixel.Pixel](in *cdefInput[P]) *cdefCtx {
	ctx := &cdefCtx{fbCols: (in.miCols + 15) >> 4, fbRows: (in.miRows + 15) >> 4}
	B := cdef.Border
	for p := range in.numPlanes {
		sx, sy := in.planeSub(p)
		W, H := (in.miCols*4)>>sx, (in.miRows*4)>>sy
		W8, H8 := (((in.miCols+1)&^1)*4)>>sx, (((in.miRows+1)&^1)*4)>>sy
		pw, ph := W8+2*B, H8+2*B
		pad := make([]uint16, pw*ph)
		for i := range pad {
			pad[i] = cdef.VeryLarge
		}
		rec, st := in.rec[p], in.recStride[p]
		parFor((H+63)/64, in.workers, func(i int) {
			for y := i * 64; y < min(H, i*64+64); y++ {
				row := rec[y*st : y*st+W]
				dr := pad[(y+B)*pw+B:]
				for x, v := range row {
					dr[x] = uint16(v)
				}
			}
		})
		ctx.pad[p], ctx.padW[p] = pad, pw
	}
	skipAt := func(r, c int) bool {
		return in.skip(min(r, in.miRows-1), min(c, in.miCols-1))
	}
	ctx.blocks = make([][]cdefBlock, ctx.fbRows*ctx.fbCols)
	parFor(ctx.fbRows*ctx.fbCols, in.workers, func(fi int) {
		fr, fc := fi/ctx.fbCols, fi%ctx.fbCols
		{
			var bl []cdefBlock
			for r := fr * 16; r < min(fr*16+16, in.miRows); r += 2 {
				for c := fc * 16; c < min(fc*16+16, in.miCols); c += 2 {
					if skipAt(r, c) && skipAt(r+1, c) && skipAt(r, c+1) && skipAt(r+1, c+1) {
						continue
					}
					d, v := cdef.Direction(in.rec[0], r*4*in.recStride[0]+c*4, in.recStride[0], in.bitDepth)
					bl = append(bl, cdefBlock{r: r, c: c, dir: d, vari: v})
				}
			}
			ctx.blocks[fr*ctx.fbCols+fc] = bl
		}
	})
	return ctx
}

// filterBlock filters plane p of block b with the given (unshifted) strengths
// into dst. damping is CdefDamping.
func filterBlock[P, D pixel.Pixel](ctx *cdefCtx, in *cdefInput[P], dst []D, dstOff, dstStride, p int, b *cdefBlock, pri, sec, damping int) {
	csh := in.bitDepth - 8
	priStr, secStr := pri<<csh, sec<<csh
	sx, sy := in.planeSub(p)
	dir := 0
	if p == 0 {
		if priStr != 0 {
			dir = b.dir
		}
		priStr = cdef.PriStrength(priStr, b.vari)
		damping += csh
	} else {
		if priStr != 0 {
			dir = cdef.UVDir(in.subX, in.subY, b.dir)
		}
		damping += csh - 1
	}
	pw := ctx.padW[p]
	x0, y0 := (b.c*4)>>sx, (b.r*4)>>sy
	so := (y0+cdef.Border)*pw + x0 + cdef.Border
	cdef.Filter(dst, dstOff, dstStride, ctx.pad[p], so, pw, 8>>sx, 8>>sy, priStr, secStr, damping, dir, in.bitDepth)
}

// cdefApply applies CDEF with the parameters in res to in.rec in place,
// producing exactly the decoder's CdefFrame.
func cdefApply[P pixel.Pixel](in *cdefInput[P], res *cdefResult) {
	ctx := res.ctx
	if ctx == nil {
		ctx = newCdefCtx(in)
	}
	res.ctx = nil
	cdefApplyCtx(ctx, in, res)
}

func cdefApplyCtx[P pixel.Pixel](ctx *cdefCtx, in *cdefInput[P], res *cdefResult) {
	parFor(len(ctx.blocks), in.workers, func(fb int) {
		bl := ctx.blocks[fb]
		idx := int(res.idx[fb])
		if idx < 0 {
			return
		}
		for i := range bl {
			b := &bl[i]
			for p := range in.numPlanes {
				sx, sy := in.planeSub(p)
				st := in.recStride[p]
				off := ((b.r*4)>>sy)*st + (b.c*4)>>sx
				s := res.y[idx]
				if p > 0 {
					s = res.uv[idx]
				}
				filterBlock(ctx, in, in.rec[p], off, st, p, b, s[0], s[1], res.damping)
			}
		}
	})
}

func cdefCandidates(speed int) [][2]int {
	pris := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	secs := []int{0, 1, 2, 4}
	switch {
	case speed >= 6:
		pris = []int{0, 2, 4, 6, 8, 12}
		secs = []int{0, 2, 4}
	case speed >= 3:
		pris = []int{0, 1, 2, 3, 4, 6, 8, 10, 12, 15}
	}
	var out [][2]int
	for _, p := range pris {
		for _, s := range secs {
			out = append(out, [2]int{p, s})
		}
	}
	return out
}

func cdefDampings(speed int) []int {
	switch {
	case speed >= 6:
		return []int{4}
	case speed >= 3:
		return []int{3, 5}
	}
	return []int{3, 4, 5, 6}
}

// cdefSSE returns, for every coded filter block, the SSE of luma and of
// both chroma planes after filtering with each candidate.
func cdefSSE[P pixel.Pixel](ctx *cdefCtx, in *cdefInput[P], fbs []int, cands [][2]int, damping int) (sy, su [][]int64) {
	sy = make([][]int64, len(fbs))
	su = make([][]int64, len(fbs))
	parFor(len(fbs), in.workers, func(k int) {
		var tmp [64]uint16
		fb := fbs[k]
		sy[k] = make([]int64, len(cands))
		su[k] = make([]int64, len(cands))
		for i := range ctx.blocks[fb] {
			b := &ctx.blocks[fb][i]
			for p := range in.numPlanes {
				sx, ssy := in.planeSub(p)
				w, h := 8>>sx, 8>>ssy
				x0, y0 := (b.c*4)>>sx, (b.r*4)>>ssy
				vw := min(w, ((in.width+sx)>>sx)-x0)
				vh := min(h, ((in.height+ssy)>>ssy)-y0)
				if vw <= 0 || vh <= 0 {
					continue
				}
				src, st := in.src[p], in.srcStride[p]
				out := sy[k]
				if p > 0 {
					out = su[k]
				}
				for ci, c := range cands {
					if p > 0 && in.numPlanes == 1 {
						break
					}
					filterBlock(ctx, in, tmp[:], 0, w, p, b, c[0], c[1], damping)
					var e int64
					for y := range vh {
						sr := src[(y0+y)*st+x0:]
						for x := range vw {
							d := int64(tmp[y*w+x]) - int64(sr[x])
							e += d * d
						}
					}
					out[ci] += e
				}
			}
		}
	})
	return
}

// cdefSelect greedily picks n (luma, chroma) candidate pairs minimizing the
// summed per-fb minimum SSE, refining each slot by coordinate descent.
func cdefSelect(sy, su [][]int64, nc, n int) (ys, us []int, total int64) {
	nfb := len(sy)
	others := make([]int64, nfb)
	slotCost := func(fb, j int) int64 { return sy[fb][ys[j]] + su[fb][us[j]] }
	optimize := func(k int, luma bool) {
		for fb := range nfb {
			m := int64(-1)
			for j := range ys {
				if j == k {
					continue
				}
				if c := slotCost(fb, j); m < 0 || c < m {
					m = c
				}
			}
			others[fb] = m
		}
		best, bestV := int64(-1), 0
		for v := range nc {
			var t int64
			for fb := range nfb {
				var c int64
				if luma {
					c = sy[fb][v] + su[fb][us[k]]
				} else {
					c = sy[fb][ys[k]] + su[fb][v]
				}
				if o := others[fb]; o >= 0 && o < c {
					c = o
				}
				t += c
			}
			if best < 0 || t < best {
				best, bestV = t, v
			}
		}
		if luma {
			ys[k] = bestV
		} else {
			us[k] = bestV
		}
		total = best
	}
	for k := range n {
		ys = append(ys, 0)
		us = append(us, 0)
		optimize(k, true)
		optimize(k, false)
	}
	for range 2 {
		for k := range n {
			optimize(k, true)
			optimize(k, false)
		}
	}
	return
}

// cdefSearch chooses CDEF damping, cdef_bits, strengths and per-fb indices
// minimizing J = SSE<<13 + lambda*bits*512 (libaom pickcdef.c style).
func cdefSearch[P pixel.Pixel](in *cdefInput[P], lambda int64, speed int) cdefResult {
	ctx := newCdefCtx(in)
	res := cdefResult{damping: 3, idx: make([]int8, len(ctx.blocks)), ctx: ctx}
	var fbs []int
	for fb, bl := range ctx.blocks {
		res.idx[fb] = -1
		if len(bl) > 0 {
			fbs = append(fbs, fb)
		}
	}
	if len(fbs) == 0 {
		return res
	}
	cands := cdefCandidates(speed)
	stBits := 6
	if in.numPlanes > 1 {
		stBits = 12
	}
	bestJ := int64(-1)
	for _, damping := range cdefDampings(speed) {
		sy, su := cdefSSE(ctx, in, fbs, cands, damping)
		for bits := range 4 {
			n := 1 << bits
			if bits > 0 && n > len(fbs) {
				break
			}
			ys, us, sse := cdefSelect(sy, su, len(cands), n)
			rate := int64(bits*len(fbs) + n*stBits)
			j := sse<<13 + lambda*rate*512
			if bestJ >= 0 && j >= bestJ {
				continue
			}
			bestJ = j
			res.damping, res.bits = damping, bits
			res.y, res.uv = [8][2]int{}, [8][2]int{}
			for k := range n {
				res.y[k] = cands[ys[k]]
				res.uv[k] = cands[us[k]]
			}
			for k, fb := range fbs {
				bi, bc := 0, int64(-1)
				for s := range n {
					if c := sy[k][ys[s]] + su[k][us[s]]; bc < 0 || c < bc {
						bi, bc = s, c
					}
				}
				res.idx[fb] = int8(bi)
			}
		}
	}
	return res
}
