package encoder

import (
	"fmt"
	"os"
	"sort"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// dpbSlot tracks what the encoder stored in each reference slot.
type dpbSlot struct {
	valid   bool
	disp    int  // display index of the frame
	key     bool // key frame (kept as golden)
	pending bool // hidden frame not yet shown
}

type queuedPic struct {
	pic  Picture
	pts  int64
	disp int
}

type gopState struct {
	dpb      [spec.NUM_REF_FRAMES]dpbSlot
	queue    []queuedPic
	nextDisp int
	lastKey  int
	recon    [][3][]uint16
	// TU being assembled (hidden frames precede the next shown frame)
	tu []byte
}

// ReconFrames returns and clears the recorded reconstructions of shown
// frames in display order (Config.KeepRecon).
func (e *Encoder) ReconFrames() [][3][]uint16 {
	r := e.gop.recon
	e.gop.recon = nil
	return r
}

func copyPicture(p *Picture) Picture {
	var c Picture
	c.Stride = p.Stride
	for i := 0; i < 3; i++ {
		if p.Pix8[i] != nil {
			c.Pix8[i] = append([]uint8(nil), p.Pix8[i]...)
		}
		if p.Pix16[i] != nil {
			c.Pix16[i] = append([]uint16(nil), p.Pix16[i]...)
		}
	}
	return c
}

func (e *Encoder) gopSize() int {
	if e.cfg.GopSize > 1 {
		return min(e.cfg.GopSize, 16)
	}
	return 1
}

func (e *Encoder) isKeyDisp(d int) bool {
	if d == 0 {
		return true
	}
	return e.cfg.KeyInt > 0 && (d-e.gop.lastKey) >= e.cfg.KeyInt
}

// Encode encodes pic (presentation timestamp pts) and returns zero or more
// packets. With GopSize > 1 frames are delayed; call Flush at end of stream.
func (e *Encoder) Encode(pic *Picture, pts int64) ([]Packet, error) {
	g := &e.gop
	d := g.nextDisp
	g.nextDisp++
	var out []Packet
	if e.isKeyDisp(d) {
		// close the pending GOP before the key frame
		p, err := e.flushQueue()
		if err != nil {
			return nil, err
		}
		out = append(out, p...)
		g.lastKey = d
		pk, err := e.codeShown(pic, pts, d, true)
		if err != nil {
			return nil, err
		}
		return append(out, pk), nil
	}
	if e.gopSize() <= 1 {
		pk, err := e.codeShown(pic, pts, d, false)
		if err != nil {
			return nil, err
		}
		return []Packet{pk}, nil
	}
	g.queue = append(g.queue, queuedPic{pic: copyPicture(pic), pts: pts, disp: d})
	if len(g.queue) >= e.gopSize() {
		return e.flushQueue()
	}
	return nil, nil
}

// Flush drains delayed packets.
func (e *Encoder) Flush() ([]Packet, error) { return e.flushQueue() }

// EncodeFrame encodes pic as the next frame in low-delay order and returns
// its temporal unit (convenience wrapper used by tests).
func (e *Encoder) EncodeFrame(pic *Picture) ([]byte, error) {
	d := e.gop.nextDisp
	e.gop.nextDisp++
	key := e.isKeyDisp(d)
	if key {
		e.gop.lastKey = d
	}
	pk, err := e.codeShown(pic, int64(d), d, key)
	if err != nil {
		return nil, err
	}
	return pk.Data, nil
}

func (e *Encoder) flushQueue() ([]Packet, error) {
	g := &e.gop
	q := g.queue
	g.queue = nil
	if len(q) == 0 {
		return nil, nil
	}
	var out []Packet
	var err error
	var rec func(lo, hi, layer int)
	rec = func(lo, hi, layer int) {
		if err != nil || lo > hi {
			return
		}
		if hi-lo+1 <= 2 || layer >= 4 {
			for i := lo; i <= hi; i++ {
				var pk Packet
				if pk, err = e.codeShownLayer(&q[i].pic, q[i].pts, q[i].disp, layer+1); err != nil {
					return
				}
				out = append(out, pk)
			}
			return
		}
		mid := (lo + hi) / 2
		if err = e.codeHidden(&q[mid].pic, q[mid].disp, layer); err != nil {
			return
		}
		rec(lo, mid-1, layer+1)
		if err != nil {
			return
		}
		out = append(out, e.showExisting(q[mid].pts, q[mid].disp))
		rec(mid+1, hi, layer+1)
	}
	n := len(q)
	if n == 1 {
		pk, err := e.codeShownLayer(&q[0].pic, q[0].pts, q[0].disp, 1)
		if err != nil {
			return nil, err
		}
		return []Packet{pk}, nil
	}
	// altref: last frame of the GOP, coded hidden first
	if err := e.codeHidden(&q[n-1].pic, q[n-1].disp, 0); err != nil {
		return nil, err
	}
	rec(0, n-2, 1)
	if err != nil {
		return nil, err
	}
	out = append(out, e.showExisting(q[n-1].pts, q[n-1].disp))
	return out, nil
}

func (e *Encoder) codeShown(pic *Picture, pts int64, d int, key bool) (Packet, error) {
	if key {
		return e.codeFrame(pic, pts, d, true, true, 0)
	}
	return e.codeFrame(pic, pts, d, false, true, 1)
}

func (e *Encoder) codeShownLayer(pic *Picture, pts int64, d, layer int) (Packet, error) {
	return e.codeFrame(pic, pts, d, false, true, layer)
}

func (e *Encoder) codeHidden(pic *Picture, d, layer int) error {
	_, err := e.codeFrame(pic, 0, d, false, false, layer)
	return err
}

// layerQ derives the frame qindex for a pyramid layer.
func (e *Encoder) layerQ(key bool, layer int) int {
	q := e.cfg.QIndex
	if q == 0 {
		return 0
	}
	if e.rcQ != nil {
		return e.rcQ(key, layer)
	}
	var d int
	switch {
	case key:
		d = -q / 6
	case e.gopSize() <= 1:
		d = 0
	default:
		d = layerOffsets[min(layer, 4)] * q / 100
	}
	return min(max(q+d, 1), 255)
}

// selectRefs fills ref_frame_idx for a frame at display index d and returns
// the distinct references worth searching.
func (e *Encoder) selectRefs(fp *frameParams, d int) {
	g := &e.gop
	type cand struct{ slot, disp int }
	var past, fut []cand
	golden := -1
	for i, s := range g.dpb {
		if !s.valid {
			continue
		}
		if s.disp < d {
			past = append(past, cand{i, s.disp})
			if s.key && (golden < 0 || s.disp > g.dpb[golden].disp) {
				golden = i
			}
		} else if s.disp > d {
			fut = append(fut, cand{i, s.disp})
		}
	}
	sort.Slice(past, func(a, b int) bool { return past[a].disp > past[b].disp })
	sort.Slice(fut, func(a, b int) bool { return fut[a].disp < fut[b].disp })
	any := past[0].slot
	pick := func(list []cand, i int) int {
		if i < len(list) {
			return list[i].slot
		}
		return -1
	}
	refs := [spec.REFS_PER_FRAME]int{
		pick(past, 0), pick(past, 1), pick(past, 2), golden,
		pick(fut, 0), pick(fut, 1), -1,
	}
	if len(fut) > 0 {
		refs[spec.ALTREF_FRAME-spec.LAST_FRAME] = fut[len(fut)-1].slot
	}
	if refs[spec.GOLDEN_FRAME-spec.LAST_FRAME] < 0 && len(past) > 1 {
		refs[spec.GOLDEN_FRAME-spec.LAST_FRAME] = past[len(past)-1].slot
	}
	fp.activeRefs = fp.activeRefs[:0]
	used := map[int]bool{}
	wanted := []int{spec.LAST_FRAME, spec.BWDREF_FRAME, spec.ALTREF_FRAME, spec.GOLDEN_FRAME, spec.LAST2_FRAME}
	if e.cfg.Speed >= 6 {
		wanted = wanted[:3]
	}
	for _, r := range wanted {
		s := refs[r-spec.LAST_FRAME]
		if s >= 0 && !used[s] {
			used[s] = true
			fp.activeRefs = append(fp.activeRefs, r)
		}
	}
	for i := range refs {
		if refs[i] < 0 {
			refs[i] = any
		}
	}
	fp.refFrameIdx = refs
	for i, sl := range refs {
		fp.refHints[i] = g.dpb[sl].disp & ((1 << uint(e.seq.orderHintBits)) - 1)
	}
	fp.referenceSel = len(past) > 0 && len(fut) > 0
}

// pickRefreshSlot chooses the DPB slot a new reference frame overwrites.
func (e *Encoder) pickRefreshSlot(d int) int {
	g := &e.gop
	best := -1
	for i, s := range g.dpb {
		if !s.valid {
			return i
		}
	}
	// keep pending frames, the newest key frame and the two newest past
	// frames; evict the oldest remaining.
	newestKey := -1
	for i, s := range g.dpb {
		if s.key && (newestKey < 0 || s.disp > g.dpb[newestKey].disp) {
			newestKey = i
		}
	}
	type c struct{ slot, disp int }
	var cs []c
	for i, s := range g.dpb {
		if s.pending || i == newestKey {
			continue
		}
		cs = append(cs, c{i, s.disp})
	}
	sort.Slice(cs, func(a, b int) bool { return cs[a].disp < cs[b].disp })
	if len(cs) > 0 {
		best = cs[0].slot
	}
	if best < 0 {
		best = 0
	}
	return best
}

func (e *Encoder) baseFrameParams(d int) *frameParams {
	fp := &frameParams{
		showFrame:     true,
		txModeSelect:  true,
		tileColsLog2:  e.cfg.TileColsLog2,
		tileRowsLog2:  e.cfg.TileRowsLog2,
		tileSizeBytes: 4,
		orderHint:     d & ((1 << uint(e.seq.orderHintBits)) - 1),
		interpFilter:  spec.EIGHTTAP,
	}
	fp.miCols = 2 * ((e.cfg.Width + 7) >> 3)
	fp.miRows = 2 * ((e.cfg.Height + 7) >> 3)
	return fp
}

func (e *Encoder) codeFrame(pic *Picture, pts int64, d int, key, show bool, layer int) (Packet, error) {
	g := &e.gop
	fp := e.baseFrameParams(d)
	fp.showFrame = show
	kind := rcInter
	switch {
	case key:
		kind = rcKey
	case !show && layer == 0:
		kind = rcAltref
	case show && e.gopSize() > 1 && layer >= 2:
		kind = rcLeaf
	}
	if e.gopSize() <= 1 && !key {
		layer = 1
	}
	if e.rc != nil {
		fp.baseQIdx = e.rc.frameQ(kind, layer, 0)
	} else {
		fp.baseQIdx = e.layerQ(key, layer)
	}
	fp.codedLossless = fp.baseQIdx == 0 && e.cfg.QIndex == 0
	if fp.baseQIdx == 0 && !fp.codedLossless {
		fp.baseQIdx = 1
	}
	if key {
		fp.frameType = spec.KEY_FRAME
		fp.frameIsIntra = true
		fp.errorRes = true
		fp.primaryRef = spec.PRIMARY_REF_NONE
		fp.refreshFlags = allFrames
	} else {
		fp.frameType = spec.INTER_FRAME
		fp.errorRes = false
		fp.primaryRef = 0
		fp.highPrecMv = fp.baseQIdx < 128
		fp.useRefMvs = e.seq.refFrameMvs
		e.selectRefs(fp, d)
		if !show {
			fp.showable = true
		}
		slot := e.pickRefreshSlot(d)
		fp.refreshFlags = 1 << uint(slot)
	}
	payload, err := e.core.encode(pic, fp)
	if err != nil {
		return Packet{}, err
	}
	if e.rc != nil {
		e.rc.update(kind, fp.baseQIdx, len(payload))
	}
	// DPB bookkeeping
	for i := 0; i < spec.NUM_REF_FRAMES; i++ {
		if fp.refreshFlags&(1<<uint(i)) != 0 {
			g.dpb[i] = dpbSlot{valid: true, disp: d, key: key, pending: !show}
		}
	}
	if key {
		g.tu = writeOBU(g.tu[:0], obuTemporalDelimiter, nil)
		g.tu = append(g.tu, e.SequenceHeader()...)
	} else if len(g.tu) == 0 {
		g.tu = writeOBU(g.tu, obuTemporalDelimiter, nil)
	}
	g.tu = writeOBU(g.tu, obuFrame, payload)
	e.frameNum++
	if !show {
		return Packet{}, nil
	}
	if e.cfg.KeepRecon {
		var r [3][]uint16
		for p := 0; p < e.seq.numPlanes; p++ {
			r[p], _, _ = e.core.reconPlane(p)
		}
		g.recon = append(g.recon, r)
	}
	pk := Packet{Data: g.tu, PTS: pts, Keyframe: key}
	g.tu = nil
	return pk, nil
}

// showExisting emits a show_existing_frame for the hidden frame at disp.
func (e *Encoder) showExisting(pts int64, d int) Packet {
	g := &e.gop
	slot := -1
	for i, s := range g.dpb {
		if s.valid && s.disp == d {
			slot = i
		}
	}
	g.dpb[slot].pending = false
	w := bitio.NewWriter()
	w.Bit(1) // show_existing_frame
	w.F(slot, 3)
	w.TrailingBits()
	if len(g.tu) == 0 {
		g.tu = writeOBU(g.tu, obuTemporalDelimiter, nil)
	}
	g.tu = writeOBU(g.tu, obuFrameHeader, w.Bytes())
	if e.cfg.KeepRecon {
		var r [3][]uint16
		for p := 0; p < e.seq.numPlanes; p++ {
			r[p] = e.core.slotPlane(slot, p)
		}
		g.recon = append(g.recon, r)
	}
	pk := Packet{Data: g.tu, PTS: pts}
	g.tu = nil
	return pk
}

var layerOffsets = func() [5]int {
	o := [5]int{-30, -15, -5, 5, 10}
	if v := os.Getenv("GAV1N_LAYERQ"); v != "" {
		fmt.Sscanf(v, "%d,%d,%d,%d,%d", &o[0], &o[1], &o[2], &o[3], &o[4])
	}
	return o
}()
