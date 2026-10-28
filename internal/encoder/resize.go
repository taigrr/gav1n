package encoder

import "github.com/taigrr/gav1n/internal/spec"

// resizeState is the frame size controller of ResizeMode.
type resizeState struct {
	rng     uint64
	denom   int // dynamic mode: current denominator (8 = full size)
	avgQ    float64
	nFrames int
}

// resizeDim scales a dimension by 8/denom (libaom av1_calculate_scaled_size).
func resizeDim(v, denom int) int {
	return max((v*8+denom/2)/denom, min(16, v))
}

// planResize chooses the coded (upscaled) frame size.
func (e *Encoder) planResize(fp *frameParams, key bool, d int) {
	c := &e.cfg.ToolConfig
	st := &e.ext.resize
	if c.ResizeMode == 0 || fp.codedLossless || fp.frameType == spec.SWITCH_FRAME {
		return
	}
	denom := 8
	switch c.ResizeMode {
	case 1:
		denom = c.ResizeDenom
		if key {
			denom = c.ResizeKFDenom
		}
	case 2:
		st.rng = st.rng*6364136223846793005 + 1442695040888963407 + uint64(d)
		denom = 8 + int(st.rng>>59)%9
	case 3:
		if st.denom == 0 {
			st.denom = 8
		}
		// libaom-style dynamic resize: step down (8 -> 12 -> 16) while the
		// rate controller runs at a high quantizer, back up when it is low.
		st.avgQ = 0.8*st.avgQ + 0.2*float64(fp.baseQIdx)
		st.nFrames++
		if st.nFrames >= 8 {
			switch {
			case st.avgQ > 200 && st.denom < 16:
				st.denom += 4
				st.nFrames = 0
			case st.avgQ < 120 && st.denom > 8:
				st.denom -= 4
				st.nFrames = 0
			}
		}
		denom = st.denom
	}
	if denom <= 8 {
		return
	}
	w, h := resizeDim(e.cfg.Width, denom), resizeDim(e.cfg.Height, denom)
	if w == e.cfg.Width && h == e.cfg.Height {
		return
	}
	fp.upW, fp.frameH = w, h
	fp.miCols = 2 * ((w + 7) >> 3)
	fp.miRows = 2 * ((h + 7) >> 3)
	fp.sizeOverride = true
}
