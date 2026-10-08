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
