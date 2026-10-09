package encoder

import (
	"os"

	"github.com/taigrr/gav1n/internal/spec"
)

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
// frame is screen content when 16x16 luma blocks with 2..4 distinct values
// cover more than 10% of the picture.
func (fe *frameEnc[P]) detectScreenContent() bool {
	src := &fe.src[0]
	w, h := fe.visW[0], fe.visH[0]
	counts := 0
	for y := 0; y+screenBlk <= h; y += screenBlk {
		for x := 0; x+screenBlk <= w; x += screenBlk {
			n := countColorsUpTo(src.pix[y*src.stride+x:], src.stride, screenColorThresh+1)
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

// setupScreen decides allow_screen_content_tools (per key frame, kept for
// the following frames) and configures the frame for it.
func (fe *frameEnc[P]) setupScreen(fp *frameParams) {
	if fp.frameType == spec.KEY_FRAME {
		switch screenMode {
		case 1:
			fe.screenOn = true
		case -1:
			fe.screenOn = false
		default:
			fe.screenOn = fe.detectScreenContent()
		}
	}
	fp.allowSC = fe.screenOn
	fe.cfg.allowSC = fp.allowSC
	fe.cfg.bitDepth = fe.bitDepth
}
