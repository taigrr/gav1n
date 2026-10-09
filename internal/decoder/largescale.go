package decoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Large scale tile decoding (spec 7.3, Annex D).
//
// With Options.LargeScaleTile set, frames decoded normally become anchor
// frames, a frame header OBU without tile data is taken as the camera frame
// header, and each tile list OBU then decodes its tiles using the anchors as
// the LAST reference and outputs them (see TileListOutput).

// TileListOutput selects how decoded tile lists are output.
type TileListOutput int

const (
	// TileListFrame outputs one frame per tile list OBU, outputW x outputH,
	// with the tiles in raster order (spec 7.3.1). Samples not covered by a
	// decoded tile are zero.
	TileListFrame TileListOutput = iota
	// TileListTiles outputs every decoded tile as its own TileWidth x
	// TileHeight frame, in tile list order (libaom's "YUV1D" layout when the
	// frames are written back to back).
	TileListTiles
)

// maxAnchorFrames is the size of the AnchorFrames array (anchor_frame_idx
// is at most 127).
const maxAnchorFrames = 128

type largeScaleState struct {
	anchors []*frameTask
	// cam holds the camera frame header and a snapshot of the reference
	// slots taken when it was parsed.
	cam *Decoder
	// external is set when the anchors were supplied by SetAnchorFrames;
	// decoded frames are then not collected as anchors.
	external bool
	// multiOut is set when a Decode call emitted several tile outputs
	// (exempting them from the one-frame-per-temporal-unit rule).
	multiOut bool
}

// SetAnchorFrames replaces the anchor frames with frames supplied by the
// application (AnchorFrames[i] = frames[i]). Frames must match the camera
// frame size, bit depth and subsampling. The decoder takes its own
// references; passing nil reverts to collecting decoded frames.
func (d *Decoder) SetAnchorFrames(frames []*Frame) error {
	if len(frames) > maxAnchorFrames {
		return invalidf("%d anchor frames exceed %d", len(frames), maxAnchorFrames)
	}
	d.releaseAnchors()
	d.lst.external = frames != nil
	for _, f := range frames {
		f.Ref()
		t := newTask()
		t.frame = f
		t.publishMI()
		t.publishRows(1 << 30)
		close(t.done)
		d.lst.anchors = append(d.lst.anchors, t)
	}
	return nil
}

func (d *Decoder) releaseAnchors() {
	for _, t := range d.lst.anchors {
		t.release()
	}
	d.lst.anchors = nil
}

func (d *Decoder) releaseCamera() {
	if c := d.lst.cam; c != nil {
		for i := range c.refs {
			c.refs[i].task.release()
		}
		d.lst.cam = nil
	}
}

// ResetLargeScale drops the anchor frames and the camera frame header.
func (d *Decoder) ResetLargeScale() {
	d.releaseAnchors()
	d.releaseCamera()
	d.lst.external = false
}

// lstNoteFrame records a newly started (non show-existing) frame as an
// anchor frame. A decoded frame following tile lists starts a new group.
func (d *Decoder) lstNoteFrame(task *frameTask) {
	if !d.opts.LargeScaleTile || d.lst.external {
		return
	}
	if d.lst.cam != nil {
		d.releaseAnchors()
		d.releaseCamera()
	}
	limit := maxAnchorFrames
	if d.opts.AnchorFrames > 0 {
		limit = min(limit, d.opts.AnchorFrames)
	}
	if len(d.lst.anchors) >= limit {
		return
	}
	task.acquire()
	d.lst.anchors = append(d.lst.anchors, task)
}

// lstIsCameraHeader reports whether the frame header OBU being processed is
// the camera frame header. rest is the data following it in the chunk.
func (d *Decoder) lstIsCameraHeader(rest []byte) bool {
	if !d.opts.LargeScaleTile {
		return false
	}
	if d.opts.AnchorFrames > 0 && !d.lst.external {
		return len(d.lst.anchors) >= d.opts.AnchorFrames
	}
	return !hasTileData(rest)
}

// hasTileData reports whether data holds a tile group OBU before the next
// temporal delimiter or frame (header) OBU.
func hasTileData(data []byte) bool {
	for len(data) > 0 {
		hdr := data[0]
		obuType := int(hdr>>3) & 15
		pos := 1
		if hdr&4 != 0 {
			pos = 2
		}
		if pos > len(data) {
			return false
		}
		size := len(data) - pos
		if hdr&2 != 0 {
			v, n := bitio.ReadLEB128(data[pos:])
			if n == 0 {
				return false
			}
			pos += n
			size = int(v)
		}
		switch obuType {
		case obuTileGroup:
			return true
		case obuTemporalDelimiter, obuFrame, obuFrameHeader, obuTileList:
			return false
		}
		if size < 0 || pos+size > len(data) {
			return false
		}
		data = data[pos+size:]
	}
	return false
}

// parseCameraHeader parses a frame header into a new decoder without side
// effects on d. It returns the header size in bytes (byte aligned).
func (d *Decoder) parseCameraHeader(payload []byte) (*Decoder, int, error) {
	c := &Decoder{opts: d.opts, seq: d.seq, pool: d.pool, refs: d.refs, cdf: new(CDFContext), saved: new(CDFContext)}
	c.opts.Threads = 1
	c.frameNum = d.frameNum
	c.temporalID, c.spatialID = d.temporalID, d.spatialID
	c.fh = FrameHeader{TemporalID: d.temporalID, SpatialID: d.spatialID}
	r := bitio.NewReader(payload)
	if err := c.parseUncompressedHeader(r, &c.fh); err != nil {
		return nil, 0, err
	}
	r.ByteAlign()
	return c, r.Pos() >> 3, nil
}

// lstFrameOBU handles a frame OBU in large scale tile mode. As in libaom, a
// frame OBU carrying no tile data is the camera frame header. It reports
// whether the OBU was consumed.
func (d *Decoder) lstFrameOBU(payload []byte) (bool, error) {
	if !d.opts.LargeScaleTile {
		return false, nil
	}
	if d.opts.AnchorFrames > 0 && !d.lst.external {
		if len(d.lst.anchors) < d.opts.AnchorFrames {
			return false, nil
		}
		return true, d.cameraHeaderOBU(payload)
	}
	c, n, err := d.parseCameraHeader(payload)
	if err != nil || n < len(payload) || c.fh.ShowExistingFrame {
		return false, nil
	}
	return true, d.setCamera(c)
}

// cameraHeaderOBU parses the camera frame header. It does not decode a
// frame, update references or output anything.
func (d *Decoder) cameraHeaderOBU(payload []byte) error {
	c, _, err := d.parseCameraHeader(payload)
	if err != nil {
		return err
	}
	return d.setCamera(c)
}

func (d *Decoder) setCamera(c *Decoder) error {
	fh := &c.fh
	// Conformance requires disable_cdf_update = 1; libaom never adapts CDFs
	// in large scale tile mode regardless, so streams it produces (e.g. by
	// lightfield_encoder) may signal 0.
	fh.DisableCdfUpdate = true
	if fh.ShowExistingFrame || fh.FrameIsIntra {
		return invalidf("camera frame header must be an inter frame")
	}
	if fh.UseSuperres || fh.FrameWidth != fh.MiCols*spec.MI_SIZE || fh.FrameHeight != fh.MiRows*spec.MI_SIZE {
		return invalidf("camera frame size not a multiple of 8 or superres in use")
	}
	for i := range c.refs {
		c.refs[i].task.acquire()
	}
	d.releaseCamera()
	d.lst.cam = c
	return nil
}

// tileListOBU decodes a tile list OBU (spec 5.12, 7.3).
func (d *Decoder) tileListOBU(payload []byte) error {
	if !d.opts.LargeScaleTile {
		return ErrUnsupported
	}
	c := d.lst.cam
	if c == nil {
		return invalidf("tile list OBU without camera frame header")
	}
	if len(payload) < 4 {
		return invalidf("truncated tile list OBU")
	}
	outWTiles := int(payload[0]) + 1
	outHTiles := int(payload[1]) + 1
	tileCount := (int(payload[2])<<8 | int(payload[3])) + 1
	if tileCount > outWTiles*outHTiles {
		return invalidf("tile list has %d tiles for a %dx%d output", tileCount, outWTiles, outHTiles)
	}
	if tileCount > 512 {
		return invalidf("tile list has %d tiles", tileCount)
	}
	type entry struct {
		anchor, row, col int
		data             []byte
	}
	entries := make([]entry, 0, tileCount)
	pos := 4
	for i := 0; i < tileCount; i++ {
		if pos+5 > len(payload) {
			return invalidf("truncated tile list entry")
		}
		e := entry{anchor: int(payload[pos]), row: int(payload[pos+1]), col: int(payload[pos+2])}
		size := (int(payload[pos+3])<<8 | int(payload[pos+4])) + 1
		pos += 5
		if pos+size > len(payload) {
			return invalidf("tile data size %d exceeds tile list", size)
		}
		e.data = payload[pos : pos+size]
		pos += size
		if e.anchor >= len(d.lst.anchors) {
			return invalidf("anchor_frame_idx %d out of range (%d anchors)", e.anchor, len(d.lst.anchors))
		}
		if e.row >= c.fh.TileRows || e.col >= c.fh.TileCols {
			return invalidf("tile %d,%d out of range", e.row, e.col)
		}
		entries = append(entries, e)
	}

	fh := &c.fh
	seq := c.seq
	tileW := (fh.MiColStarts[1] - fh.MiColStarts[0]) * spec.MI_SIZE
	tileH := (fh.MiRowStarts[1] - fh.MiRowStarts[0]) * spec.MI_SIZE
	for _, e := range entries {
		w := (fh.MiColStarts[e.col+1] - fh.MiColStarts[e.col]) * spec.MI_SIZE
		h := (fh.MiRowStarts[e.row+1] - fh.MiRowStarts[e.row]) * spec.MI_SIZE
		if w != tileW || h != tileH {
			return invalidf("large scale tile sizes are not uniform")
		}
	}

	// Wait for the references the camera frame header uses and for the
	// anchor frames.
	if err := c.lstWaitRefs(); err != nil {
		return err
	}
	for _, e := range entries {
		t := d.lst.anchors[e.anchor]
		if err := t.wait(); err != nil {
			return err
		}
		f := t.frame
		if f == nil {
			return invalidf("anchor frame failed to decode")
		}
		if f.Width != fh.UpscaledWidth || f.Height != fh.FrameHeight || f.BitDepth != seq.BitDepth ||
			f.SubX != seq.SubsamplingX || f.SubY != seq.SubsamplingY || f.NumPlanes != seq.NumPlanes {
			return invalidf("anchor frame %d does not match the camera frame", e.anchor)
		}
	}

	if fh.PrimaryRefFrame != spec.PRIMARY_REF_NONE {
		s := fh.RefFrameIdx[fh.PrimaryRefFrame]
		if c.refs[s].cdf == nil {
			return invalidf("primary_ref_frame without saved CDFs")
		}
		*c.cdf = *c.refs[s].cdf
		c.cdf.ResetCounts()
	} else {
		c.cdf.InitNonCoeff()
		c.cdf.InitCoeff(fh.BaseQIdx)
	}
	if err := c.startFrame(); err != nil {
		return err
	}
	defer func() {
		c.cur.Unref()
		c.cur = nil
	}()
	if len(c.tiles) == 0 {
		c.tiles = append(c.tiles, &tileState{cdf: new(CDFContext)})
	}
	ts := c.tiles[0]
	c.prepareTileState(ts)

	last := fh.RefFrameIdx[0]
	saved := c.refs[last]
	defer func() { c.refs[last] = saved }()
	c.refs[last] = refSlot{
		valid:         true,
		upscaledWidth: fh.UpscaledWidth,
		frameWidth:    fh.FrameWidth,
		frameHeight:   fh.FrameHeight,
		renderWidth:   fh.RenderWidth,
		renderHeight:  fh.RenderHeight,
		miCols:        fh.MiCols,
		miRows:        fh.MiRows,
		frameType:     saved.frameType,
		subX:          seq.SubsamplingX,
		subY:          seq.SubsamplingY,
		bitDepth:      seq.BitDepth,
		orderHint:     saved.orderHint,
		gmParams:      saved.gmParams,
		cdf:           saved.cdf,
		mi:            saved.mi,
	}

	var out *Frame
	if d.opts.TileListOutput == TileListFrame {
		out = d.allocFrame(outWTiles*tileW, outHTiles*tileH, seq.BitDepth, seq.SubsamplingX, seq.SubsamplingY, seq.NumPlanes)
		clearFrame(out)
		d.lstFinishFrame(out, fh)
	}
	for i, e := range entries {
		c.refs[last].frame = d.lst.anchors[e.anchor].frame
		if err := c.decodeCameraTile(ts, e.data, e.row, e.col); err != nil {
			if out != nil {
				out.Unref()
			}
			return err
		}
		x0 := fh.MiColStarts[e.col] * spec.MI_SIZE
		y0 := fh.MiRowStarts[e.row] * spec.MI_SIZE
		if out != nil {
			dx := tileW * (i % outWTiles)
			dy := tileH * (i / outWTiles)
			copyTile(out, c.cur, dx, dy, x0, y0, tileW, tileH)
			continue
		}
		tf := d.allocFrame(tileW, tileH, seq.BitDepth, seq.SubsamplingX, seq.SubsamplingY, seq.NumPlanes)
		d.lstFinishFrame(tf, fh)
		copyTile(tf, c.cur, 0, 0, x0, y0, tileW, tileH)
		d.lstEmit(tf)
		d.lst.multiOut = true
	}
	if out != nil {
		d.lstEmit(out)
	}
	return nil
}

// lstWaitRefs waits for the frames behind the camera header's reference
// slots and fills in their frame/cdf/mi (as runFrame does for workers).
func (d *Decoder) lstWaitRefs() error {
	fh := &d.fh
	wait := func(s int) error {
		t := d.refs[s].task
		if t == nil {
			return nil
		}
		if err := t.wait(); err != nil {
			return err
		}
		if t.frame == nil {
			return invalidf("reference frame failed to decode")
		}
		d.refs[s].frame, d.refs[s].cdf, d.refs[s].mi = t.frame, t.cdf, t.mi
		return nil
	}
	for _, s := range fh.RefFrameIdx {
		if err := wait(s); err != nil {
			return err
		}
	}
	if fh.PrimaryRefFrame != spec.PRIMARY_REF_NONE {
		return wait(fh.RefFrameIdx[fh.PrimaryRefFrame])
	}
	return nil
}

// decodeCameraTile is the decode camera tile process (7.3.2).
func (d *Decoder) decodeCameraTile(t *tileState, data []byte, tileRow, tileCol int) error {
	fh := &d.fh
	// Earlier tiles of the list may have been decoded at the same position;
	// start each tile with no mode info written.
	d.cur.MI.alloc(fh.MiRows, fh.MiCols)
	return d.decodeTile(t, data, tileRow*fh.TileCols+tileCol, tileRow, tileCol)
}

func (d *Decoder) lstFinishFrame(f *Frame, fh *FrameHeader) {
	f.RenderW, f.RenderH = f.Width, f.Height
	f.FrameType = fh.FrameType
	f.ShowableFrame = false
	f.FilmGrain = FilmGrainParams{}
}

// lstEmit queues f (holding one reference) as an output frame.
func (d *Decoder) lstEmit(f *Frame) {
	t := newTask()
	t.frame = f
	t.publishMI()
	t.publishRows(1 << 30)
	close(t.done)
	d.pending = append(d.pending, pendingOut{task: t, seq: d.seq})
}

func clearFrame(f *Frame) {
	for p := 0; p < f.NumPlanes; p++ {
		if f.BitDepth == 8 {
			clear(f.Pix8[p])
		} else {
			clear(f.Pix16[p])
		}
	}
}

// copyTile copies the w x h luma region at (sx, sy) of src (and the
// corresponding chroma) to (dx, dy) of dst.
func copyTile(dst, src *Frame, dx, dy, sx, sy, w, h int) {
	if src.BitDepth == 8 {
		copyTileT[uint8](dst, src, dx, dy, sx, sy, w, h)
	} else {
		copyTileT[uint16](dst, src, dx, dy, sx, sy, w, h)
	}
}

func copyTileT[P pixel.Pixel](dst, src *Frame, dx, dy, sx, sy, w, h int) {
	for p := 0; p < src.NumPlanes; p++ {
		subX, subY := 0, 0
		if p > 0 {
			subX, subY = src.SubX, src.SubY
		}
		pw, ph := w>>uint(subX), h>>uint(subY)
		ddx, ddy := dx>>uint(subX), dy>>uint(subY)
		ssx, ssy := sx>>uint(subX), sy>>uint(subY)
		sp, dp := planeData[P](src, p), planeData[P](dst, p)
		ss, ds := src.Stride[p], dst.Stride[p]
		for y := 0; y < ph; y++ {
			copy(dp[(ddy+y)*ds+ddx:(ddy+y)*ds+ddx+pw], sp[(ssy+y)*ss+ssx:(ssy+y)*ss+ssx+pw])
		}
	}
}
