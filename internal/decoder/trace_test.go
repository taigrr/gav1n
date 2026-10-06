package decoder

import (
	"fmt"
	"github.com/taigrr/gav1n/internal/entropy"
	"os"
	"runtime"
	"strings"
)

func init() {
	if os.Getenv("GAV1N_TRACE") != "" || os.Getenv("GAV1N_SYMTRACE") != "" {
		traceBlock = func(t *tileState) {
			if symFile != nil {
				fmt.Fprintf(symFile, "B f=%d r=%d c=%d sz=%d\n", t.d.frameNum, t.b.miRow, t.b.miCol, t.b.miSize)
			}
			b := &t.b
			fmt.Printf("frame=%d blk r=%d c=%d sz=%d skip=%v sm=%v inter=%v ref=%v ymode=%d uv=%d mv=%v mm=%d ct=%d if=%v tx=%d nmv=%d stack=%v ii=%v\n",
				t.d.frameNum, b.miRow, b.miCol, b.miSize, b.skip, b.skipMode, b.isInter, b.refFrame, b.yMode, b.uvMode, b.mv, b.motionMode, b.compoundType, b.interpFilter, b.txSize, b.numMvFound, b.refStackMv[:b.numMvFound], b.interintra)
		}
	}
}

var symFile *os.File

func init() {
	if p := os.Getenv("GAV1N_SYMTRACE"); p != "" {
		f, _ := os.Create(p)
		symFile = f
		entropy.Trace = func(v int, rng uint32, c0 int) {
			pc := make([]uintptr, 8)
			n := runtime.Callers(3, pc)
			fr := runtime.CallersFrames(pc[:n])
			name := ""
			for {
				x, more := fr.Next()
				if !strings.Contains(x.Function, "entropy") && !strings.HasSuffix(x.Function, ".sym") && !strings.HasSuffix(x.Function, ".lit") {
					name = fmt.Sprintf("%s:%d", x.Function[strings.LastIndex(x.Function, ".")+1:], x.Line)
					break
				}
				if !more {
					break
				}
			}
			if c0 >= 0 {
				fmt.Fprintf(f, "S %d %d c%d %s\n", v, rng, c0, name)
			} else {
				fmt.Fprintf(f, "S %d %d %s\n", v, rng, name)
			}
		}
	}
}

func init() {
	if os.Getenv("GAV1N_HDRTRACE") != "" {
		traceHeader = func(d *Decoder) {
			fh := &d.fh
			fmt.Printf("HDR n=%d type=%d show=%v showex=%v err=%v prim=%d refidx=%v refresh=%08b oh=%d disCdf=%v disEnd=%v tiles=%dx%d ctxid=%d q=%d refsel=%v skipmode=%v seg=%v upd=%v temp=%v dq=%v dlf=%v\n",
				d.frameNum, fh.FrameType, fh.ShowFrame, fh.ShowExistingFrame, fh.ErrorResilientMode, fh.PrimaryRefFrame, fh.RefFrameIdx, fh.RefreshFrameFlags, fh.OrderHint, fh.DisableCdfUpdate, fh.DisableFrameEndUpdateCdf, fh.TileCols, fh.TileRows, fh.ContextUpdateTileID, fh.BaseQIdx, fh.ReferenceSelect, fh.SkipModePresent, fh.SegmentationEnabled, fh.SegmentationUpdateMap, fh.SegmentationTemporalUpdate, fh.DeltaQPresent, fh.DeltaLfPresent)
		}
	}
}
