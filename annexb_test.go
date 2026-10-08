package gav1n

import (
	"bytes"
	"crypto/md5"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n/ivf"
	"github.com/taigrr/gav1n/obu"
)

func decodeAllMD5(t *testing.T, opts DecoderOptions, chunks [][]byte) [][16]byte {
	t.Helper()
	dec, err := NewDecoder(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var sums [][16]byte
	drain := func() {
		for {
			f, err := dec.NextFrame()
			if errors.Is(err, ErrNeedMoreData) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var b []byte
			for p := 0; p < f.NumPlanes(); p++ {
				pl := &f.Planes[p]
				for y := 0; y < pl.Height; y++ {
					b = append(b, pl.Pix8[y*pl.Stride:y*pl.Stride+pl.Width]...)
				}
			}
			sums = append(sums, hashBytes(b))
			f.Release()
		}
	}
	for _, c := range chunks {
		if err := dec.Decode(c); err != nil {
			t.Fatal(err)
		}
		drain()
	}
	if err := dec.Flush(); err != nil {
		t.Fatal(err)
	}
	drain()
	return sums
}

func hashBytes(b []byte) [16]byte { return md5.Sum(b) }

func TestDecodeAnnexBFormats(t *testing.T) {
	p := filepath.Join("testdata", "vectors", "av1-1-b8-22-svc-L2T2-2.ivf")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Skip(err)
	}
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var tus, abTUs [][]byte
	for {
		f, err := r.Next()
		if err != nil {
			break
		}
		tus = append(tus, f.Data)
		ab, err := obu.AppendAnnexBTemporalUnit(nil, f.Data)
		if err != nil {
			t.Fatal(err)
		}
		abTUs = append(abTUs, ab)
	}
	whole, _ := obu.LowOverheadToAnnexB(tus)
	want := decodeAllMD5(t, DecoderOptions{Format: FormatLowOverhead}, tus)
	if len(want) == 0 {
		t.Fatal("no frames")
	}
	cases := map[string]struct {
		opts   DecoderOptions
		chunks [][]byte
	}{
		"auto-lowoverhead": {DecoderOptions{}, tus},
		"auto-annexb":      {DecoderOptions{}, abTUs},
		"annexb-per-tu":    {DecoderOptions{Format: FormatAnnexB}, abTUs},
		"annexb-whole":     {DecoderOptions{Format: FormatAnnexB}, [][]byte{whole}},
	}
	for name, c := range cases {
		got := decodeAllMD5(t, c.opts, c.chunks)
		if len(got) != len(want) {
			t.Fatalf("%s: %d frames, want %d", name, len(got), len(want))
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: frame %d differs", name, i)
			}
		}
	}
}
