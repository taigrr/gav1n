// Package y4m reads and writes YUV4MPEG2 files (8-bit and high bit depth,
// 4:2:0/4:2:2/4:4:4/mono).
package y4m

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Chroma is a chroma subsampling layout.
type Chroma int

const (
	C420 Chroma = iota
	C422
	C444
	Mono
)

// Header describes a Y4M stream.
type Header struct {
	Width, Height int
	BitDepth      int // 8..16
	Chroma        Chroma
	FPSNum        int
	FPSDen        int
	Interlace     byte // 'p' if empty
	ParNum        int
	ParDen        int
	// ColorRange is "FULL", "LIMITED" or "" (from XCOLORRANGE).
	ColorRange string
}

// ErrBadHeader is returned for malformed headers.
var ErrBadHeader = errors.New("y4m: bad header")

// BytesPerSample is 1 for 8-bit, 2 (little-endian) otherwise.
func (h Header) BytesPerSample() int {
	if h.BitDepth > 8 {
		return 2
	}
	return 1
}

// ChromaSize returns the dimensions of each chroma plane (0,0 for mono).
func (h Header) ChromaSize() (int, int) {
	switch h.Chroma {
	case C420:
		return (h.Width + 1) / 2, (h.Height + 1) / 2
	case C422:
		return (h.Width + 1) / 2, h.Height
	case C444:
		return h.Width, h.Height
	}
	return 0, 0
}

// PlaneSizes returns byte sizes of Y, U, V planes.
func (h Header) PlaneSizes() [3]int {
	b := h.BytesPerSample()
	cw, ch := h.ChromaSize()
	return [3]int{h.Width * h.Height * b, cw * ch * b, cw * ch * b}
}

// FrameSize returns the size in bytes of one frame's planar data.
func (h Header) FrameSize() int {
	s := h.PlaneSizes()
	return s[0] + s[1] + s[2]
}

func (h Header) colorspace() string {
	var base string
	switch h.Chroma {
	case C420:
		base = "420"
	case C422:
		base = "422"
	case C444:
		base = "444"
	case Mono:
		base = "mono"
	}
	if h.BitDepth > 8 {
		if h.Chroma == Mono {
			return fmt.Sprintf("mono%d", h.BitDepth)
		}
		return fmt.Sprintf("%sp%d", base, h.BitDepth)
	}
	if h.Chroma == C420 {
		return "420jpeg"
	}
	return base
}

func parseColorspace(s string, h *Header) error {
	h.BitDepth = 8
	switch {
	case s == "mono":
		h.Chroma = Mono
		return nil
	case strings.HasPrefix(s, "mono"):
		h.Chroma = Mono
		d, err := strconv.Atoi(s[4:])
		if err != nil {
			return ErrBadHeader
		}
		h.BitDepth = d
		return nil
	case strings.HasPrefix(s, "420"):
		h.Chroma = C420
	case strings.HasPrefix(s, "422"):
		h.Chroma = C422
	case strings.HasPrefix(s, "444"):
		h.Chroma = C444
	default:
		return fmt.Errorf("y4m: unsupported colorspace %q", s)
	}
	rest := s[3:]
	if strings.HasPrefix(rest, "p") {
		if d, err := strconv.Atoi(rest[1:]); err == nil {
			h.BitDepth = d
		}
	}
	return nil
}

func parseRatio(s string) (int, int, error) {
	a, b, ok := strings.Cut(s, ":")
	if !ok {
		return 0, 0, ErrBadHeader
	}
	n, err1 := strconv.Atoi(a)
	d, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil {
		return 0, 0, ErrBadHeader
	}
	return n, d, nil
}

// Reader reads Y4M frames.
type Reader struct {
	r      *bufio.Reader
	Header Header
}

// NewReader parses the stream header.
func NewReader(r io.Reader) (*Reader, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("y4m: reading header: %w", err)
	}
	fields := strings.Fields(strings.TrimSuffix(line, "\n"))
	if len(fields) == 0 || fields[0] != "YUV4MPEG2" {
		return nil, ErrBadHeader
	}
	h := Header{Chroma: C420, BitDepth: 8, Interlace: 'p'}
	for _, f := range fields[1:] {
		if len(f) < 2 {
			continue
		}
		v := f[1:]
		switch f[0] {
		case 'W':
			h.Width, err = strconv.Atoi(v)
		case 'H':
			h.Height, err = strconv.Atoi(v)
		case 'F':
			h.FPSNum, h.FPSDen, err = parseRatio(v)
		case 'A':
			h.ParNum, h.ParDen, err = parseRatio(v)
		case 'I':
			h.Interlace = v[0]
		case 'C':
			err = parseColorspace(v, &h)
		case 'X':
			if c, ok := strings.CutPrefix(v, "COLORRANGE="); ok {
				h.ColorRange = c
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if h.Width <= 0 || h.Height <= 0 || h.BitDepth < 8 || h.BitDepth > 16 {
		return nil, ErrBadHeader
	}
	return &Reader{r: br, Header: h}, nil
}

// ReadFrame reads the next frame into buf (resized to FrameSize) as planar
// Y, U, V data. Returns io.EOF at end of stream.
func (r *Reader) ReadFrame(buf []byte) ([]byte, error) {
	line, err := r.r.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && line == "" {
			return nil, io.EOF
		}
		return nil, io.ErrUnexpectedEOF
	}
	if !strings.HasPrefix(line, "FRAME") {
		return nil, fmt.Errorf("y4m: expected FRAME, got %q", line)
	}
	n := r.Header.FrameSize()
	if cap(buf) >= n {
		buf = buf[:n]
	} else {
		buf = make([]byte, n)
	}
	if _, err := io.ReadFull(r.r, buf); err != nil {
		return nil, io.ErrUnexpectedEOF
	}
	return buf, nil
}

// Planes splits a frame buffer into its Y, U, V byte slices.
func (h Header) Planes(frame []byte) [3][]byte {
	s := h.PlaneSizes()
	return [3][]byte{frame[:s[0]], frame[s[0] : s[0]+s[1]], frame[s[0]+s[1] : s[0]+s[1]+s[2]]}
}

// Writer writes Y4M frames.
type Writer struct {
	w      io.Writer
	Header Header
}

// NewWriter writes the stream header.
func NewWriter(w io.Writer, h Header) (*Writer, error) {
	if h.BitDepth == 0 {
		h.BitDepth = 8
	}
	if h.FPSNum == 0 || h.FPSDen == 0 {
		h.FPSNum, h.FPSDen = 30, 1
	}
	if h.Interlace == 0 {
		h.Interlace = 'p'
	}
	if h.Width <= 0 || h.Height <= 0 || h.BitDepth < 8 || h.BitDepth > 16 {
		return nil, ErrBadHeader
	}
	s := fmt.Sprintf("YUV4MPEG2 W%d H%d F%d:%d I%c", h.Width, h.Height, h.FPSNum, h.FPSDen, h.Interlace)
	if h.ParNum > 0 && h.ParDen > 0 {
		s += fmt.Sprintf(" A%d:%d", h.ParNum, h.ParDen)
	}
	s += " C" + h.colorspace()
	if h.ColorRange != "" {
		s += " XCOLORRANGE=" + h.ColorRange
	}
	if _, err := io.WriteString(w, s+"\n"); err != nil {
		return nil, err
	}
	return &Writer{w: w, Header: h}, nil
}

// WriteFrame writes one planar frame of exactly FrameSize bytes.
func (w *Writer) WriteFrame(frame []byte) error {
	if len(frame) != w.Header.FrameSize() {
		return fmt.Errorf("y4m: frame size %d, want %d", len(frame), w.Header.FrameSize())
	}
	if _, err := io.WriteString(w.w, "FRAME\n"); err != nil {
		return err
	}
	_, err := w.w.Write(frame)
	return err
}
