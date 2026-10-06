package decoder

import (
	"errors"
	"runtime"
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/fg"
	"github.com/taigrr/gav1n/internal/spec"
)

func toFGParams(g *FilmGrainParams) *fg.Params {
	p := &fg.Params{
		GrainSeed:             uint16(g.GrainSeed),
		NumYPoints:            min(g.NumYPoints, 14),
		ChromaScalingFromLuma: g.ChromaScalingFromLuma,
		NumCbPoints:           min(g.NumCbPoints, 10),
		NumCrPoints:           min(g.NumCrPoints, 10),
		GrainScalingMinus8:    g.GrainScalingMinus8,
		ArCoeffLag:            g.ArCoeffLag,
		ArCoeffShiftMinus6:    g.ArCoeffShiftMinus6,
		GrainScaleShift:       g.GrainScaleShift,
		CbMult:                g.CbMult,
		CbLumaMult:            g.CbLumaMult,
		CbOffset:              g.CbOffset,
		CrMult:                g.CrMult,
		CrLumaMult:            g.CrLumaMult,
		CrOffset:              g.CrOffset,
		OverlapFlag:           g.OverlapFlag,
		ClipToRestrictedRange: g.ClipToRestrictedRange,
	}
	for i := range p.PointYValue {
		p.PointYValue[i], p.PointYScaling[i] = uint8(g.PointYValue[i]), uint8(g.PointYScaling[i])
	}
	for i := range p.PointCbValue {
		p.PointCbValue[i], p.PointCbScaling[i] = uint8(g.PointCbValue[i]), uint8(g.PointCbScaling[i])
		p.PointCrValue[i], p.PointCrScaling[i] = uint8(g.PointCrValue[i]), uint8(g.PointCrScaling[i])
	}
	for i := range p.ArCoeffsYPlus128 {
		p.ArCoeffsYPlus128[i] = uint8(g.ArCoeffsYPlus128[i])
	}
	for i := range p.ArCoeffsCbPlus128 {
		p.ArCoeffsCbPlus128[i] = uint8(g.ArCoeffsCbPlus128[i])
		p.ArCoeffsCrPlus128[i] = uint8(g.ArCoeffsCrPlus128[i])
	}
	return p
}

// ApplyFilmGrain returns out.Frame with film grain synthesis (7.18.3)
// applied as a new frame. If grain is not enabled the frame is returned
// unchanged.
func ApplyFilmGrain(out Output) (*Frame, error) {
	f := out.Frame
	if f == nil {
		return nil, errors.New("decoder: nil output frame")
	}
	if !out.ApplyGrain || !out.FilmGrain.ApplyGrain {
		return f, nil
	}
	if out.Seq == nil {
		return nil, errors.New("decoder: film grain requires a sequence header")
	}
	seq := out.Seq
	if seq.BitDepth != f.BitDepth {
		return nil, errors.New("decoder: frame/sequence bit depth mismatch")
	}
	p := toFGParams(&out.FilmGrain)
	mono := seq.MonoChrome || f.NumPlanes == 1
	mcID := seq.MatrixCoefficients == spec.MC_IDENTITY
	dst := newFrame(f.Width, f.Height, f.BitDepth, f.SubX, f.SubY, f.NumPlanes)
	dst.RenderW, dst.RenderH = f.RenderW, f.RenderH
	dst.FrameType, dst.ShowableFrame, dst.FilmGrain = f.FrameType, f.ShowableFrame, f.FilmGrain
	subX, subY := seq.SubsamplingX, seq.SubsamplingY
	syn := new(fg.Synth)
	syn.Init(p, f.Width, f.Height, subX, subY, f.BitDepth, mono, mcID)
	n := syn.NumStripes()
	workers := max(1, min(runtime.GOMAXPROCS(0), n))
	per := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for ln := 0; ln < n; ln += per {
		wg.Add(1)
		go func(a, b int) {
			defer wg.Done()
			var sc fg.StripeScratch
			if f.BitDepth == 8 {
				fg.ApplyStripes(syn, &sc, dst.Pix8[0], dst.Stride[0], dst.Pix8[1], dst.Pix8[2], dst.Stride[1],
					f.Pix8[0], f.Stride[0], f.Pix8[1], f.Pix8[2], f.Stride[1], a, b)
			} else {
				fg.ApplyStripes(syn, &sc, dst.Pix16[0], dst.Stride[0], dst.Pix16[1], dst.Pix16[2], dst.Stride[1],
					f.Pix16[0], f.Stride[0], f.Pix16[1], f.Pix16[2], f.Stride[1], a, b)
			}
		}(ln, min(ln+per, n))
	}
	wg.Wait()
	return dst, nil
}
