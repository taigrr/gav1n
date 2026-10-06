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
