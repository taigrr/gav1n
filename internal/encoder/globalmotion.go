package encoder

import (
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Global motion estimation per reference (libaom global_motion_facade.c
// approach: correspondences + RANSAC, integerized refinement against the
// segmented warp error, error-advantage selection).

const (
	gmErrAdvTr      = 0.65
	gmErrAdvEarlyTr = 0.70
	gmErrAdvProdTr  = 20000
)

// gmUsed counts frames that code a warping global motion (tests/stats).
var gmUsed atomic.Int64

// gmTransUsed counts references coded with TRANSLATION global motion.
var gmTransUsed atomic.Int64

var gmDebug = os.Getenv("GAV1N_GMDBG") != ""

// gmTestOverride, when set (tests), forces the global motion of a reference.
var gmTestOverride func(ref int) (typ int, params [6]int, ok bool)

type gmErrCtx[P pixel.Pixel] struct {
	src, ref gmPlane[P]
	segs     [][2]int
	bitDepth int
	predI    [gmSegBlock * gmSegBlock]int32
	predP    [gmSegBlock * gmSegBlock]P
}

func (c *gmErrCtx[P]) frameErr() int64 {
	var s int64
	for _, sg := range c.segs {
		x, y := sg[0], sg[1]
		s += encdsp.SAD(c.src.pix[y*c.src.stride+x:], c.src.stride, c.ref.pix[y*c.ref.stride+x:], c.ref.stride, gmSegBlock, gmSegBlock)
	}
	return s
}

func (c *gmErrCtx[P]) warpErr(p *[6]int, limit int64) int64 {
	if _, ok := mc.SetupShear(p); !ok {
		return math.MaxInt64
	}
	rnd := mc.RoundingVars(c.bitDepth, false)
	var s int64
	for _, sg := range c.segs {
		x, y := sg[0], sg[1]
		mc.BlockWarp(c.predI[:], gmSegBlock, c.ref.pix, c.ref.stride, c.ref.w-1, c.ref.h-1, p, x, y, gmSegBlock, gmSegBlock, 0, 0, rnd)
		mc.Put(c.predP[:], gmSegBlock, c.predI[:], gmSegBlock, gmSegBlock, gmSegBlock, c.bitDepth)
		s += encdsp.SAD(c.src.pix[y*c.src.stride+x:], c.src.stride, c.predP[:], gmSegBlock, gmSegBlock, gmSegBlock)
		if s > limit {
			return math.MaxInt64
		}
	}
	return s
}

// refine is libaom av1_refine_integerized_param.
func (c *gmErrCtx[P]) refine(p *[6]int, typ, nRef int, refErr int64) int64 {
	gmForceType(p, typ)
	if nRef == 0 {
		return c.warpErr(p, int64(float64(refErr)*gmErrAdvTr))
	}
	best := c.warpErr(p, int64(float64(refErr)*gmErrAdvEarlyTr))
	if best == math.MaxInt64 {
		return best
	}
	nParams := [4]int{0, 2, 4, 6}[typ]
	step := 1 << uint(nRef-1)
	for i := 0; i < nRef; i, step = i+1, step>>1 {
		for k := range nParams {
			cur := p[k]
			bestP := cur
			dir := 0
			for _, d := range [2]int{-1, 1} {
				p[k] = gmAddOffset(k, cur, d*step)
				gmForceType(p, typ)
				if e := c.warpErr(p, best); e < best {
					best, bestP, dir = e, p[k], d
				}
			}
			for dir != 0 {
				p[k] = gmAddOffset(k, bestP, step*dir)
				gmForceType(p, typ)
				if e := c.warpErr(p, best); e < best {
					best, bestP = e, p[k]
				} else {
					dir = 0
				}
			}
			p[k] = bestP
			gmForceType(p, typ)
		}
	}
	return best
}

// gmRefSearched reports whether ref gets a global motion search at level.
func gmRefSearched(ref, level int) bool {
	switch level {
	case 0:
		return false
	case 1:
		return ref == spec.LAST_FRAME || ref == spec.GOLDEN_FRAME || ref == spec.ALTREF_FRAME
	case 2:
		return ref != spec.LAST2_FRAME && ref != spec.LAST3_FRAME
	}
	return true
}

// setupGlobalMotion decides the global motion of every reference of the
// frame (identity for intra frames) before the block search.
func (fe *frameEnc[P]) setupGlobalMotion(fp *frameParams) {
	fp.gm = *identityGm()
	for r := range fp.gmPrev {
		fp.gmPrev[r] = gmDefault
	}
	fe.mt.gmWarp = [spec.TOTAL_REFS_PER_FRAME]bool{}
	if fp.frameIsIntra || fp.lst {
		return
	}
	if fp.primaryRef != spec.PRIMARY_REF_NONE {
		fp.gmPrev = fe.refs[fp.refFrameIdx[fp.primaryRef]].gm
	}
	fe.mvp.gm = &fp.gm
	type job struct{ ref, slot int }
	var jobs []job
	if gmTestOverride != nil {
		for _, ref := range fe.activeRefs {
			if typ, p, ok := gmTestOverride(ref); ok {
				fp.gm.typ[ref], fp.gm.params[ref] = typ, p
			}
		}
	} else if fe.sp.gmSearch > 0 && !fp.forceIntMv {
		seen := map[int]bool{}
		for _, ref := range fe.activeRefs {
			slot := fp.refFrameIdx[ref-spec.LAST_FRAME]
			if !gmRefSearched(ref, fe.sp.gmSearch) || seen[slot] || fe.refScaled(ref) {
				continue
			}
			seen[slot] = true
			jobs = append(jobs, job{ref, slot})
		}
	}
	if len(jobs) > 0 {
		w, h := fe.visW[0], fe.visH[0]
		bsz, levels := gmLevels(w, h)
		src := gmPyramid(gmPlane[P]{pix: fe.src[0].pix, stride: fe.src[0].stride, w: w, h: h}, levels)
		type res struct {
			typ int
			p   [6]int
		}
		out := make([]res, len(jobs))
		var wg sync.WaitGroup
		sem := make(chan struct{}, max(fe.threads, 1))
		for i, jb := range jobs {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				rp := &fe.refs[jb.slot].planes[0]
				ref := gmPyramid(gmPlane[P]{pix: rp.pix, stride: rp.stride, w: w, h: h}, levels)
				out[i].typ, out[i].p = fe.estimateGm(src, ref, bsz, jb.ref, &fp.gmPrev[jb.ref], fp.highPrecMv)
			}()
		}
		wg.Wait()
		for i, jb := range jobs {
			for _, ref := range fe.activeRefs {
				if fp.refFrameIdx[ref-spec.LAST_FRAME] == jb.slot {
					fp.gm.typ[ref], fp.gm.params[ref] = out[i].typ, out[i].p
				}
			}
		}
	}
	used := false
	for _, ref := range fe.activeRefs {
		if fp.gm.typ[ref] == spec.TRANSLATION {
			gmTransUsed.Add(1)
		}
		if fp.gm.typ[ref] > spec.TRANSLATION {
			p := fp.gm.params[ref]
			_, fe.mt.gmWarp[ref] = mc.SetupShear(&p)
			used = used || fe.mt.gmWarp[ref]
		}
	}
	if used {
		gmUsed.Add(1)
	}
	if gmDebug {
		fmt.Fprintf(os.Stderr, "gm frame order %d: types %v\n", fp.orderHint, fp.gm.typ[1:])
	}
}

func (fe *frameEnc[P]) estimateGm(src, ref []gmPlane[P], bsz, refName int, prev *[6]int, hp bool) (int, [6]int) {
	outTyp, outP := spec.IDENTITY, gmDefault
	corr := gmMatch(src, ref, bsz, fe.bitDepth)
	w, h := src[0].w, src[0].h
	segStride := (w + gmSegBlock - 1) / gmSegBlock
	bestAdv := gmErrAdvTr
	ctx := &gmErrCtx[P]{src: src[0], ref: ref[0], bitDepth: fe.bitDepth}
	for _, typ := range [3]int{spec.TRANSLATION, spec.ROTZOOM, spec.AFFINE} {
		if typ == spec.TRANSLATION && !(fe.sp.gmTrans || gmTranslation) {
			continue
		}
		model, inl, ok := gmRansac(typ, corr, uint64(refName*4+typ))
		if gmDebug {
			n := 0
			for _, b := range inl {
				n += b2i(b)
			}
			fmt.Fprintf(os.Stderr, "ref %d typ %d corr %d inl %d ok %v model %.4f\n", refName, typ, len(corr), n, ok, model)
		}
		if !ok {
			continue
		}
		p := gmQuantize(model, typ)
		if typ == spec.TRANSLATION {
			p = gmQuantizeTrans(model, hp)
		}
		if _, ok := mc.SetupShear(&p); !ok || gmTypeOf(&p) < typ || gmTypeOf(&p) == spec.IDENTITY {
			continue
		}
		mark := map[int]bool{}
		var segs [][2]int
		for i, c := range corr {
			if !inl[i] || mark[c.seg] {
				continue
			}
			mark[c.seg] = true
			x, y := (c.seg%segStride)*gmSegBlock, (c.seg/segStride)*gmSegBlock
			if x+gmSegBlock <= w && y+gmSegBlock <= h {
				segs = append(segs, [2]int{x, y})
			}
		}
		if lim := fe.sp.gmMaxSegs; lim > 0 && len(segs) > lim {
			stride := (len(segs) + lim - 1) / lim
			k := 0
			for i := 0; i < len(segs); i += stride {
				segs[k] = segs[i]
				k++
			}
			segs = segs[:k]
		}
		ctx.segs = segs
		refErr := ctx.frameErr()
		if refErr == 0 {
			continue
		}
		nRef := fe.sp.gmRefine
		if typ == spec.TRANSLATION {
			// refinement steps at the general translation precision would
			// leave the translation-only precision
			nRef = 0
		}
		werr := ctx.refine(&p, gmTypeOf(&p), nRef, refErr)
		t := gmTypeOf(&p)
		if werr == math.MaxInt64 || t == spec.IDENTITY || (t == spec.TRANSLATION) != (typ == spec.TRANSLATION) {
			continue
		}
		adv := float64(werr) / float64(refErr)
		cost := gmCostBits(t, &p, prev, hp)
		if gmDebug {
			fmt.Fprintf(os.Stderr, "  segs %d refErr %d werr %d adv %.3f cost %d\n", len(segs), refErr, werr, adv, cost)
		}
		if adv >= gmErrAdvTr || adv*float64(cost) >= gmErrAdvProdTr {
			continue
		}
		if adv < bestAdv {
			bestAdv, outTyp, outP = adv, t, p
		}
	}
	return outTyp, outP
}

// gmTranslation forces TRANSLATION global motion candidates at every
// speed (they measured slightly negative at speed 6, so presets only try
// them at speed <= 2).
var gmTranslation = envPct("GAV1N_GMTRANS", 0) != 0
