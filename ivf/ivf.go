// Package ivf reads and writes IVF container files as used for AV1.
package ivf

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"iter"
)

// HeaderSize is the size of the IVF file header in bytes.
const HeaderSize = 32

// FrameHeaderSize is the size of each IVF frame header in bytes.
const FrameHeaderSize = 12

// FourCCAV1 is the codec FourCC for AV1.
var FourCCAV1 = [4]byte{'A', 'V', '0', '1'}

// Errors returned by this package.
var (
	ErrBadSignature = errors.New("ivf: bad signature")
	// ErrBadHeader is no longer returned: NewReader ignores the header
	// length field. It is kept for compatibility.
	ErrBadHeader   = errors.New("ivf: bad header")
	ErrFrameTooBig = errors.New("ivf: frame too large")
)

// MaxFrameSize bounds frame allocations when reading.
const MaxFrameSize = 256 << 20

// Header is the IVF file header.
type Header struct {
	Version     uint16
	FourCC      [4]byte
	Width       uint16
	Height      uint16
	TimebaseDen uint32 // frame rate numerator (ticks per second)
	TimebaseNum uint32 // frame rate denominator
	NumFrames   uint32
}

// Frame is one IVF frame (for AV1, a temporal unit).
type Frame struct {
	Timestamp int64
	Data      []byte
}

// Reader reads frames from an IVF stream.
type Reader struct {
	r      io.Reader
	Header Header
	hdr    [FrameHeaderSize]byte
}

// NewReader reads the file header from r.
func NewReader(r io.Reader) (*Reader, error) {
	var b [HeaderSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("ivf: reading header: %w", err)
	}
	if string(b[0:4]) != "DKIF" {
		return nil, ErrBadSignature
	}
	// The header length field (bytes 6-7) is ignored, as libaom and
	// ffmpeg do: frame data always starts at byte 32.
	h := Header{
		Version:     binary.LittleEndian.Uint16(b[4:]),
		Width:       binary.LittleEndian.Uint16(b[12:]),
		Height:      binary.LittleEndian.Uint16(b[14:]),
		TimebaseDen: binary.LittleEndian.Uint32(b[16:]),
		TimebaseNum: binary.LittleEndian.Uint32(b[20:]),
		NumFrames:   binary.LittleEndian.Uint32(b[24:]),
	}
	copy(h.FourCC[:], b[8:12])
	return &Reader{r: r, Header: h}, nil
}

// Next reads the next frame. It returns io.EOF at a clean end of stream and
// io.ErrUnexpectedEOF on truncation. The returned Data is newly allocated.
func (r *Reader) Next() (Frame, error) {
	return r.NextInto(nil)
}

// NextInto is like Next but reuses buf's storage when large enough.
func (r *Reader) NextInto(buf []byte) (Frame, error) {
	if _, err := io.ReadFull(r.r, r.hdr[:]); err != nil {
		return Frame{}, err
	}
	size := binary.LittleEndian.Uint32(r.hdr[0:])
	if size > MaxFrameSize {
		return Frame{}, ErrFrameTooBig
	}
	ts := int64(binary.LittleEndian.Uint64(r.hdr[4:]))
	if cap(buf) >= int(size) {
		buf = buf[:size]
	} else {
		buf = make([]byte, size)
	}
	if _, err := io.ReadFull(r.r, buf); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	return Frame{Timestamp: ts, Data: buf}, nil
}

// All returns an iterator over the remaining frames. It stops at end of
// file; any other read error is yielded once, with a zero Frame, and ends
// the iteration.
func (r *Reader) All() iter.Seq2[Frame, error] {
	return func(yield func(Frame, error) bool) {
		for {
			f, err := r.Next()
			if errors.Is(err, io.EOF) {
				return
			}
			if !yield(f, err) || err != nil {
				return
			}
		}
	}
}

// ReadAll reads all remaining frames.
func (r *Reader) ReadAll() ([]Frame, error) {
	var out []Frame
	for {
		f, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
}

// Writer writes an IVF stream.
type Writer struct {
	w      io.Writer
	Header Header
	frames uint32
}

// NewWriter writes h to w and returns a Writer. A zero FourCC defaults to
// AV01; a zero timebase defaults to 30/1.
func NewWriter(w io.Writer, h Header) (*Writer, error) {
	if h.FourCC == ([4]byte{}) {
		h.FourCC = FourCCAV1
	}
	if h.TimebaseDen == 0 || h.TimebaseNum == 0 {
		h.TimebaseDen, h.TimebaseNum = 30, 1
	}
	if err := writeFull(w, encodeHeader(h)); err != nil {
		return nil, err
	}
	return &Writer{w: w, Header: h}, nil
}

func encodeHeader(h Header) []byte {
	b := make([]byte, HeaderSize)
	copy(b, "DKIF")
	binary.LittleEndian.PutUint16(b[4:], h.Version)
	binary.LittleEndian.PutUint16(b[6:], HeaderSize)
	copy(b[8:], h.FourCC[:])
	binary.LittleEndian.PutUint16(b[12:], h.Width)
	binary.LittleEndian.PutUint16(b[14:], h.Height)
	binary.LittleEndian.PutUint32(b[16:], h.TimebaseDen)
	binary.LittleEndian.PutUint32(b[20:], h.TimebaseNum)
	binary.LittleEndian.PutUint32(b[24:], h.NumFrames)
	return b
}

// WriteFrame writes one frame.
func (w *Writer) WriteFrame(timestamp int64, data []byte) error {
	if uint64(len(data)) > 1<<32-1 {
		return ErrFrameTooBig
	}
	var hdr [FrameHeaderSize]byte
	binary.LittleEndian.PutUint32(hdr[0:], uint32(len(data)))
	binary.LittleEndian.PutUint64(hdr[4:], uint64(timestamp))
	if err := writeFull(w.w, hdr[:]); err != nil {
		return err
	}
	if err := writeFull(w.w, data); err != nil {
		return err
	}
	w.frames++
	return nil
}

// Frames returns the number of frames written.
func (w *Writer) Frames() uint32 { return w.frames }

// Close rewrites the header frame count if the underlying writer is an
// io.WriteSeeker; otherwise it does nothing. It does not close the writer.
func (w *Writer) Close() error {
	ws, ok := w.w.(io.WriteSeeker)
	if !ok {
		return nil
	}
	cur, err := ws.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	w.Header.NumFrames = w.frames
	if _, err := ws.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := writeFull(ws, encodeHeader(w.Header)); err != nil {
		return err
	}
	_, err = ws.Seek(cur, io.SeekStart)
	return err
}

// writeFull detects short writes even if the underlying writer omits an error.
func writeFull(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
