package encoder

import (
	"encoding/binary"
	"errors"
	"math"
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/pixel"
)

// fpStats are per-frame first-pass statistics (libaom firstpass.c
// FIRSTPASS_STATS subset). Errors are per-pixel mean squared errors at
// 8-bit scale.
type fpStats struct {
	intraErr, codedErr, srCodedErr float64
	pcntInter, pcntMotion          float64
	pcntSecondRef, pcntNeutral     float64
	intraSkip                      float64
	mvr, mvc, mvrAbs, mvcAbs       float64
}

const fpFields = 13

func (s *fpStats) fields() []*float64 {
	return []*float64{&s.intraErr, &s.codedErr, &s.srCodedErr, &s.pcntInter, &s.pcntMotion,
		&s.pcntSecondRef, &s.pcntNeutral, &s.intraSkip, &s.mvr, &s.mvc, &s.mvrAbs, &s.mvcAbs, new(float64)}
}

var fpMagic = [4]byte{'G', 'F', 'P', '1'}

func marshalStats(st []fpStats) []byte {
	out := append([]byte(nil), fpMagic[:]...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(st)))
	for i := range st {
		for _, f := range st[i].fields() {
			out = binary.LittleEndian.AppendUint64(out, math.Float64bits(*f))
		}
	}
	return out
}

func unmarshalStats(b []byte) ([]fpStats, error) {
	if len(b) < 8 || [4]byte(b[:4]) != fpMagic {
		return nil, errors.New("encoder: bad first-pass stats")
	}
	n := int(binary.LittleEndian.Uint32(b[4:]))
	if len(b) != 8+n*fpFields*8 {
		return nil, errors.New("encoder: truncated first-pass stats")
	}
	st := make([]fpStats, n)
	o := 8
	for i := range st {
		for _, f := range st[i].fields() {
			*f = math.Float64frombits(binary.LittleEndian.Uint64(b[o:]))
			o += 8
		}
	}
	return st, nil
}

type fpPlane struct {
	p8     []uint8
	p16    []uint16
	stride int
}

func lumaOf(p *Picture) fpPlane {
	return fpPlane{p8: p.Pix8[0], p16: p.Pix16[0], stride: p.Stride[0]}
}

func (f fpPlane) at(x, y int) int32 {
	if f.p8 != nil {
		return int32(f.p8[y*f.stride+x])
	}
	return int32(f.p16[y*f.stride+x])
}

const fpBlk = 16

type fpAcc struct {
	intra, coded, sr                     float64
	inter, motion, second, neutral, skip float64
	mvr, mvc, mvrAbs, mvcAbs             float64
	n                                    float64
}

// firstPass computes first-pass stats of cur predicted from prev (and
// prev2 as the second reference), like libaom's av1_first_pass.
func firstPass(cur, prev, prev2 *Picture, w, h, bd, threads int) fpStats {
	c := lumaOf(cur)
	var p, p2 *fpPlane
	if prev != nil {
		v := lumaOf(prev)
		p = &v
	}
	if prev2 != nil {
		v := lumaOf(prev2)
		p2 = &v
	}
	rows := (h + fpBlk - 1) / fpBlk
	accs := make([]fpAcc, rows)
	threads = max(threads, 1)
	var wg sync.WaitGroup
	next := make(chan int, rows)
	for r := range rows {
		next <- r
	}
	close(next)
	for range min(threads, rows) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range next {
				fpRow(&accs[r], c, p, p2, r, w, h, bd)
			}
		}()
	}
	wg.Wait()
	var a fpAcc
	for i := range accs {
		x := &accs[i]
		a.intra += x.intra
		a.coded += x.coded
		a.sr += x.sr
		a.inter += x.inter
		a.motion += x.motion
		a.second += x.second
		a.neutral += x.neutral
		a.skip += x.skip
		a.mvr += x.mvr
		a.mvc += x.mvc
		a.mvrAbs += x.mvrAbs
		a.mvcAbs += x.mvcAbs
		a.n += x.n
	}
	px := float64(w * h)
	s := fpStats{intraErr: a.intra / px, codedErr: a.coded / px, srCodedErr: a.sr / px}
	s.pcntInter, s.pcntMotion = a.inter/a.n, a.motion/a.n
	s.pcntSecondRef, s.pcntNeutral, s.intraSkip = a.second/a.n, a.neutral/a.n, a.skip/a.n
	if a.motion > 0 {
		s.mvr, s.mvc = a.mvr/a.motion, a.mvc/a.motion
		s.mvrAbs, s.mvcAbs = a.mvrAbs/a.motion, a.mvcAbs/a.motion
	}
	return s
}

func fpSSE(c, r fpPlane, x0, y0, bw, bh, dx, dy int, limit int64) int64 {
	var s int64
	for y := 0; y < bh; y += 4 {
		n := min(4, bh-y)
		co := (y0+y)*c.stride + x0
		ro := (y0+y+dy)*r.stride + x0 + dx
		if c.p8 != nil {
			s += encdsp.SSE(c.p8[co:], c.stride, r.p8[ro:], r.stride, bw, n)
		} else {
			s += encdsp.SSE(c.p16[co:], c.stride, r.p16[ro:], r.stride, bw, n)
		}
		if s > limit {
			return s
		}
	}
	return s
}

func fpSearch(c, r fpPlane, x0, y0, bw, bh, w, h int, start [2]int) (int64, [2]int, int64) {
	ok := func(dx, dy int) bool {
		return x0+dx >= 0 && y0+dy >= 0 && x0+dx+bw <= w && y0+dy+bh <= h && dx >= -64 && dx <= 64 && dy >= -64 && dy <= 64
	}
	zero := fpSSE(c, r, x0, y0, bw, bh, 0, 0, math.MaxInt64)
	best, bmv := zero, [2]int{}
	if start != bmv && ok(start[0], start[1]) {
		if e := fpSSE(c, r, x0, y0, bw, bh, start[0], start[1], best); e < best {
			best, bmv = e, start
		}
	}
	for step := 16; step >= 1; step >>= 1 {
		for moved := true; moved; {
			moved = false
			cen := bmv
			for _, d := range [8][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {-1, -1}, {1, -1}, {-1, 1}, {1, 1}} {
				mx, my := cen[0]+d[0]*step, cen[1]+d[1]*step
				if !ok(mx, my) {
					continue
				}
				if e := fpSSE(c, r, x0, y0, bw, bh, mx, my, best); e < best {
					best, bmv, moved = e, [2]int{mx, my}, true
				}
			}
		}
	}
	return best, bmv, zero
}

func fpRow(a *fpAcc, c fpPlane, p, p2 *fpPlane, r, w, h, bd int) {
	y0 := r * fpBlk
	bh := min(fpBlk, h-y0)
	norm := float64(int64(1) << uint(2*(bd-8)))
	mid := int32(128) << uint(bd-8)
	var left [2]int
	for x0 := 0; x0 < w; x0 += fpBlk {
		bw := min(fpBlk, w-x0)
		npx := float64(bw * bh)
		// intra: best of DC/V/H from source neighbours
		var intra int64 = math.MaxInt64
		var dcSum, dcN int32
		if y0 > 0 {
			for x := 0; x < bw; x++ {
				dcSum += c.at(x0+x, y0-1)
			}
			dcN += int32(bw)
		}
		if x0 > 0 {
			for y := 0; y < bh; y++ {
				dcSum += c.at(x0-1, y0+y)
			}
			dcN += int32(bh)
		}
		dc := mid
		if dcN > 0 {
			dc = (dcSum + dcN/2) / dcN
		}
		for mode := 0; mode < 3; mode++ {
			if (mode == 1 && y0 == 0) || (mode == 2 && x0 == 0) {
				continue
			}
			intra = min(intra, fpIntraSSE(c, x0, y0, bw, bh, mode, dc))
		}
		ie := float64(intra) / norm
		pen := 4 * npx
		a.n++
		a.intra += ie
		if ie < npx {
			a.skip++
		}
		coded := ie + pen
		if p == nil {
			a.coded += coded
			a.sr += coded
			continue
		}
		be, mv, _ := fpSearch(c, *p, x0, y0, bw, bh, w, h, left)
		left = mv
		me := float64(be) / norm
		if me < coded {
			if (ie-pen)*9 <= me*10 && ie < 2*pen {
				a.neutral++
			}
			coded = me
			a.inter++
			if mv != [2]int{} {
				a.motion++
				a.mvr += float64(mv[1])
				a.mvc += float64(mv[0])
				a.mvrAbs += math.Abs(float64(mv[1]))
				a.mvcAbs += math.Abs(float64(mv[0]))
			}
		}
		a.coded += coded
		sr := coded
		if p2 != nil {
			ge, _, _ := fpSearch(c, *p2, x0, y0, bw, bh, w, h, [2]int{2 * mv[0], 2 * mv[1]})
			g := float64(ge) / norm
			if g < me && g < coded {
				a.second++
			}
			sr = min(sr, g)
		}
		a.sr += sr
	}
}

// sceneCut reports whether cur starts a new scene (libaom
// test_candidate_kf). future holds the stats following cur (may be empty):
// when present the candidate must also be a viable key frame, i.e. the
// following frames must predict well from it (boost score > 30).
func sceneCut(last, cur *fpStats, future []fpStats) bool {
	if last == nil || cur == nil {
		return false
	}
	var next *fpStats
	if len(future) > 0 {
		next = &future[0]
	}
	if cur.pcntSecondRef >= 0.1 || (next != nil && next.pcntSecondRef >= 0.1) {
		return false
	}
	dd := func(v float64) float64 { return math.Max(v, 1e-6) }
	cand := cur.pcntInter < 0.05
	intra := 1 - cur.pcntInter
	modInter := cur.pcntInter - cur.pcntNeutral
	if !cand && intra > 0.25 && intra > 2*modInter && cur.intraErr/dd(cur.codedErr) < 1.9 {
		cand = math.Abs(last.codedErr-cur.codedErr)/dd(cur.codedErr) > 0.4 ||
			math.Abs(last.intraErr-cur.intraErr)/dd(cur.intraErr) > 0.4 ||
			(next != nil && next.intraErr/dd(next.codedErr) > 3.5)
	}
	if !cand || len(future) == 0 {
		return cand
	}
	decay, boost, old := 1.0, 0.0, 0.0
	i := 0
	for ; i < min(16, len(future)); i++ {
		f := &future[i]
		ii := math.Min(12.5*f.intraErr/dd(f.codedErr), 128)
		if f.pcntInter > 0.85 {
			decay *= f.pcntInter
		} else {
			decay *= (0.85 + f.pcntInter) / 2
		}
		boost += decay * ii
		if f.pcntInter < 0.05 || ii < 1.5 || (f.pcntInter-f.pcntNeutral < 0.2 && ii < 3) || boost-old < 3 || f.intraErr*256 < 200 {
			break
		}
		old = boost
	}
	return boost > 30 && i > 3
}

// fpIntraSSE is the SSE of a DC (mode 0), V (1) or H (2) prediction of a
// first-pass block from its source neighbours.
func fpIntraSSE(c fpPlane, x0, y0, bw, bh, mode int, dc int32) int64 {
	if c.p8 != nil {
		return fpIntraSSEOf(c.p8, c.stride, x0, y0, bw, bh, mode, uint8(dc))
	}
	return fpIntraSSEOf(c.p16, c.stride, x0, y0, bw, bh, mode, uint16(dc))
}

func fpIntraSSEOf[P pixel.Pixel](pix []P, stride, x0, y0, bw, bh, mode int, dc P) int64 {
	var pred [fpBlk * fpBlk]P
	for y := 0; y < bh; y++ {
		row := pred[y*fpBlk : y*fpBlk+bw]
		for x := range row {
			switch mode {
			case 0:
				row[x] = dc
			case 1:
				row[x] = pix[(y0-1)*stride+x0+x]
			default:
				row[x] = pix[(y0+y)*stride+x0-1]
			}
		}
	}
	return encdsp.SSE(pix[y0*stride+x0:], stride, pred[:], fpBlk, bw, bh)
}
