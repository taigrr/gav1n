package encoder

import (
	"os"

	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/spec"
)

func envOff(name string) bool { return os.Getenv(name) == "0" }

// overlappedMC applies overlapped block motion compensation (7.11.3.10) to
// the w x h prediction of plane of the block at (miRow, miCol).
func (fe *frameEnc[P]) overlappedMC(plane, miRow, miCol, miSize, w, h int) {
	subX, subY := fe.planeSub(plane)
	rnd := mc.RoundingVars(fe.bitDepth, false)
	dstp := &fe.rec[plane]
	g := &fe.grid
	predictOverlap := func(candRow, candCol, x4, y4, predW, predH, pass int, mask []uint8) {
		cand := g.at(candRow, candCol)
		m := cand.mv[0]
		_, ref, refStride, lastX, lastY := fe.refPlane(int(cand.refFrame[0]), plane)
		predX := (x4 * 4) >> uint(subX)
		predY := (y4 * 4) >> uint(subY)
		sx, sy, stepX, stepY := mc.ScaleMV(predX, predY, int(m[0]), int(m[1]), subX, subY, fe.seq.width, fe.seq.height, fe.seq.width, fe.seq.height)
		mc.BlockInterPred(fe.mt.obmcPred[:], predW, ref, refStride, lastX, lastY, sx, sy, stepX, stepY, predW, predH,
			int(cand.interp[1]), int(cand.interp[0]), rnd)
		mc.Put(fe.mt.obmcPix[:], predW, fe.mt.obmcPred[:], predW, predW, predH, fe.bitDepth)
		mc.OverlapBlend(dstp.pix[predY*dstp.stride+predX:], dstp.stride, fe.mt.obmcPix[:], predW, predW, predH, mask, pass)
	}
	bw4 := int(spec.Num_4x4_Blocks_Wide[miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[miSize])
	if g.inside(miRow-1, miCol) && int(spec.Subsampled_Size[miSize][subX][subY]) >= spec.BLOCK_8X8 {
		x4 := miCol
		nCount := 0
		nLimit := min(4, int(spec.Mi_Width_Log2[miSize]))
		for nCount < nLimit && x4 < min(fe.miCols, miCol+bw4) {
			candRow, candCol := miRow-1, x4|1
			cand := g.at(candRow, candCol)
			step4 := clampI(int(spec.Num_4x4_Blocks_Wide[cand.miSize]), 2, 16)
			if cand.refFrame[0] > spec.INTRA_FRAME {
				nCount++
				predW := min(w, (step4*spec.MI_SIZE)>>uint(subX))
				predH := min(h>>1, 32>>uint(subY))
				predictOverlap(candRow, candCol, x4, miRow, predW, predH, 0, mc.ObmcMask(predH))
			}
			x4 += step4
		}
	}
	if g.inside(miRow, miCol-1) {
		y4 := miRow
		nCount := 0
		nLimit := min(4, int(spec.Mi_Height_Log2[miSize]))
		for nCount < nLimit && y4 < min(fe.miRows, miRow+bh4) {
			candRow, candCol := y4|1, miCol-1
			cand := g.at(candRow, candCol)
			step4 := clampI(int(spec.Num_4x4_Blocks_High[cand.miSize]), 2, 16)
			if cand.refFrame[0] > spec.INTRA_FRAME {
				nCount++
				predW := min(w>>1, 32>>uint(subX))
				predH := min(h, (step4*spec.MI_SIZE)>>uint(subY))
				predictOverlap(candRow, candCol, miCol, y4, predW, predH, 1, mc.ObmcMask(predW))
			}
			y4 += step4
		}
	}
}
