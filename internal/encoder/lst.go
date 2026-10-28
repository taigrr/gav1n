package encoder

import (
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

const obuTileList = 8

// LargeScaleTileOutput is the result of EncodeLargeScaleTile.
type LargeScaleTileOutput struct {
	// TUs are the temporal units: one per anchor frame, then one per
	// camera frame (the first also carries the camera frame header) with a
	// tile list OBU holding every tile of that camera frame.
	TUs [][]byte
	// CameraRecon is the reconstruction of each camera frame as a large
	// scale tile decoder outputs it (no in-loop filtering), per plane.
	CameraRecon [][3][]uint16
}

// EncodeLargeScaleTile encodes a large scale tile stream (spec 7.3,
// Annex D). Anchor frames are coded as key frames. Each camera frame i is
// coded as an inter frame predicted only from anchors[anchorOf[i]]
// (through LAST), with CDF adaptation, in-loop filters, motion field
// projection and compound prediction off, so that every one of its tiles
// decodes with the shared camera frame header against any anchor slot.
// All camera frames are coded with identical frame headers. The frame
// size must be a multiple of 8 and divide into uniform tiles
// (TileColsLog2 / TileRowsLog2).
func (e *Encoder) EncodeLargeScaleTile(anchors, cameras []*Picture, anchorOf []int) (*LargeScaleTileOutput, error) {
	cfg := &e.cfg
	if len(anchors) == 0 || len(anchors) > 128 || len(anchorOf) != len(cameras) {
		return nil, fmt.Errorf("%w: %d anchors, %d cameras, %d anchor indices", ErrConfig, len(anchors), len(cameras), len(anchorOf))
	}
	if cfg.Width%8 != 0 || cfg.Height%8 != 0 || cfg.QIndex == 0 || e.rc != nil || e.gopSize() > 1 || e.svc.active() {
		return nil, fmt.Errorf("%w: large scale tile needs a multiple-of-8 size, constant q > 0 and low delay", ErrConfig)
	}
	if e.gop.nextDisp != 0 {
		return nil, fmt.Errorf("%w: large scale tile encoding must start a new stream", ErrConfig)
	}
	out := &LargeScaleTileOutput{}
	refs := make([]any, len(anchors))
	hints := make([]int, len(anchors))
	mask := (1 << uint(e.seq.orderHintBits)) - 1
	for i, pic := range anchors {
		d := e.gop.nextDisp
		e.gop.nextDisp++
		e.gop.lastKey = d
		pic = e.preprocess(pic, d, int64(d))
		j := e.planFrame(pic, int64(d), d, true, true, 0)
		e.runJob(e.core, j)
		pk, err := e.assembleJob(j)
		if err != nil {
			return nil, err
		}
		out.TUs = append(out.TUs, pk.Data)
		refs[i], hints[i] = j.fp.outRef, d&mask
	}
	camHint := e.gop.nextDisp & mask
	var header []byte
	for i, pic := range cameras {
		a := anchorOf[i]
		if a < 0 || a >= len(anchors) {
			return nil, fmt.Errorf("%w: anchor index %d", ErrConfig, a)
		}
		d := e.gop.nextDisp
		e.gop.nextDisp++
		pic = e.preprocess(pic, d, int64(d))
		dpb, dpbRefs := e.gop.dpb, e.dpbRefs
		j := e.planFrame(pic, int64(d), d, false, true, 1)
		e.gop.dpb, e.dpbRefs = dpb, dpbRefs
		fp := j.fp
		fp.lst = true
		fp.orderHint = camHint
		fp.baseQIdx = cfg.QIndex
		fp.highPrecMv = fp.baseQIdx < 128
		fp.primaryRef = spec.PRIMARY_REF_NONE
		fp.disableCDFUpd = true
		fp.useRefMvs = false
		fp.referenceSel = false
		fp.skipModePres = false
		fp.allowSC = false
		fp.allowIntrabc = false
		fp.refreshFlags = 0
		fp.outRef = nil
		fp.aqp = aqPlan{}
		fp.grain = nil
		fp.superresDenom = 0
		fp.lambdaPct = 0
		for k := range fp.refPics {
			fp.refPics[k] = refs[a]
		}
		for k := range fp.refFrameIdx {
			fp.refFrameIdx[k] = 0
			fp.refHints[k] = hints[a]
		}
		fp.activeRefs = append(fp.activeRefs[:0], spec.LAST_FRAME)
		e.runJob(e.core, j)
		if j.err != nil {
			return nil, j.err
		}
		w := bitio.NewWriter()
		fp.writeHeader(w, &e.seq)
		w.TrailingBits()
		h := w.Bytes()
		if header == nil {
			header = append([]byte(nil), h...)
			if err := checkUniformTiles(fp); err != nil {
				return nil, err
			}
		} else if string(h) != string(header) {
			return nil, fmt.Errorf("encoder: camera frame %d header differs from the camera frame header", i)
		}
		list, err := tileListOBU(fp, a)
		if err != nil {
			return nil, err
		}
		tu := writeOBU(nil, obuTemporalDelimiter, nil)
		if i == 0 {
			tu = writeOBU(tu, obuFrameHeader, header)
		}
		out.TUs = append(out.TUs, writeOBU(tu, obuTileList, list))
		var rec [3][]uint16
		for p := 0; p < e.seq.numPlanes; p++ {
			rec[p], _, _ = e.core.reconPlane(p)
		}
		out.CameraRecon = append(out.CameraRecon, rec)
		e.frameNum++
	}
	return out, nil
}

func checkUniformTiles(fp *frameParams) error {
	for i := 1; i < fp.tileCols; i++ {
		if fp.miColStarts[i+1]-fp.miColStarts[i] != fp.miColStarts[1]-fp.miColStarts[0] {
			return fmt.Errorf("%w: large scale tile needs uniform tile columns", ErrConfig)
		}
	}
	for i := 1; i < fp.tileRows; i++ {
		if fp.miRowStarts[i+1]-fp.miRowStarts[i] != fp.miRowStarts[1]-fp.miRowStarts[0] {
			return fmt.Errorf("%w: large scale tile needs uniform tile rows", ErrConfig)
		}
	}
	return nil
}

// tileListOBU builds a tile list (spec 5.12) of every tile of a camera
// frame in raster order, predicted from anchor frame a.
func tileListOBU(fp *frameParams, a int) ([]byte, error) {
	n := fp.tileCols * fp.tileRows
	if n > 512 || len(fp.lstTiles) != n {
		return nil, fmt.Errorf("%w: %d tiles in a tile list", ErrConfig, n)
	}
	b := []byte{byte(fp.tileCols - 1), byte(fp.tileRows - 1), byte((n - 1) >> 8), byte(n - 1)}
	for k, t := range fp.lstTiles {
		if len(t) == 0 || len(t) > 1<<16 {
			return nil, fmt.Errorf("encoder: tile of %d bytes does not fit a tile list entry", len(t))
		}
		sz := len(t) - 1
		b = append(b, byte(a), byte(k/fp.tileCols), byte(k%fp.tileCols), byte(sz>>8), byte(sz))
		b = append(b, t...)
	}
	return b, nil
}
