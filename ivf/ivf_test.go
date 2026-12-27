package ivf

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type seekBuf struct {
	b   []byte
	pos int
}

func (s *seekBuf) Write(p []byte) (int, error) {
	if need := s.pos + len(p); need > len(s.b) {
		s.b = append(s.b, make([]byte, need-len(s.b))...)
	}
	copy(s.b[s.pos:], p)
	s.pos += len(p)
	return len(p), nil
}

func (s *seekBuf) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		s.pos = int(off)
	case io.SeekCurrent:
		s.pos += int(off)
	case io.SeekEnd:
		s.pos = len(s.b) + int(off)
	}
	return int64(s.pos), nil
}

func TestRoundTrip(t *testing.T) {
	sb := &seekBuf{}
	w, err := NewWriter(sb, Header{Width: 320, Height: 240, TimebaseDen: 25, TimebaseNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	frames := [][]byte{{1, 2, 3}, {}, bytes.Repeat([]byte{7}, 1000)}
	for i, f := range frames {
		if err := w.WriteFrame(int64(i*3), f); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(bytes.NewReader(sb.b))
	if err != nil {
		t.Fatal(err)
	}
	h := r.Header
	if h.FourCC != FourCCAV1 || h.Width != 320 || h.Height != 240 || h.TimebaseDen != 25 || h.TimebaseNum != 1 || h.NumFrames != 3 {
		t.Fatalf("header %+v", h)
	}
	got, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatal(len(got))
	}
	for i := range got {
		if got[i].Timestamp != int64(i*3) || !bytes.Equal(got[i].Data, frames[i]) {
			t.Fatalf("frame %d mismatch", i)
		}
	}
}

func TestErrors(t *testing.T) {
	if _, err := NewReader(bytes.NewReader([]byte("DKIF"))); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
	bad := make([]byte, 32)
	copy(bad, "RIFF")
	if _, err := NewReader(bytes.NewReader(bad)); err != ErrBadSignature {
		t.Fatalf("got %v", err)
	}
	var buf bytes.Buffer
	w, _ := NewWriter(&buf, Header{})
	w.WriteFrame(0, []byte{1, 2, 3, 4})
	data := buf.Bytes()[:buf.Len()-2]
	r, err := NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Next(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
}

func TestVectors(t *testing.T) {
	m, _ := filepath.Glob(filepath.Join("..", "testdata", "vectors", "*.ivf"))
	if len(m) == 0 {
		t.Skip("no vectors")
	}
	for _, p := range m {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if r.Header.FourCC != FourCCAV1 {
			t.Errorf("%s: fourcc %q", p, r.Header.FourCC)
		}
		frames, err := r.ReadAll()
		if err != nil || len(frames) == 0 {
			t.Fatalf("%s: %d frames, %v", p, len(frames), err)
		}
		var buf bytes.Buffer
		w, _ := NewWriter(&buf, r.Header)
		for _, f := range frames {
			w.WriteFrame(f.Timestamp, f.Data)
		}
		if !bytes.Equal(buf.Bytes(), data) {
			t.Errorf("%s: rewrite differs", p)
		}
	}
}

// shortWriter simulates an underlying writer violating io.Writer's contract
// by returning a short count without an error.
type shortWriter struct {
	seekBuf
	calls   int
	shortAt int
	err     error
}

func (s *shortWriter) Write(p []byte) (int, error) {
	s.calls++
	if s.calls == s.shortAt {
		return len(p) - 1, s.err
	}
	return s.seekBuf.Write(p)
}

func TestWriterShortWrites(t *testing.T) {
	for _, stage := range []string{"header", "frame header", "frame data", "close"} {
		t.Run(stage, func(t *testing.T) {
			shortAt := map[string]int{"header": 1, "frame header": 2, "frame data": 3, "close": 4}[stage]
			for _, underlying := range []error{nil, io.ErrClosedPipe} {
				sink := &shortWriter{shortAt: shortAt, err: underlying}
				writer, err := NewWriter(sink, Header{})
				if err == nil {
					err = writer.WriteFrame(7, []byte{1, 2, 3})
					if stage == "close" && err == nil {
						err = writer.Close()
					}
				}
				want := underlying
				if want == nil {
					want = io.ErrShortWrite
				}
				if !errors.Is(err, want) {
					t.Errorf("underlying %v: got %v, want %v", underlying, err, want)
				}
				if writer != nil && stage != "close" && writer.Frames() != 0 {
					t.Error("failed frame counted as written")
				}
			}
		})
	}
}

func TestReaderAll(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, Header{Width: 16, Height: 16})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := w.WriteFrame(int64(i*10), []byte{byte(i), 1, 2}); err != nil {
			t.Fatal(err)
		}
	}
	data := buf.Bytes()
	r, err := NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for f, err := range r.All() {
		if err != nil || f.Timestamp != int64(n*10) || f.Data[0] != byte(n) {
			t.Fatalf("frame %d: %+v %v", n, f, err)
		}
		n++
	}
	if n != 4 {
		t.Fatalf("got %d frames", n)
	}
	r, _ = NewReader(bytes.NewReader(data[:len(data)-1]))
	n, errs := 0, 0
	for _, err := range r.All() {
		if err != nil {
			errs++
		} else {
			n++
		}
	}
	if n != 3 || errs != 1 {
		t.Fatalf("truncated: %d frames, %d errors", n, errs)
	}
}
