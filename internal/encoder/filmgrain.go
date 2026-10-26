package encoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/dsp/fg"
	"github.com/taigrr/gav1n/internal/spec"
)

// grainState tracks film grain parameters across frames.
type grainState struct {
	table  []grainEntry
	byDisp map[int]*fg.Params
	slot   [spec.NUM_REF_FRAMES]*fg.Params
	last   *fg.Params
	seed   uint16
}

// writeFilmGrain writes film_grain_params().
func (f *frameParams) writeFilmGrain(w *bitio.Writer, s *seqParams) {
	if !s.filmGrain || (!f.showFrame && !f.showable) {
		return
	}
	g := f.grain
	if g == nil {
		w.Bit(0)
		return
	}
	w.Bit(1)
	w.F(int(g.GrainSeed), 16)
	if f.frameType == spec.INTER_FRAME {
		w.Bool(f.updateGrain)
		if !f.updateGrain {
			w.F(f.grainRefIdx, 3)
			return
		}
	}
	w.F(g.NumYPoints, 4)
	for i := 0; i < g.NumYPoints; i++ {
		w.F(int(g.PointYValue[i]), 8)
		w.F(int(g.PointYScaling[i]), 8)
	}
	if !s.mono {
		w.Bool(g.ChromaScalingFromLuma)
	}
	if !(s.mono || g.ChromaScalingFromLuma || (s.subX == 1 && s.subY == 1 && g.NumYPoints == 0)) {
		w.F(g.NumCbPoints, 4)
		for i := 0; i < g.NumCbPoints; i++ {
			w.F(int(g.PointCbValue[i]), 8)
			w.F(int(g.PointCbScaling[i]), 8)
		}
		w.F(g.NumCrPoints, 4)
		for i := 0; i < g.NumCrPoints; i++ {
			w.F(int(g.PointCrValue[i]), 8)
			w.F(int(g.PointCrScaling[i]), 8)
		}
	}
	w.F(g.GrainScalingMinus8, 2)
	w.F(g.ArCoeffLag, 2)
	numPosLuma := 2 * g.ArCoeffLag * (g.ArCoeffLag + 1)
	numPosChroma := numPosLuma
	if g.NumYPoints > 0 {
		numPosChroma++
		for i := 0; i < numPosLuma; i++ {
			w.F(int(g.ArCoeffsYPlus128[i]), 8)
		}
	}
	if g.ChromaScalingFromLuma || g.NumCbPoints > 0 {
		for i := 0; i < numPosChroma; i++ {
			w.F(int(g.ArCoeffsCbPlus128[i]), 8)
		}
	}
	if g.ChromaScalingFromLuma || g.NumCrPoints > 0 {
		for i := 0; i < numPosChroma; i++ {
			w.F(int(g.ArCoeffsCrPlus128[i]), 8)
		}
	}
	w.F(g.ArCoeffShiftMinus6, 2)
	w.F(g.GrainScaleShift, 2)
	if g.NumCbPoints > 0 {
		w.F(g.CbMult, 8)
		w.F(g.CbLumaMult, 8)
		w.F(g.CbOffset, 9)
	}
	if g.NumCrPoints > 0 {
		w.F(g.CrMult, 8)
		w.F(g.CrLumaMult, 8)
		w.F(g.CrOffset, 9)
	}
	w.Bool(g.OverlapFlag)
	w.Bool(g.ClipToRestrictedRange)
}

func sameGrain(a, b *fg.Params) bool {
	x, y := *a, *b
	x.GrainSeed, y.GrainSeed = 0, 0
	return x == y
}

// closeGrain reports whether b differs from a only by estimation noise.
func closeGrain(a, b *fg.Params) bool {
	if a.NumYPoints != b.NumYPoints || a.NumCbPoints != b.NumCbPoints || a.NumCrPoints != b.NumCrPoints ||
		a.GrainScalingMinus8 != b.GrainScalingMinus8 || a.ArCoeffShiftMinus6 != b.ArCoeffShiftMinus6 {
		return false
	}
	near := func(x, y uint8, t int) bool { return abs(int(x)-int(y)) <= t }
	for i := 0; i < a.NumYPoints; i++ {
		if !near(a.PointYValue[i], b.PointYValue[i], 0) || !near(a.PointYScaling[i], b.PointYScaling[i], 3) {
			return false
		}
	}
	for i := 0; i < a.NumCbPoints; i++ {
		if !near(a.PointCbValue[i], b.PointCbValue[i], 0) || !near(a.PointCbScaling[i], b.PointCbScaling[i], 3) {
			return false
		}
	}
	for i := 0; i < a.NumCrPoints; i++ {
		if !near(a.PointCrValue[i], b.PointCrValue[i], 0) || !near(a.PointCrScaling[i], b.PointCrScaling[i], 3) {
			return false
		}
	}
	for i := range a.ArCoeffsYPlus128 {
		if !near(a.ArCoeffsYPlus128[i], b.ArCoeffsYPlus128[i], 4) {
			return false
		}
	}
	for i := range a.ArCoeffsCbPlus128 {
		if !near(a.ArCoeffsCbPlus128[i], b.ArCoeffsCbPlus128[i], 4) || !near(a.ArCoeffsCrPlus128[i], b.ArCoeffsCrPlus128[i], 4) {
			return false
		}
	}
	return true
}

// setFrameGrain chooses the grain parameters of a planned frame and
// records the parameters stored in the refreshed slots.
func (e *Encoder) setFrameGrain(fp *frameParams, d int) {
	if !e.seq.filmGrain {
		return
	}
	g := &e.ext.grain
	var p *fg.Params
	if fp.showFrame || fp.showable {
		p = g.byDisp[d]
	}
	if p != nil {
		if g.last != nil && (sameGrain(g.last, p) || (g.table == nil && closeGrain(g.last, p))) {
			p = g.last
		}
		g.last = p
		q := *p
		if g.seed == 0 {
			g.seed = p.GrainSeed
			if g.seed == 0 {
				g.seed = 7391
			}
		} else {
			g.seed += 3381
			if g.seed == 0 {
				g.seed = 7391
			}
		}
		q.GrainSeed = g.seed
		fp.grain = &q
		fp.updateGrain = true
		if fp.frameType == spec.INTER_FRAME {
			for _, j := range fp.refFrameIdx {
				if s := g.slot[j]; s != nil && sameGrain(s, &q) {
					fp.updateGrain = false
					fp.grainRefIdx = j
					break
				}
			}
		}
	}
	for i := 0; i < spec.NUM_REF_FRAMES; i++ {
		if fp.refreshFlags&(1<<uint(i)) != 0 {
			g.slot[i] = fp.grain
		}
	}
	for k := range g.byDisp {
		if k < d-64 {
			delete(g.byDisp, k)
		}
	}
}
