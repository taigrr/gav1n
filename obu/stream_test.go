package obu

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestStreamReaders(t *testing.T) {
	for _, p := range vectors(t) {
		tus := readIVF(t, p)
		ab, err := LowOverheadToAnnexB(tus)
		if err != nil {
			t.Fatal(err)
		}
		var raw []byte
		for _, tu := range tus {
			raw = append(raw, tu...)
		}
		ar := NewAnnexBReader(bytes.NewReader(ab))
		lr := NewLowOverheadReader(bytes.NewReader(raw))
		for i, tu := range tus {
			got, err := ar.Next()
			if err != nil || !bytes.Equal(got, normalize(tu)) {
				t.Fatalf("%s: annexb tu %d: %v", p, i, err)
			}
			got, err = lr.Next()
			if err != nil || !bytes.Equal(got, tu) {
				t.Fatalf("%s: low-overhead tu %d: %v", p, i, err)
			}
		}
		if _, err := ar.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("%s: annexb end: %v", p, err)
		}
		if _, err := lr.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("%s: low-overhead end: %v", p, err)
		}
	}
}

func TestAnnexBReaderTruncated(t *testing.T) {
	ab := []byte{0x05, 0x02, 0x01, 0x12}
	if _, err := NewAnnexBReader(bytes.NewReader(ab)).Next(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
	if _, err := NewLowOverheadReader(bytes.NewReader([]byte{0x12, 0x05, 0x00})).Next(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
}

// streamErrorReader injects an error after the preceding stream bytes.
type streamErrorReader struct{ err error }

func (r streamErrorReader) Read([]byte) (int, error) { return 0, r.err }

func TestLowOverheadReaderIOErrors(t *testing.T) {
	readErr := errors.New("test: source read failed")
	for _, test := range []struct {
		name string
		data []byte
	}{
		{name: "extension", data: []byte{0x16}},
		{name: "size", data: []byte{0x12}},
		{name: "payload", data: []byte{0x32, 0x02}},
		{name: "partial payload", data: []byte{0x32, 0x02, 0x00}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, sourceErr := range []error{readErr, io.EOF} {
				reader := NewLowOverheadReader(io.MultiReader(bytes.NewReader(test.data), streamErrorReader{sourceErr}))
				want := sourceErr
				if errors.Is(sourceErr, io.EOF) {
					want = io.ErrUnexpectedEOF
				}
				if _, err := reader.Next(); !errors.Is(err, want) {
					t.Errorf("source error %v: got %v, want %v", sourceErr, err, want)
				}
			}
		})
	}
}
