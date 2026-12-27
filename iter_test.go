package gav1n

import (
	"bytes"
	"errors"
	"testing"

	"github.com/taigrr/gav1n/ivf"
)

func ivfStream(t *testing.T, tus [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := ivf.NewWriter(&buf, ivf.Header{Width: 64, Height: 48})
	if err != nil {
		t.Fatal(err)
	}
	for i, tu := range tus {
		if err := w.WriteFrame(int64(i), tu); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func TestDecoderFrames(t *testing.T) {
	tus := encodeStream(t, 64, 48, 8)
	var want [][]byte
	decodeAll(t, tus, func(f *Frame) {
		want = append(want, append([]byte(nil), f.Planes[0].Pix8...))
		f.Release()
	})

	dec, err := NewDecoder(DecoderOptions{Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var got [][]byte
	collect := func() {
		for f, err := range dec.Frames() {
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, append([]byte(nil), f.Planes[0].Pix8...))
			f.Release()
		}
	}
	for _, tu := range tus {
		if err := dec.Decode(tu); err != nil {
			t.Fatal(err)
		}
		collect()
	}
	if err := dec.Flush(); err != nil {
		t.Fatal(err)
	}
	collect()
	if len(got) != len(want) {
		t.Fatalf("got %d frames, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("frame %d differs", i)
		}
	}
}

func TestDecodeIVF(t *testing.T) {
	tus := encodeStream(t, 64, 48, 8)
	data := ivfStream(t, tus)
	var want [][]byte
	var wantPTS []int64
	decodeAll(t, tus, func(f *Frame) {
		want = append(want, append([]byte(nil), f.Planes[0].Pix8...))
		f.Release()
	})

	n := 0
	for f, err := range DecodeIVF(bytes.NewReader(data), DecoderOptions{Threads: 2}) {
		if err != nil {
			t.Fatal(err)
		}
		if n >= len(want) || !bytes.Equal(f.Planes[0].Pix8, want[n]) {
			t.Fatalf("frame %d differs", n)
		}
		wantPTS = append(wantPTS, f.PTS)
		f.Release()
		n++
	}
	if n != len(want) {
		t.Fatalf("got %d frames, want %d", n, len(want))
	}
	for i := 1; i < len(wantPTS); i++ {
		if wantPTS[i] <= wantPTS[i-1] {
			t.Fatalf("PTS not increasing: %v", wantPTS)
		}
	}

	n = 0
	for f, err := range DecodeIVF(bytes.NewReader(data), DecoderOptions{}) {
		if err != nil {
			t.Fatal(err)
		}
		f.Release()
		if n++; n == 3 {
			break
		}
	}
	if n != 3 {
		t.Fatalf("break: got %d frames", n)
	}

	errs := 0
	for f, err := range DecodeIVF(bytes.NewReader(data[:len(data)-5]), DecoderOptions{}) {
		if err != nil {
			errs++
			if f != nil {
				t.Fatal("non-nil frame with error")
			}
			continue
		}
		f.Release()
	}
	if errs != 1 {
		t.Fatalf("truncated stream: %d errors, want 1", errs)
	}

	for _, err := range DecodeIVF(bytes.NewReader(bytes.Repeat([]byte("x"), 64)), DecoderOptions{}) {
		if !errors.Is(err, ivf.ErrBadSignature) {
			t.Fatalf("bad signature: %v", err)
		}
	}
}
