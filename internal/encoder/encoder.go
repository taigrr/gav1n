// Package encoder implements the AV1 encoder core.
package encoder

import (
	"errors"
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/entropy"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Config configures an Encoder.
type Config struct {
	Width, Height int
	BitDepth      int
	SubX, SubY    int
	Mono          bool
	Speed         int
	// QIndex is the base quantizer index (0..255) used for constant-q.
	QIndex     int
	KeyInt     int
	ColorRange int
	TileColsLog2, TileRowsLog2 int
	// RateControl selects the rate control mode (RCCQP, RCCRF, RCVBR, RCCBR).
	RateControl int
	// BitrateKbps is the target bitrate for VBR/CBR.
	BitrateKbps int
	// FPSNum/FPSDen give the frame rate (used by VBR/CBR).
	FPSNum, FPSDen int
	// Threads bounds worker goroutines (0 = GOMAXPROCS).
	Threads int
	// Color description (written when ColorDescribed).
	ColorDescribed               bool
	Primaries, Transfer, Matrix  int
	ChromaSamplePosition         int
}

// Rate control modes.
const (
	RCCQP = iota
	RCCRF
	RCVBR
	RCCBR
)

// Packet is one coded temporal unit.
type Packet struct {
	Data     []byte
	PTS      int64
	Keyframe bool
}

// Picture is one input picture. Pix8 is used for 8-bit input, Pix16 otherwise.
type Picture struct {
	Pix8   [3][]uint8
	Pix16  [3][]uint16
	Stride [3]int
}

// ErrConfig reports an invalid configuration.
var ErrConfig = errors.New("encoder: invalid configuration")

// Encoder produces AV1 temporal units.
type Encoder struct {
	cfg      Config
	seq      seqParams
	core     frameCore
	frameNum int
}

type frameCore interface {
	encode(pic *Picture, fp *frameParams) ([]byte, error)
	reconPlane(p int) ([]uint16, int, int)
}

// New returns an encoder for cfg.
func New(cfg Config) (*Encoder, error) {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 65536 || cfg.Height > 65536 {
		return nil, fmt.Errorf("%w: size %dx%d", ErrConfig, cfg.Width, cfg.Height)
	}
	switch cfg.BitDepth {
	case 8, 10, 12:
	default:
		return nil, fmt.Errorf("%w: bit depth %d", ErrConfig, cfg.BitDepth)
	}
	if cfg.QIndex < 0 || cfg.QIndex > 255 {
		return nil, fmt.Errorf("%w: qindex %d", ErrConfig, cfg.QIndex)
	}
	e := &Encoder{cfg: cfg}
	s := &e.seq
	s.width, s.height = cfg.Width, cfg.Height
	s.widthBits = bitsFor(cfg.Width)
	s.heightBits = bitsFor(cfg.Height)
	s.bitDepth = cfg.BitDepth
	s.mono = cfg.Mono
	s.subX, s.subY = cfg.SubX, cfg.SubY
	if cfg.Mono {
		s.subX, s.subY = 1, 1
	}
	s.numPlanes = 3
	if cfg.Mono {
		s.numPlanes = 1
	}
	switch {
	case cfg.BitDepth == 12 || (s.subX == 1 && s.subY == 0):
		s.profile = 2
	case s.subX == 0 && s.subY == 0 && !cfg.Mono:
		s.profile = 1
	default:
		s.profile = 0
	}
	if s.subX == 0 && s.subY == 1 {
		return nil, fmt.Errorf("%w: 4:4:0 subsampling", ErrConfig)
	}
	s.levelIdx = 31
	s.filterIntra = true
	s.intraEdge = true
	s.orderHint = true
	s.orderHintBits = 7
	s.colorRange = cfg.ColorRange
	s.colorDescribed = cfg.ColorDescribed
	s.primaries, s.transfer, s.matrix = cfg.Primaries, cfg.Transfer, cfg.Matrix
	s.samplePos = cfg.ChromaSamplePosition
	if cfg.BitDepth == 8 {
		e.core = newCore[uint8](e)
	} else {
		e.core = newCore[uint16](e)
	}
	return e, nil
}

// SequenceHeader returns the sequence header OBU.
func (e *Encoder) SequenceHeader() []byte {
	return writeOBU(nil, obuSequenceHeader, e.seq.write())
}

// EncodeFrame encodes one picture and returns a temporal unit.
func (e *Encoder) EncodeFrame(pic *Picture) ([]byte, error) {
	key := e.frameNum == 0 || (e.cfg.KeyInt > 0 && e.frameNum%e.cfg.KeyInt == 0)
	fp := &frameParams{
		frameType:     spec.KEY_FRAME,
		showFrame:     true,
		frameIsIntra:  true,
		errorRes:      true,
		primaryRef:    spec.PRIMARY_REF_NONE,
		refreshFlags:  allFrames,
		baseQIdx:      e.cfg.QIndex,
		txModeSelect:  true,
		tileColsLog2:  e.cfg.TileColsLog2,
		tileRowsLog2:  e.cfg.TileRowsLog2,
		tileSizeBytes: 4,
		orderHint:     e.frameNum & ((1 << uint(e.seq.orderHintBits)) - 1),
		interpFilter:  spec.EIGHTTAP,
	}
	if !key {
		fp.frameType = spec.INTER_FRAME
		fp.frameIsIntra = false
		fp.errorRes = false
		fp.primaryRef = 0
		fp.refreshFlags = 1
		fp.highPrecMv = fp.baseQIdx < 128
	}
	fp.miCols = 2 * ((e.cfg.Width + 7) >> 3)
	fp.miRows = 2 * ((e.cfg.Height + 7) >> 3)
	fp.codedLossless = fp.baseQIdx == 0
	frame, err := e.core.encode(pic, fp)
	if err != nil {
		return nil, err
	}
	out := writeOBU(nil, obuTemporalDelimiter, nil)
	if fp.frameType == spec.KEY_FRAME {
		out = append(out, e.SequenceHeader()...)
	}
	out = writeOBU(out, obuFrame, frame)
	e.frameNum++
	return out, nil
}

// Encode encodes pic (presentation timestamp pts) and returns zero or more
// packets. Packets may be delayed when lookahead is in use; call Flush at
// end of stream.
func (e *Encoder) Encode(pic *Picture, pts int64) ([]Packet, error) {
	key := e.frameNum == 0 || (e.cfg.KeyInt > 0 && e.frameNum%e.cfg.KeyInt == 0)
	data, err := e.EncodeFrame(pic)
	if err != nil {
		return nil, err
	}
	return []Packet{{Data: data, PTS: pts, Keyframe: key}}, nil
}

// Flush drains delayed packets.
func (e *Encoder) Flush() ([]Packet, error) { return nil, nil }

// Recon returns the reconstructed plane p of the last frame as 16-bit
// samples with its visible width and height.
func (e *Encoder) Recon(p int) ([]uint16, int, int) { return e.core.reconPlane(p) }

func alignUp(v, a int) int { return (v + a - 1) &^ (a - 1) }

func newCore[P pixel.Pixel](e *Encoder) *frameEnc[P] {
	fe := &frameEnc[P]{seq: &e.seq}
	cfg := &e.cfg
	fe.bitDepth = cfg.BitDepth
	fe.subX, fe.subY = e.seq.subX, e.seq.subY
	fe.numPlanes = e.seq.numPlanes
	fe.miCols = 2 * ((cfg.Width + 7) >> 3)
	fe.miRows = 2 * ((cfg.Height + 7) >> 3)
	fe.sbSize = spec.BLOCK_64X64
	fe.sbSize4 = 16
	fe.sbMask = 15
	if e.seq.use128 {
		fe.sbSize = spec.BLOCK_128X128
		fe.sbSize4 = 32
		fe.sbMask = 31
	}
	fe.sp = speedPreset(cfg.Speed)
	aw := alignUp(fe.miCols*4, 128)
	ah := alignUp(fe.miRows*4, 128)
	for p := 0; p < fe.numPlanes; p++ {
		sx, sy := fe.planeSub(p)
		fe.src[p] = newPlane[P](aw>>uint(sx), ah>>uint(sy))
		fe.rec[p] = newPlane[P](aw>>uint(sx), ah>>uint(sy))
		fe.visW[p] = (cfg.Width + sx) >> uint(sx)
		fe.visH[p] = (cfg.Height + sy) >> uint(sy)
	}
	fe.grid.mi = make([]miInfo, fe.miRows*fe.miCols)
	fe.grid.stride = fe.miCols
	fe.grid.miRows, fe.grid.miCols = fe.miRows, fe.miCols
	fe.cc.alloc(fe.miCols, fe.miRows)
	fe.acc.alloc(fe.miCols, fe.miRows)
	for i := range fe.part {
		fe.part[i] = make([]uint8, fe.miRows*fe.miCols)
	}
	fe.cdefStride = (fe.miCols + 15) >> 4
	return fe
}

func (fe *frameEnc[P]) loadSource(pic *Picture) error {
	for p := 0; p < fe.numPlanes; p++ {
		dst := &fe.src[p]
		vw, vh := fe.visW[p], fe.visH[p]
		st := pic.Stride[p]
		var z P
		_, is8 := any(z).(uint8)
		for y := 0; y < dst.h; y++ {
			sy := min(y, vh-1)
			row := dst.pix[y*dst.stride : y*dst.stride+dst.w]
			if is8 {
				if len(pic.Pix8[p]) < (vh-1)*st+vw {
					return fmt.Errorf("%w: plane %d too small", ErrConfig, p)
				}
				srow := pic.Pix8[p][sy*st : sy*st+vw]
				for x := range row {
					row[x] = P(srow[min(x, vw-1)])
				}
			} else {
				if len(pic.Pix16[p]) < (vh-1)*st+vw {
					return fmt.Errorf("%w: plane %d too small", ErrConfig, p)
				}
				srow := pic.Pix16[p][sy*st : sy*st+vw]
				for x := range row {
					row[x] = P(srow[min(x, vw-1)])
				}
			}
		}
	}
	return nil
}

func (fe *frameEnc[P]) reconPlane(p int) ([]uint16, int, int) {
	pb := &fe.rec[p]
	w, h := fe.visW[p], fe.visH[p]
	out := make([]uint16, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out[y*w+x] = uint16(pb.pix[y*pb.stride+x])
		}
	}
	return out, w, h
}

func (fe *frameEnc[P]) setupFrame(fp *frameParams) {
	fe.fp = fp
	fe.qIdx = fp.baseQIdx
	fe.lossless = fp.codedLossless
	bdIdx := (fe.bitDepth - 8) >> 1
	dq := [3][2]int{{fp.dqYDc, 0}, {fp.dqUDc, fp.dqUAc}, {fp.dqVDc, fp.dqVAc}}
	for p := 0; p < 3; p++ {
		fe.dcQ[p] = int(spec.Dc_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][0], 0), 255)])
		fe.acQ[p] = int(spec.Ac_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][1], 0), 255)])
	}
	fe.lambda = lambdaFor(fe.qIdx, fe.bitDepth)
	fe.cfg = frameCfg{
		txModeSelect:   fp.txModeSelect && !fp.codedLossless,
		enableFilterIn: fe.seq.filterIntra,
		cdefBits:       fp.cdefBits,
		cdefEnabled:    fe.seq.cdef,
		lossless:       fp.codedLossless,
		subX:           fe.subX,
		subY:           fe.subY,
		numPlanes:      fe.numPlanes,
		use128:         fe.seq.use128,
	}
	if fp.codedLossless {
		fp.txModeSelect = false
	}
	fe.blocks = fe.blocks[:0]
	fe.txbs = fe.txbs[:0]
	fe.coefs = fe.coefs[:0]
	if fe.seq.cdef && len(fe.cdefIdx) == 0 {
		fe.cdefIdx = make([]int8, fe.cdefStride*((fe.miRows+15)>>4))
	}
}

func (fe *frameEnc[P]) frameCDF() CDFContext {
	var c CDFContext
	c.InitNonCoeff()
	c.InitCoeff(fe.qIdx)
	return c
}

func (fe *frameEnc[P]) setTile(fp *frameParams, tr, tc int) {
	fe.grid.tileRow0, fe.grid.tileRow1 = fp.miRowStarts[tr], fp.miRowStarts[tr+1]
	fe.grid.tileCol0, fe.grid.tileCol1 = fp.miColStarts[tc], fp.miColStarts[tc+1]
}

func (fe *frameEnc[P]) encode(pic *Picture, fp *frameParams) ([]byte, error) {
	if err := fe.loadSource(pic); err != nil {
		return nil, err
	}
	fe.setupFrame(fp)
	fp.tileLayout(fe.seq)
	frameCDF := fe.frameCDF()
	fe.setupRefs(fp, &frameCDF)

	// search
	for tr := 0; tr < fp.tileRows; tr++ {
		for tc := 0; tc < fp.tileCols; tc++ {
			fe.setTile(fp, tr, tc)
			fe.cdf = frameCDF
			fe.cc.clearAbove()
			fe.acc.clearAbove()
			aw := sbWriter[P]{fe: fe, s: sink{}, cdf: &fe.cdf, cc: &fe.acc, cursor: len(fe.blocks)}
			for r := fe.grid.tileRow0; r < fe.grid.tileRow1; r += fe.sbSize4 {
				fe.cc.clearLeft()
				fe.acc.clearLeft()
				for c := fe.grid.tileCol0; c < fe.grid.tileCol1; c += fe.sbSize4 {
					fe.clearBlockDecoded(r, c)
					fe.searchPartition(r, c, fe.sbSize, 0)
					aw.writeSB(r, c)
				}
			}
		}
	}

	fe.pickLoopFilter()
	fe.pickCdef()

	// pack
	w := bitio.NewWriter()
	fp.writeHeader(w, fe.seq)
	w.ByteAlign()
	numTiles := fp.tileCols * fp.tileRows
	if numTiles > 1 {
		w.Bit(0) // tile_start_and_end_present_flag
		w.ByteAlign()
	}
	out := append([]byte(nil), w.Bytes()...)
	var enc entropy.Encoder
	cursor := 0
	var tileBuf []byte
	for tr := 0; tr < fp.tileRows; tr++ {
		for tc := 0; tc < fp.tileCols; tc++ {
			fe.setTile(fp, tr, tc)
			cdf := frameCDF
			enc.Init(fp.disableCDFUpd)
			fe.acc.clearAbove()
			tw := sbWriter[P]{fe: fe, s: sink{enc: &enc}, cdf: &cdf, cc: &fe.acc, cursor: cursor}
			for r := fe.grid.tileRow0; r < fe.grid.tileRow1; r += fe.sbSize4 {
				fe.acc.clearLeft()
				for c := fe.grid.tileCol0; c < fe.grid.tileCol1; c += fe.sbSize4 {
					tw.writeSB(r, c)
				}
			}
			cursor = tw.cursor
			if tr*fp.tileCols+tc == fp.ctxUpdateTile {
				fe.endCDF = cdf
			}
			tileBuf = enc.Finish(tileBuf[:0])
			if tr*fp.tileCols+tc < numTiles-1 {
				sz := len(tileBuf) - 1
				for i := 0; i < fp.tileSizeBytes; i++ {
					out = append(out, byte(sz>>(8*uint(i))))
				}
			}
			out = append(out, tileBuf...)
		}
	}
	fe.updateRefs(fp, &frameCDF)
	return out, nil
}
