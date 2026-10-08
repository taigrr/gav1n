// Package gav1n is a pure-Go AV1 decoder and encoder.
//
// Decoding:
//
//	dec, _ := gav1n.NewDecoder(gav1n.DecoderOptions{})
//	for each temporal unit tu {
//		if err := dec.Decode(tu); err != nil { ... }
//		for {
//			f, err := dec.NextFrame()
//			if errors.Is(err, gav1n.ErrNeedMoreData) { break }
//			use(f)
//			f.Release()
//		}
//	}
package gav1n

import (
	"errors"
	"image"
	"sync"

	"github.com/taigrr/gav1n/internal/decoder"
	"github.com/taigrr/gav1n/obu"
)

// Sentinel errors.
var (
	ErrInvalidBitstream = decoder.ErrInvalid
	ErrUnsupported      = decoder.ErrUnsupported
	ErrNeedMoreData     = errors.New("gav1n: need more data")
	ErrClosed           = errors.New("gav1n: decoder closed")
)

// ChromaFormat is the chroma subsampling layout.
type ChromaFormat int

// Chroma formats.
const (
	Chroma420 ChromaFormat = iota
	Chroma422
	Chroma444
	Chroma400
)

func (c ChromaFormat) String() string {
	return [...]string{"4:2:0", "4:2:2", "4:4:4", "4:0:0"}[c]
}

func (c ChromaFormat) subsampling() (int, int) {
	switch c {
	case Chroma420:
		return 1, 1
	case Chroma422:
		return 1, 0
	case Chroma400:
		return 1, 1
	}
	return 0, 0
}

// ColorInfo carries the color description of the sequence.
type ColorInfo struct {
	Primaries, Transfer, Matrix int
	FullRange                   bool
	ChromaSamplePosition        int
}

// Plane is one image plane. For 8-bit frames Pix8 is set, otherwise Pix16.
type Plane struct {
	Pix8   []uint8
	Pix16  []uint16
	Stride int
	Width  int
	Height int
}

// Frame is a decoded (or to-be-encoded) picture.
type Frame struct {
	Width, Height int
	BitDepth      int
	Format        ChromaFormat
	Planes        [3]Plane
	Color         ColorInfo
	// RenderWidth/RenderHeight are the intended display dimensions.
	RenderWidth, RenderHeight int
	FilmGrainApplied          bool
	PTS                       int64

	release func()
}

// Release returns the frame's buffers. The frame must not be used after.
func (f *Frame) Release() {
	if f.release != nil {
		f.release()
		f.release = nil
	}
}

// NumPlanes returns 1 for monochrome, 3 otherwise.
func (f *Frame) NumPlanes() int {
	if f.Format == Chroma400 {
		return 1
	}
	return 3
}

// Image returns the frame as an image.Image. 8-bit 4:2:0/4:2:2/4:4:4 frames
// map to *image.YCbCr (sharing memory); other formats are converted to
// *image.YCbCr by dropping precision.
func (f *Frame) Image() image.Image {
	ratio := image.YCbCrSubsampleRatio420
	switch f.Format {
	case Chroma422:
		ratio = image.YCbCrSubsampleRatio422
	case Chroma444:
		ratio = image.YCbCrSubsampleRatio444
	}
	r := image.Rect(0, 0, f.Width, f.Height)
	if f.Format == Chroma400 {
		g := image.NewGray(r)
		for y := 0; y < f.Height; y++ {
			for x := 0; x < f.Width; x++ {
				g.Pix[y*g.Stride+x] = f.sample8(0, x, y)
			}
		}
		return g
	}
	if f.BitDepth == 8 {
		return &image.YCbCr{
			Y: f.Planes[0].Pix8, Cb: f.Planes[1].Pix8, Cr: f.Planes[2].Pix8,
			YStride: f.Planes[0].Stride, CStride: f.Planes[1].Stride,
			SubsampleRatio: ratio, Rect: r,
		}
	}
	img := image.NewYCbCr(r, ratio)
	for p := 0; p < 3; p++ {
		dst := img.Y
		st := img.YStride
		if p == 1 {
			dst, st = img.Cb, img.CStride
		} else if p == 2 {
			dst, st = img.Cr, img.CStride
		}
		pl := &f.Planes[p]
		for y := 0; y < pl.Height; y++ {
			for x := 0; x < pl.Width; x++ {
				dst[y*st+x] = f.sample8(p, x, y)
			}
		}
	}
	return img
}

func (f *Frame) sample8(p, x, y int) uint8 {
	pl := &f.Planes[p]
	if f.BitDepth == 8 {
		return pl.Pix8[y*pl.Stride+x]
	}
	return uint8(pl.Pix16[y*pl.Stride+x] >> uint(f.BitDepth-8))
}

// SequenceInfo describes the active sequence header.
type SequenceInfo struct {
	Profile        int
	BitDepth       int
	Format         ChromaFormat
	MaxWidth       int
	MaxHeight      int
	StillPicture   bool
	Color          ColorInfo
	FilmGrain      bool
	OperatingPoint int
}

// BitstreamFormat selects how Decoder.Decode interprets its input.
type BitstreamFormat int

const (
	// FormatAuto detects the format from the first Decode call
	// (obu.Detect), defaulting to low-overhead when undecidable.
	FormatAuto BitstreamFormat = iota
	// FormatLowOverhead is the section 5.2 format (OBUs with obu_size),
	// as stored in IVF/MP4/WebM.
	FormatLowOverhead
	// FormatAnnexB is the length-delimited format of Annex B; each Decode
	// call takes one or more whole temporal_unit(temporal_unit_size).
	FormatAnnexB
)

// DecoderOptions configure a Decoder.
type DecoderOptions struct {
	// Format is the bitstream packaging of Decode input.
	Format BitstreamFormat
	// Threads is the number of worker goroutines (0 = GOMAXPROCS).
	Threads int
	// OperatingPoint selects the operating point (default 0).
	OperatingPoint int
	// AllLayers outputs all spatial layers instead of only the highest.
	AllLayers bool
	// DisableFilmGrain skips film grain synthesis on output.
	DisableFilmGrain bool
}

// Decoder decodes an AV1 bitstream.
type Decoder struct {
	mu     sync.Mutex
	opts   DecoderOptions
	format BitstreamFormat
	d      *decoder.Decoder
	queue  []decoder.Output
	closed bool
}

func releaseOutputs(q []decoder.Output) {
	for _, o := range q {
		o.Frame.Unref()
	}
}

// NewDecoder returns a new Decoder.
func NewDecoder(opts DecoderOptions) (*Decoder, error) {
	return &Decoder{
		opts:   opts,
		format: opts.Format,
		d:      decoder.New(decoder.Options{OperatingPoint: opts.OperatingPoint, AllLayers: opts.AllLayers, Threads: opts.Threads}),
	}, nil
}

// Decode feeds one temporal unit (or any whole number of OBUs) in the
// low-overhead bitstream format, or one or more whole Annex B temporal
// units, depending on DecoderOptions.Format.
func (d *Decoder) Decode(data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	if d.format == FormatAuto && len(data) > 0 {
		if obu.Detect(data) == obu.FormatAnnexB {
			d.format = FormatAnnexB
		} else {
			d.format = FormatLowOverhead
		}
	}
	if d.format != FormatAnnexB {
		err := d.d.Decode(data)
		d.queue = append(d.queue, d.d.Outputs()...)
		return err
	}
	for len(data) > 0 {
		tu, n, err := obu.ParseAnnexBTemporalUnit(data)
		if err != nil {
			return errors.Join(ErrInvalidBitstream, err)
		}
		data = data[n:]
		err = d.d.Decode(tu.AppendLowOverhead(nil))
		d.queue = append(d.queue, d.d.Outputs()...)
		if err != nil {
			return err
		}
	}
	return nil
}

// NextFrame returns the next decoded frame, or ErrNeedMoreData.
func (d *Decoder) NextFrame() (*Frame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, ErrClosed
	}
	if len(d.queue) == 0 {
		d.queue = append(d.queue, d.d.Outputs()...)
	}
	if len(d.queue) == 0 {
		if err := d.d.Err(); err != nil {
			return nil, err
		}
		return nil, ErrNeedMoreData
	}
	o := d.queue[0]
	d.queue = d.queue[1:]
	f := o.Frame
	grain := false
	if o.ApplyGrain && !d.opts.DisableFilmGrain {
		g, err := decoder.ApplyFilmGrain(o)
		if err != nil {
			return nil, err
		}
		f, grain = g, true
	}
	ef := exportFrame(f, o.Seq, grain)
	src := o.Frame
	ef.release = src.Unref
	return ef, nil
}

// Flush waits for all frames still being decoded so that NextFrame can
// return them. Call it at end of stream.
func (d *Decoder) Flush() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.d.Drain()
	d.queue = append(d.queue, d.d.Outputs()...)
	return err
}

// Reset discards queued, not yet returned frames.
func (d *Decoder) Reset() {
	d.mu.Lock()
	d.d.Drain()
	releaseOutputs(d.queue)
	releaseOutputs(d.d.Outputs())
	d.queue = nil
	d.mu.Unlock()
}

// Close releases the decoder.
func (d *Decoder) Close() error {
	d.mu.Lock()
	d.closed = true
	releaseOutputs(d.queue)
	d.queue = nil
	d.mu.Unlock()
	return nil
}

// SequenceInfo returns information about the active sequence, or nil.
func (d *Decoder) SequenceInfo() *SequenceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.d.Sequence()
	if s == nil {
		return nil
	}
	return &SequenceInfo{
		Profile: s.Profile, BitDepth: s.BitDepth, Format: formatOf(s),
		MaxWidth: s.MaxFrameWidth, MaxHeight: s.MaxFrameHeight, StillPicture: s.StillPicture,
		Color: colorOf(s), FilmGrain: s.FilmGrainParamsPresent,
	}
}

func formatOf(s *decoder.SequenceHeader) ChromaFormat {
	switch {
	case s.MonoChrome:
		return Chroma400
	case s.SubsamplingX == 1 && s.SubsamplingY == 1:
		return Chroma420
	case s.SubsamplingX == 1:
		return Chroma422
	}
	return Chroma444
}

func colorOf(s *decoder.SequenceHeader) ColorInfo {
	return ColorInfo{
		Primaries: s.ColorPrimaries, Transfer: s.TransferCharacteristics, Matrix: s.MatrixCoefficients,
		FullRange: s.ColorRange == 1, ChromaSamplePosition: s.ChromaSamplePosition,
	}
}

func exportFrame(f *decoder.Frame, s *decoder.SequenceHeader, grain bool) *Frame {
	out := &Frame{
		Width: f.Width, Height: f.Height, BitDepth: f.BitDepth, Format: formatOf(s),
		Color: colorOf(s), RenderWidth: f.RenderW, RenderHeight: f.RenderH, FilmGrainApplied: grain,
	}
	for p := 0; p < f.NumPlanes; p++ {
		w, h := f.Width, f.Height
		if p > 0 {
			w, h = (w+f.SubX)>>f.SubX, (h+f.SubY)>>f.SubY
		}
		out.Planes[p] = Plane{Pix8: f.Pix8[p], Pix16: f.Pix16[p], Stride: f.Stride[p], Width: w, Height: h}
	}
	return out
}
