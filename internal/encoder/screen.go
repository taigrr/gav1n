package encoder

import "os"

// screenMode overrides the screen content decision: 0 = auto, 1 = force
// on, -1 = off (GAV1N_SCREEN=1/0).
var screenMode = func() int {
	switch os.Getenv("GAV1N_SCREEN") {
	case "1":
		return 1
	case "0":
		return -1
	}
	return 0
}()

const (
	screenBlk         = 16
	screenColorThresh = 4
)

// detectScreenContent mirrors libaom's av1_set_screen_content_options: the
// picture is screen content when 16x16 luma blocks with 2..4 distinct values
// cover more than 10% of it.
func detectScreenContent(pic *Picture, w, h, bitDepth int) bool {
	st := pic.Stride[0]
	counts := 0
	for y := 0; y+screenBlk <= h; y += screenBlk {
		for x := 0; x+screenBlk <= w; x += screenBlk {
			var n int
			if bitDepth == 8 {
				n = countColorsUpTo(pic.Pix8[0][y*st+x:], st, screenColorThresh+1)
			} else {
				n = countColorsUpTo(pic.Pix16[0][y*st+x:], st, screenColorThresh+1)
			}
			if n > 1 && n <= screenColorThresh {
				counts++
			}
		}
	}
	return counts*screenBlk*screenBlk*10 > w*h
}

// countColorsUpTo counts distinct values of a 16x16 block, stopping at limit.
func countColorsUpTo[P interface{ ~uint8 | ~uint16 }](pix []P, stride, limit int) int {
	var seen [8]P
	n := 0
	for i := 0; i < screenBlk; i++ {
		row := pix[i*stride : i*stride+screenBlk]
	next:
		for _, v := range row {
			for k := 0; k < n; k++ {
				if seen[k] == v {
					continue next
				}
			}
			seen[n] = v
			n++
			if n >= limit {
				return n
			}
		}
	}
	return n
}

// decideScreen updates the encoder-level screen content decision on key
// frames and returns allow_screen_content_tools for the frame.
func (e *Encoder) decideScreen(pic *Picture, key bool) bool {
	if key {
		switch screenMode {
		case 1:
			e.screenOn = true
		case -1:
			e.screenOn = false
		default:
			e.screenOn = detectScreenContent(pic, e.cfg.Width, e.cfg.Height, e.cfg.BitDepth)
		}
	}
	return e.screenOn
}

// setupScreen configures the frame for fp.allowSC.
func (fe *frameEnc[P]) setupScreen(fp *frameParams) {
	fe.cfg.allowSC = fp.allowSC
	fe.cfg.bitDepth = fe.bitDepth
	fe.setupIntrabc(fp)
}
