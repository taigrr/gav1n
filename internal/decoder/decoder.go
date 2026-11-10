package decoder

import (
	"errors"
	"fmt"
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
	"reflect"
	"sync"
)

// Frame is a decoded picture plus the per-frame side information that is
// stored with references.
type Frame struct {
	Width, Height    int // FrameWidth/UpscaledWidth after upscaling
	BitDepth         int
	SubX, SubY       int
	NumPlanes        int
	Pix8             [3][]uint8
	Pix16            [3][]uint16
	Stride           [3]int
	PW, PH           [3]int // plane allocated (padded) dims
	MI               FrameMI
	RenderW, RenderH int
	FrameType        int
	ShowableFrame    bool
	FilmGrain        FilmGrainParams
	refs             int32
	pool             *framePool
}

func newFrame(w, h, bitDepth, subX, subY, numPlanes int) *Frame {
	f := &Frame{Width: w, Height: h, BitDepth: bitDepth, SubX: subX, SubY: subY, NumPlanes: numPlanes}
	for p := 0; p < numPlanes; p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = (w+subX)>>subX, (h+subY)>>subY
		}
		// round up to 8-aligned coded size plus margin for block overhang
		aw := (pw + 127 + 64) &^ 63
		ah := (ph + 127 + 64) &^ 63
		f.PW[p], f.PH[p], f.Stride[p] = pw, ph, aw
		if bitDepth == 8 {
			f.Pix8[p] = make([]uint8, aw*ah)
		} else {
			f.Pix16[p] = make([]uint16, aw*ah)
		}
	}
	return f
}

// Output is a frame ready to be returned to the caller.
type Output struct {
	Frame      *Frame
	FilmGrain  FilmGrainParams
	ApplyGrain bool
	Seq        *SequenceHeader
	// Metadata holds the metadata OBU payloads (metadata_obu(), with
	// trailing bits) of the temporal unit that output this frame.
	Metadata [][]byte
	// PTS is the presentation time of that temporal unit (SetPTS).
	PTS int64
}

// Options configure a Decoder.
type Options struct {
	OperatingPoint int
	AllLayers      bool
	// Threads limits worker goroutines (0 = GOMAXPROCS).
	Threads int
	// MaxPixels rejects sequences whose max_frame_width * max_frame_height
	// exceeds it (ErrUnsupported), bounding memory on untrusted input
	// (0 = no limit).
	MaxPixels int
	// FrameThreads limits frames decoded concurrently (0 = 8).
	FrameThreads int
	// SkipFilters disables in-loop filters for debugging (bit 0 deblock,
	// bit 1 cdef, bit 2 restoration). Output is then non-conformant.
	SkipFilters int
	// ParseOnly skips reconstruction (benchmarking the entropy decoding
	// critical path); output frames contain garbage.
	ParseOnly bool

	// LargeScaleTile enables decoding of tile list OBUs (spec 7.3): decoded
	// frames become anchor frames, a frame header OBU without tile data is
	// the camera frame header, and each tile list OBU produces output.
	LargeScaleTile bool
	// AnchorFrames, if > 0, is the number of leading decoded frames used as
	// anchor frames; the next frame header is then the camera frame header.
	AnchorFrames int
	// TileListOutput selects the output of decoded tile lists.
	TileListOutput TileListOutput
}

// Decoder holds the full AV1 decoding state.
type Decoder struct {
	prevFrameID     int // current_frame_id of the previous frame header
	havePrevFrameID bool
	needResync      bool     // no key or intra-only frame since the start or the last error
	seqChanged      bool     // a differing sequence header awaits its key frame
	nextTile        int      // expected tg_start of the next tile group
	metaTU          [][]byte // metadata OBUs of the temporal unit being decoded
	opts            Options
	seq             *SequenceHeader
	refs            [spec.NUM_REF_FRAMES]refSlot
	cdf             *CDFContext
	saved           *CDFContext

	fh              FrameHeader
	seenFrameHeader bool
	tileNum         int
	cur             *Frame
	frameHdrBits    []byte

	out []Output

	temporalID, spatialID int

	// mf holds MotionFieldMvs for the current frame (owned by mvpred.go).
	mf     motionField
	pp     pipelinePrep
	mfPlan mfPlan
	mfLazy bool // motion field bands are projected during parse
	// saved motion field rows of the frame in progress (7.19)
	mfBackward  [spec.TOTAL_REFS_PER_FRAME]bool
	savedMfRows int

	frameNum int

	fs     frameState
	pool   *framePool
	cdef   cdefState
	tiles  []*tileState
	rtiles []*tileState
	recs   []*tileRecord

	// frame threading (main decoder only)
	w           *Decoder   // worker holding the frame in progress
	task        *frameTask // task of the frame in progress (also set on workers)
	tileJobs    []tileJob
	tileData    []byte
	inflightMax int // frames in flight (copied to workers) // worker-owned copy of the frame's tile data
	pending     []pendingOut
	tuPTS       int64 // PTS given to frames output by the next Decode
	inflight    []*frameTask
	// curAllocated reports that runFrame allocated cur ahead of the
	// reference waits (consumed by startFrame).
	curAllocated bool
	finished     chan struct{} // signalled (best effort) when a frame task completes
	wmu          sync.Mutex
	free         []*Decoder
	err          error

	lst     largeScaleState
	obuRest []byte // data following the OBU being decoded
}

// New returns a Decoder.
func New(opts Options) *Decoder {
	return &Decoder{opts: opts, cdf: new(CDFContext), saved: new(CDFContext), pool: &framePool{}, needResync: true}
}

// Sequence returns the active sequence header (nil before the first one).
func (d *Decoder) Sequence() *SequenceHeader { return d.seq }

// Decode processes a chunk of low-overhead-format OBUs (typically one
// temporal unit).
func (d *Decoder) Decode(data []byte) error {
	err := d.decode(data)
	if err != nil {
		d.abandonFrame(err)
		d.needResync = true
	}
	if err != nil && !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrUnsupported) {
		// e.g. reading past the end of an OBU: every decode failure is
		// reported as an invalid bitstream
		err = fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return err
}

func (d *Decoder) decode(data []byte) error {
	// A temporal unit outputs a single frame unless all layers are requested
	// (spec 7.18.1): with several spatial layers only the last shown frame of
	// the unit (the highest layer) is output.
	first := len(d.pending)
	d.metaTU = d.metaTU[:0]
	defer func() {
		for i := first; i < len(d.pending); i++ {
			d.pending[i].pts = d.tuPTS
		}
		if len(d.metaTU) > 0 && len(d.pending) > first {
			m := append([][]byte(nil), d.metaTU...)
			for i := first; i < len(d.pending); i++ {
				d.pending[i].meta = m
			}
		}
		if d.lst.multiOut {
			d.lst.multiOut = false
			return
		}
		if !d.opts.AllLayers && len(d.pending)-first > 1 {
			for _, p := range d.pending[first : len(d.pending)-1] {
				p.task.release()
			}
			d.pending = append(d.pending[:first], d.pending[len(d.pending)-1])
		}
	}()
	frameEnded := false
	for len(data) > 0 {
		hdr := data[0]
		if hdr == 0 && frameEnded {
			// zero bytes after the end of a frame are skipped (as libaom)
			data = data[1:]
			continue
		}
		if hdr&0x80 != 0 {
			return invalidf("forbidden bit set")
		}
		obuType := int(hdr>>3) & 15
		ext := hdr&4 != 0
		hasSize := hdr&2 != 0
		pos := 1
		tid, sid := 0, 0
		if ext {
			if len(data) < 2 {
				return invalidf("truncated OBU header")
			}
			tid = int(data[1] >> 5)
			sid = int(data[1]>>3) & 3
			pos = 2
		}
		var size int
		if !hasSize {
			return invalidf("OBU without obu_size in a low-overhead bitstream")
		}
		if hasSize {
			v, n := bitio.ReadLEB128(data[pos:])
			if n == 0 || v > 1<<32-1 {
				return invalidf("bad leb128")
			}
			pos += n
			size = int(v)
		} else {
			size = len(data) - pos
		}
		if size < 0 || pos+size > len(data) {
			return invalidf("OBU size %d exceeds data", size)
		}
		payload := data[pos : pos+size]
		data = data[pos+size:]
		if obuType != obuSequenceHeader && obuType != obuTemporalDelimiter && ext && d.seq != nil &&
			d.seq.OperatingPointIdc != 0 {
			inT := (d.seq.OperatingPointIdc >> uint(tid)) & 1
			inS := (d.seq.OperatingPointIdc >> uint(sid+8)) & 1
			if inT == 0 || inS == 0 {
				continue
			}
		}
		d.temporalID, d.spatialID = tid, sid
		d.obuRest = data
		wasInFrame := d.seenFrameHeader
		if err := d.decodeOBU(obuType, payload); err != nil {
			return err
		}
		frameEnded = (wasInFrame || obuType == obuFrame || obuType == obuFrameHeader) && !d.seenFrameHeader
	}
	return nil
}

func (d *Decoder) decodeOBU(obuType int, payload []byte) error {
	switch obuType {
	case obuSequenceHeader:
		s, err := parseSequenceHeader(bitio.NewReader(payload), d.opts.OperatingPoint)
		if err != nil {
			return err
		}
		if m := d.opts.MaxPixels; m > 0 && s.MaxFrameWidth*s.MaxFrameHeight > m {
			return fmt.Errorf("%w: max frame size %dx%d exceeds the %d pixel limit", ErrUnsupported, s.MaxFrameWidth, s.MaxFrameHeight, m)
		}
		if d.seq != nil && !seqConsistent(d.seq, s) {
			d.seqChanged = true
		}
		d.seq = s
		if d.seqChanged && d.seenFrameHeader {
			return invalidf("sequence header changed inside a frame")
		}
	case obuTemporalDelimiter:
		inFrame := d.seenFrameHeader
		d.abandonFrame(invalidf("temporal unit ended inside a frame"))
		d.seenFrameHeader = false
		if inFrame {
			return invalidf("temporal delimiter inside an incomplete frame")
		}
	case obuFrameHeader, obuRedundantFrameHeader:
		if d.seq == nil {
			return invalidf("frame header before sequence header")
		}
		if d.seenFrameHeader {
			return nil // frame_header_copy
		}
		if obuType == obuFrameHeader && d.lstIsCameraHeader(d.obuRest) {
			return d.cameraHeaderOBU(payload)
		}
		r := bitio.NewReader(payload)
		return d.frameHeaderOBU(r, true)
	case obuFrame:
		if d.seq == nil {
			return invalidf("frame before sequence header")
		}
		if done, err := d.lstFrameOBU(payload); done || err != nil {
			return err
		}
		r := bitio.NewReader(payload)
		if err := d.frameHeaderOBU(r, false); err != nil {
			return err
		}
		r.ByteAlign()
		return d.tileGroupOBU(payload[r.Pos()>>3:], true)
	case obuTileGroup:
		if !d.seenFrameHeader {
			return invalidf("tile group without frame header")
		}
		return d.tileGroupOBU(payload, false)
	case obuTileList:
		return d.tileListOBU(payload)
	case obuMetadata:
		if err := checkMetadata(payload); err != nil {
			return err
		}
		d.metaTU = append(d.metaTU, append([]byte(nil), payload...))
	case obuPadding:
		if len(payload) > 0 && lastNonzero(payload) != 0x80 {
			return invalidf("padding OBU trailing bits invalid")
		}
	default:
		// reserved OBU types are skipped, but their payload must end in
		// trailing bits (libaom rejects all-zero payloads)
		if obuType != obuTileList && len(payload) > 0 && lastNonzero(payload) == 0 {
			return invalidf("reserved OBU type %d without trailing bits", obuType)
		}
	}
	return nil
}

func (d *Decoder) setInvalidRef(i, hint int) {
	d.refs[i].valid = false
	d.refs[i].orderHint = hint
}

var traceHeader func(d *Decoder)

// SetPTS sets the presentation time given to the frames output by the next
// Decode call (its temporal unit).
func (d *Decoder) SetPTS(pts int64) { d.tuPTS = pts }

// lastNonzero returns the last nonzero byte of b (0 if none).
func lastNonzero(b []byte) byte {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] != 0 {
			return b[i]
		}
	}
	return 0
}

// checkMetadata enforces the metadata OBU payload sizes and trailing bits
// that libaom checks (HDR CLL / MDCV sizes, ITU-T T.35 trailing byte).
func checkMetadata(p []byte) error {
	typ, n := bitio.ReadLEB128(p)
	if n == 0 {
		return invalidf("bad metadata_type")
	}
	body := p[n:]
	zeroAfter := func(i int) bool {
		for _, b := range body[i:] {
			if b != 0 {
				return false
			}
		}
		return true
	}
	switch typ {
	case 1: // METADATA_TYPE_HDR_CLL
		if len(body) < 5 || body[4] != 0x80 || !zeroAfter(5) {
			return invalidf("HDR CLL metadata payload size")
		}
	case 2: // METADATA_TYPE_HDR_MDCV
		if len(body) < 25 || body[24] != 0x80 || !zeroAfter(25) {
			return invalidf("HDR MDCV metadata payload size")
		}
	case 4: // METADATA_TYPE_ITUT_T35
		cc := 1
		if len(body) > 0 && body[0] == 0xFF {
			cc = 2
		}
		end := len(body) - 1
		for end >= 0 && body[end] == 0 {
			end--
		}
		if len(body) < cc || end < cc || body[end] != 0x80 {
			return invalidf("ITU-T T.35 metadata trailing bits")
		}
	}
	return nil
}

// seqConsistent reports whether two sequence headers are equal apart from
// the per operating point decoder and display model parameters, which may
// change within a coded video sequence (spec 7.5).
func seqConsistent(a, b *SequenceHeader) bool {
	strip := func(s *SequenceHeader) SequenceHeader {
		c := *s
		c.OperatingPoints = make([]OperatingPoint, len(s.OperatingPoints))
		for i, op := range s.OperatingPoints {
			c.OperatingPoints[i] = OperatingPoint{Idc: op.Idc, SeqLevelIdx: op.SeqLevelIdx, SeqTier: op.SeqTier}
		}
		return c
	}
	return reflect.DeepEqual(strip(a), strip(b))
}
